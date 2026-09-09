package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// ModelEntitlementProjectionEvent is a durable request to rebuild every API
// key snapshot after a Workspace model authorization changes.
type ModelEntitlementProjectionEvent struct {
	ID             int64
	WorkspaceID    int64
	InvalidPayload bool
}

// ModelEntitlementProjectionRepo owns the PostgreSQL outbox lease and retry
// markers. Entitlement writes enqueue this event in the same transaction.
type ModelEntitlementProjectionRepo interface {
	ClaimModelEntitlementProjections(context.Context, int) ([]ModelEntitlementProjectionEvent, error)
	CompleteModelEntitlementProjection(context.Context, int64) error
	RetryModelEntitlementProjection(context.Context, int64) error
}

// ModelEntitlementProjectionWorker durably converges PostgreSQL authorization
// into Redis. The synchronous Admin refresh gives immediate feedback; this
// worker prevents a transient Redis failure from leaving a stale allow forever.
type ModelEntitlementProjectionWorker struct {
	repo   ModelEntitlementProjectionRepo
	cache  WorkspaceAPIKeyRefresher
	log    *log.Helper
	stop   chan struct{}
	done   chan struct{}
	ticker time.Duration
}

func NewModelEntitlementProjectionWorker(repo ModelEntitlementProjectionRepo, cache WorkspaceAPIKeyRefresher, logger log.Logger) *ModelEntitlementProjectionWorker {
	return &ModelEntitlementProjectionWorker{
		repo: repo, cache: cache, log: log.NewHelper(logger),
		stop: make(chan struct{}), done: make(chan struct{}), ticker: time.Second,
	}
}

func (w *ModelEntitlementProjectionWorker) Start(context.Context) error {
	go w.loop()
	return nil
}

func (w *ModelEntitlementProjectionWorker) Stop(ctx context.Context) error {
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

func (w *ModelEntitlementProjectionWorker) loop() {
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

func (w *ModelEntitlementProjectionWorker) syncBatch() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	events, err := w.repo.ClaimModelEntitlementProjections(ctx, 100)
	if err != nil {
		w.log.Warnw("msg", "model entitlement projection claim failed", "err", err)
		return
	}
	for _, event := range events {
		if event.InvalidPayload {
			w.log.Warnw("msg", "model entitlement projection payload invalid", "event_id", event.ID)
			w.retry(ctx, event.ID)
			continue
		}
		if err := w.cache.RefreshWorkspace(ctx, event.WorkspaceID); err != nil {
			w.log.Warnw("msg", "model entitlement projection refresh failed", "err", err, "workspace_id", event.WorkspaceID, "event_id", event.ID)
			w.retry(ctx, event.ID)
			continue
		}
		if err := w.repo.CompleteModelEntitlementProjection(ctx, event.ID); err != nil {
			w.log.Warnw("msg", "model entitlement projection completion failed", "err", err, "event_id", event.ID)
			w.retry(ctx, event.ID)
		}
	}
}

func (w *ModelEntitlementProjectionWorker) retry(ctx context.Context, eventID int64) {
	if err := w.repo.RetryModelEntitlementProjection(ctx, eventID); err != nil {
		w.log.Warnw("msg", "model entitlement projection retry scheduling failed", "err", err, "event_id", eventID)
	}
}
