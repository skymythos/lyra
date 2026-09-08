package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// WalletAdmissionSyncEvent requests a rebuild of every API Key snapshot after
// the exact wallet balance for one workspace changes.
type WalletAdmissionSyncEvent struct {
	ID          int64
	WorkspaceID int64
	// InvalidPayload keeps poison events in the normal per-event retry path
	// without blocking valid events claimed in the same batch.
	InvalidPayload bool
}

// WalletAdmissionSyncRepo owns the PostgreSQL outbox lease and completion
// markers.
type WalletAdmissionSyncRepo interface {
	ClaimWalletAdmissionSync(context.Context, int) ([]WalletAdmissionSyncEvent, error)
	CompleteWalletAdmissionSync(context.Context, int64) error
	RetryWalletAdmissionSync(context.Context, int64) error
}

// WalletAdmissionRefresher is the reliable workspace projection port used by
// the durable retry worker.
type WalletAdmissionRefresher interface {
	RefreshWorkspace(context.Context, int64) error
}

// WalletAdmissionSyncWorker retries PostgreSQL -> Redis balance admission
// projection until the outbox row is marked processed.
type WalletAdmissionSyncWorker struct {
	repo   WalletAdmissionSyncRepo
	cache  WalletAdmissionRefresher
	log    *log.Helper
	stop   chan struct{}
	done   chan struct{}
	ticker time.Duration
}

func NewWalletAdmissionSyncWorker(repo WalletAdmissionSyncRepo, cache WalletAdmissionRefresher, logger log.Logger) *WalletAdmissionSyncWorker {
	return &WalletAdmissionSyncWorker{
		repo: repo, cache: cache, log: log.NewHelper(logger),
		stop: make(chan struct{}), done: make(chan struct{}), ticker: time.Second,
	}
}

func (w *WalletAdmissionSyncWorker) Start(context.Context) error {
	go w.loop()
	return nil
}

func (w *WalletAdmissionSyncWorker) Stop(ctx context.Context) error {
	select {
	case <-w.stop:
	default:
		close(w.stop)
	}
	select {
	case <-w.done:
	case <-ctx.Done():
	}
	return nil
}

func (w *WalletAdmissionSyncWorker) loop() {
	defer close(w.done)
	ticker := time.NewTicker(w.ticker)
	defer ticker.Stop()
	for {
		w.syncBatch()
		select {
		case <-w.stop:
			return
		case <-ticker.C:
		}
	}
}

func (w *WalletAdmissionSyncWorker) syncBatch() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	events, err := w.repo.ClaimWalletAdmissionSync(ctx, 100)
	if err != nil {
		w.log.Warnw("msg", "wallet admission outbox claim failed", "err", err)
		return
	}
	for _, event := range events {
		if event.InvalidPayload {
			w.log.Warnw("msg", "wallet admission event payload invalid", "event_id", event.ID)
			w.retry(ctx, event.ID)
			continue
		}
		if err := w.cache.RefreshWorkspace(ctx, event.WorkspaceID); err != nil {
			w.log.Warnw("msg", "wallet admission cache refresh failed", "err", err, "workspace_id", event.WorkspaceID, "event_id", event.ID)
			w.retry(ctx, event.ID)
			continue
		}
		if err := w.repo.CompleteWalletAdmissionSync(ctx, event.ID); err != nil {
			w.log.Warnw("msg", "wallet admission outbox completion failed", "err", err, "event_id", event.ID)
			w.retry(ctx, event.ID)
		}
	}
}

func (w *WalletAdmissionSyncWorker) retry(ctx context.Context, eventID int64) {
	if err := w.repo.RetryWalletAdmissionSync(ctx, eventID); err != nil {
		w.log.Warnw("msg", "wallet admission outbox retry scheduling failed", "err", err, "event_id", eventID)
	}
}
