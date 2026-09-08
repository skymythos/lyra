package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// UsageIngestRepo drains the outbox and settles usage in a single PG
// transaction (§1.4 usage_ingester worker).
type UsageIngestRepo interface {
	// IngestBatch claims up to `limit` pending usage outbox rows with
	// FOR UPDATE SKIP LOCKED and, per row, in one transaction: INSERT
	// the Workspace-specific Usage parent (ON CONFLICT DO NOTHING), UPDATE wallets.balance /
	// subscriptions.credits_used, mark the outbox row processed. Returns the
	// number of rows processed.
	IngestBatch(ctx context.Context, limit int, validate UsageOutboxValidator) (int, error)
}

// UsageOutboxValidator is the Biz-owned financial protocol decision injected
// into the persistence adapter. Data owns transaction mechanics; it does not
// choose which settlement event versions or billing types are valid.
type UsageOutboxValidator func(event string, in *GatewayReportInput) error

// UsageIngester is the background worker that settles reported usage.
type UsageIngester struct {
	repo     UsageIngestRepo
	log      *log.Helper
	interval time.Duration
	batch    int
	stop     chan struct{}
	done     chan struct{}
}

// NewUsageIngester constructs the ingester worker.
func NewUsageIngester(repo UsageIngestRepo, logger log.Logger) *UsageIngester {
	return &UsageIngester{
		repo:     repo,
		log:      log.NewHelper(logger),
		interval: time.Second,
		batch:    500,
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

// Start begins the drain loop. Implements server.BackgroundWorker.
func (w *UsageIngester) Start(ctx context.Context) error {
	go w.loop()
	return nil
}

// Stop halts the drain loop. Implements server.BackgroundWorker.
func (w *UsageIngester) Stop(ctx context.Context) error {
	close(w.stop)
	select {
	case <-w.done:
	case <-ctx.Done():
	}
	return nil
}

func (w *UsageIngester) loop() {
	defer close(w.done)
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-ticker.C:
			// Drain fully while rows remain, then wait for the next tick.
			for {
				n, err := w.repo.IngestBatch(context.Background(), w.batch, ValidateUsageOutboxPayload)
				if err != nil {
					w.log.Warnw("msg", "usage ingest batch failed", "err", err)
					break
				}
				if n < w.batch {
					break
				}
			}
		}
	}
}
