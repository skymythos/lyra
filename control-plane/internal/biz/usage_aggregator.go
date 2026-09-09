package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// UsageAggregatorRepo rolls raw Workspace-specific Usage records into the usage_daily_agg
// pre-aggregation used by §7 read handlers (§2.6).
type UsageAggregatorRepo interface {
	// WorkspaceIDsForDay returns the Workspaces with settled successful Usage
	// in the UTC day so replicas can split the aggregation deterministically.
	WorkspaceIDsForDay(ctx context.Context, day time.Time) ([]int64, error)
	// AggregateDay UPSERTs usage_daily_agg for the given UTC day. Returns the
	// number of rolled-up rows written. Idempotent: re-running the same day
	// overwrites the same PK.
	AggregateDay(ctx context.Context, day time.Time, workspaceIDs []int64) (int64, error)
}

// UsageAggregator wakes daily at 00:15 UTC and materialises the previous
// day's usage into usage_daily_agg. On startup it also fills the last 2 days
// so a restarted process backfills any gap.
type UsageAggregator struct {
	repo     UsageAggregatorRepo
	owner    WorkspaceOwner
	log      *log.Helper
	interval time.Duration
	stop     chan struct{}
	done     chan struct{}
}

// NewUsageAggregator constructs the worker.
func NewUsageAggregator(repo UsageAggregatorRepo, owner WorkspaceOwner, logger log.Logger) *UsageAggregator {
	return &UsageAggregator{
		repo:     repo,
		owner:    owner,
		log:      log.NewHelper(logger),
		interval: 1 * time.Hour,
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

// Start begins the loop. Implements server.BackgroundWorker.
func (w *UsageAggregator) Start(ctx context.Context) error {
	go w.loop()
	return nil
}

// Stop halts the loop.
func (w *UsageAggregator) Stop(ctx context.Context) error {
	close(w.stop)
	select {
	case <-w.done:
	case <-ctx.Done():
	}
	return nil
}

func (w *UsageAggregator) loop() {
	defer close(w.done)
	changes := workspaceOwnershipChanges(w.owner)
	// Backfill yesterday + today on startup so a restarted container catches
	// up any missed day.
	w.runBackfill(context.Background(), 2, "startup")
	t := time.NewTicker(w.interval)
	defer t.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-t.C:
			w.runOnceTriggered(context.Background(), "schedule")
		case <-changes:
			changes = workspaceOwnershipChanges(w.owner)
			w.runOnceTriggered(context.Background(), "membership_change")
		}
	}
}

// runOnce aggregates yesterday if the current UTC time is past 00:15, else
// re-aggregates today (partial day is fine because AggregateDay is UPSERT).
func (w *UsageAggregator) runOnce(ctx context.Context) {
	w.runOnceTriggered(ctx, "manual")
}

func (w *UsageAggregator) runOnceTriggered(ctx context.Context, trigger string) {
	nowUTC := time.Now().UTC()
	yesterday := nowUTC.AddDate(0, 0, -1)
	w.aggregateTriggered(ctx, yesterday, trigger)
	// Also refresh today's partial roll-up so /usage/summary reflects the
	// last hour without waiting for tomorrow.
	w.aggregateTriggered(ctx, nowUTC, trigger)
}

func (w *UsageAggregator) runBackfill(ctx context.Context, days int, trigger string) {
	nowUTC := time.Now().UTC()
	for i := 0; i <= days; i++ {
		w.aggregateTriggered(ctx, nowUTC.AddDate(0, 0, -i), trigger)
	}
}

func (w *UsageAggregator) aggregate(ctx context.Context, day time.Time) {
	w.aggregateTriggered(ctx, day, "manual")
}

func (w *UsageAggregator) aggregateTriggered(ctx context.Context, day time.Time, trigger string) {
	started := time.Now()
	run := WorkspaceWorkerRun{Worker: "usage_aggregator", Trigger: trigger}
	defer func() {
		run.Duration = time.Since(started)
		observeWorkspaceWorkerRun(w.owner, run)
		logWorkspaceWorkerRun(w.log, run)
	}()
	dayUTC := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	workspaceIDs, err := w.repo.WorkspaceIDsForDay(ctx, dayUTC)
	if err != nil {
		run.Outcome = "failure"
		run.Failed = 1
		w.log.Warnw("msg", "usage aggregator workspace scan", "day", dayUTC.Format("2006-01-02"), "err", err)
		return
	}
	run.Scanned = len(workspaceIDs)
	owned := workspaceIDs[:0]
	for _, workspaceID := range workspaceIDs {
		if w.owner == nil || w.owner.OwnsWorkspace(workspaceID) {
			owned = append(owned, workspaceID)
		}
	}
	run.Owned = len(owned)
	run.Skipped = run.Scanned - run.Owned
	if len(owned) == 0 {
		run.Outcome = "no_work"
		return
	}
	n, err := w.repo.AggregateDay(ctx, dayUTC, owned)
	if err != nil {
		run.Outcome = "failure"
		run.Failed = len(owned)
		w.log.Warnw("msg", "usage aggregator", "day", dayUTC.Format("2006-01-02"), "err", err)
		return
	}
	run.Outcome = "success"
	run.Processed = len(owned)
	run.Produced = int(n)
	if n > 0 {
		w.log.Infow("msg", "usage aggregator", "day", dayUTC.Format("2006-01-02"), "rows", n)
	}
}
