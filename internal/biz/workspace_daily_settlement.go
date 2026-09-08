package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

const (
	workspaceDailySettlementInterval = time.Hour
	workspaceDailySettlementDelay    = 15 * time.Minute
	workspaceDailySettlementLookback = 2
)

// WorkspaceBillingCalendar freezes the billing-day owner and timezone used by
// the T+1 settlement worker.
type WorkspaceBillingCalendar struct {
	WorkspaceID int64
	Timezone    string
}

// WorkspaceDailySettlementInput identifies one completed Workspace-local day.
// PeriodStart and PeriodEnd are the immutable UTC bounds for BillingDay.
type WorkspaceDailySettlementInput struct {
	ID          int64
	WorkspaceID int64
	BillingDay  string
	Timezone    string
	PeriodStart time.Time
	PeriodEnd   time.Time
	SettledAt   time.Time
}

// WorkspaceDailySettlementRepo materialises one exact daily Usage charge and
// the wallet balance observed while that settlement is committed.
type WorkspaceDailySettlementRepo interface {
	ListBillingCalendars(context.Context) ([]WorkspaceBillingCalendar, error)
	SettleWorkspaceDay(context.Context, WorkspaceDailySettlementInput) (changed bool, err error)
}

// WorkspaceDailySettlementWorker produces T+1 billing rows. It never emits a
// row for the current local day; the small lookback repairs restart gaps and
// late billing.finalized events without turning this into a realtime path.
type WorkspaceDailySettlementWorker struct {
	repo     WorkspaceDailySettlementRepo
	owner    WorkspaceOwner
	log      *log.Helper
	now      func() time.Time
	interval time.Duration
	stop     chan struct{}
	done     chan struct{}
}

func NewWorkspaceDailySettlementWorker(repo WorkspaceDailySettlementRepo, owner WorkspaceOwner, logger log.Logger) *WorkspaceDailySettlementWorker {
	return &WorkspaceDailySettlementWorker{
		repo: repo, owner: owner, log: log.NewHelper(logger), now: time.Now,
		interval: workspaceDailySettlementInterval,
		stop:     make(chan struct{}), done: make(chan struct{}),
	}
}

func (w *WorkspaceDailySettlementWorker) Start(context.Context) error {
	go w.loop()
	return nil
}

func (w *WorkspaceDailySettlementWorker) Stop(ctx context.Context) error {
	close(w.stop)
	select {
	case <-w.done:
	case <-ctx.Done():
	}
	return nil
}

func (w *WorkspaceDailySettlementWorker) loop() {
	defer close(w.done)
	changes := workspaceOwnershipChanges(w.owner)
	w.runOnceTriggered(context.Background(), "startup")
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-ticker.C:
			w.runOnceTriggered(context.Background(), "schedule")
		case <-changes:
			changes = workspaceOwnershipChanges(w.owner)
			w.runOnceTriggered(context.Background(), "membership_change")
		}
	}
}

func (w *WorkspaceDailySettlementWorker) runOnce(ctx context.Context) {
	w.runOnceTriggered(ctx, "manual")
}

func (w *WorkspaceDailySettlementWorker) runOnceTriggered(ctx context.Context, trigger string) {
	started := time.Now()
	run := WorkspaceWorkerRun{Worker: "workspace_daily_settlement", Trigger: trigger}
	defer func() {
		run.Duration = time.Since(started)
		if run.Outcome == "" {
			run.Outcome = "success"
		}
		observeWorkspaceWorkerRun(w.owner, run)
		logWorkspaceWorkerRun(w.log, run)
	}()
	calendars, err := w.repo.ListBillingCalendars(ctx)
	if err != nil {
		run.Outcome = "failure"
		run.Failed = 1
		w.log.Warnw("msg", "workspace daily settlement calendar scan", "err", err)
		return
	}
	run.Scanned = len(calendars)
	nowUTC := w.now().UTC()
	for _, calendar := range calendars {
		if w.owner != nil && !w.owner.OwnsWorkspace(calendar.WorkspaceID) {
			run.Skipped++
			continue
		}
		run.Owned++
		location, err := time.LoadLocation(WorkspaceTimezoneOrDefault(calendar.Timezone))
		if err != nil {
			run.Failed++
			w.log.Warnw("msg", "workspace daily settlement timezone", "timezone", calendar.Timezone, "err", err)
			continue
		}
		localNow := nowUTC.In(location)
		for offset := 1; offset <= workspaceDailySettlementLookback; offset++ {
			if offset == 1 && localNow.Hour() == 0 && time.Duration(localNow.Minute())*time.Minute+time.Duration(localNow.Second())*time.Second < workspaceDailySettlementDelay {
				run.Noop++
				continue
			}
			localDay := localNow.AddDate(0, 0, -offset)
			periodStartLocal := time.Date(localDay.Year(), localDay.Month(), localDay.Day(), 0, 0, 0, 0, location)
			periodEndLocal := periodStartLocal.AddDate(0, 0, 1)
			changed, err := w.repo.SettleWorkspaceDay(ctx, WorkspaceDailySettlementInput{
				ID: newID(), WorkspaceID: calendar.WorkspaceID,
				BillingDay: periodStartLocal.Format("2006-01-02"), Timezone: location.String(),
				PeriodStart: periodStartLocal.UTC(), PeriodEnd: periodEndLocal.UTC(), SettledAt: nowUTC,
			})
			run.Processed++
			if err != nil {
				run.Failed++
				w.log.Warnw("msg", "workspace daily settlement", "day", periodStartLocal.Format("2006-01-02"), "err", err)
				continue
			}
			if changed {
				run.Produced++
			} else {
				run.Noop++
			}
		}
	}
	if run.Failed > 0 {
		run.Outcome = "partial_failure"
	} else if run.Produced == 0 {
		run.Outcome = "no_work"
	}
}
