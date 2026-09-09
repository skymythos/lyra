package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// PartitionRepo materialises and retires UTC-day partitions for the two
// workspace-specific usage tables.
type PartitionRepo interface {
	EnsureDailyPartitions(ctx context.Context, day time.Time, daysAhead int) (int, error)
	PruneExpiredDailyPartitions(ctx context.Context, now time.Time) (int, error)
}

// PartitionManager wakes daily, prepares future UTC-day partitions and
// retires personal details after 60 days and enterprise details after 180.
type PartitionManager struct {
	repo     PartitionRepo
	log      *log.Helper
	interval time.Duration
	ahead    int
	stop     chan struct{}
	done     chan struct{}
}

// NewPartitionManager constructs the worker.
func NewPartitionManager(repo PartitionRepo, logger log.Logger) *PartitionManager {
	return &PartitionManager{
		repo:     repo,
		log:      log.NewHelper(logger),
		interval: 24 * time.Hour,
		ahead:    7,
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

// Start begins the loop. Implements server.BackgroundWorker.
func (w *PartitionManager) Start(ctx context.Context) error {
	go w.loop()
	return nil
}

// Stop halts the loop.
func (w *PartitionManager) Stop(ctx context.Context) error {
	close(w.stop)
	select {
	case <-w.done:
	case <-ctx.Done():
	}
	return nil
}

func (w *PartitionManager) loop() {
	defer close(w.done)
	w.runOnce(context.Background())
	t := time.NewTicker(w.interval)
	defer t.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-t.C:
			w.runOnce(context.Background())
		}
	}
}

func (w *PartitionManager) runOnce(ctx context.Context) {
	now := time.Now().UTC()
	n, err := w.repo.EnsureDailyPartitions(ctx, now, w.ahead)
	if err != nil {
		w.log.Warnw("msg", "partition manager", "err", err)
		return
	}
	if n > 0 {
		w.log.Infow("msg", "partition manager", "ddl_executed", n)
	}
	dropped, err := w.repo.PruneExpiredDailyPartitions(ctx, now)
	if err != nil {
		w.log.Warnw("msg", "usage partition retention", "err", err)
		return
	}
	if dropped > 0 {
		w.log.Infow("msg", "usage partition retention", "partitions_dropped", dropped)
	}
}
