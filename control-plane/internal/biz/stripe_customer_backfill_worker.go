package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// MissingCustomerWorkspace is one row of the "workspaces without a stripe
// customer" scan. The scanner joins users so backfill can populate email +
// name without an extra round trip per workspace.
type MissingCustomerWorkspace struct {
	WorkspaceID               int64
	WorkspaceKind             string // "personal" | "enterprise"
	WorkspaceName             string // Workspace.Label — source data for the Stripe-facing English profile
	OwnerEmail                string
	OwnerName                 string
	StripeCustomerID          string
	StripeCustomerNameLabel   string
	StripeCustomerNameVersion int16
}

// WorkspacesMissingCustomerScanner is the port StripeCustomerBackfillWorker
// uses to find workspaces that still have no payment_methods row. Kept as a
// port so the worker doesn't drag in gorm.
type WorkspacesMissingCustomerScanner interface {
	// ScanBatch returns up to `limit` rows with id > cursor, ordered ascending
	// by workspace id. When the returned slice is empty the caller has walked
	// the entire set.
	ScanBatch(ctx context.Context, cursor int64, limit int) ([]MissingCustomerWorkspace, error)
}

// StripeCustomerBackfillWorker walks every workspace missing a stripe
// customer and calls Provisioner.Ensure — the same idempotent path
// registration uses. Runs 60s after boot (giving the application dependencies time to
// stabilise) and every 6h thereafter.
//
// A nil *StripeCustomerBackfillWorker or nil provisioner disables the loop
// entirely — matches the Provisioner's own kill-switch story so both can be
// wired away together.
type StripeCustomerBackfillWorker struct {
	provisioner *StripeCustomerProvisioner
	scanner     WorkspacesMissingCustomerScanner
	owner       WorkspaceOwner
	log         *log.Helper

	initialDelay time.Duration
	interval     time.Duration
	batch        int
	perRunCap    int

	stop chan struct{}
	done chan struct{}
}

// NewStripeCustomerBackfillWorker constructs the worker with the defaults
// from the plan: 60s initial delay, 6h interval, 500 per batch, 5000 per run.
func NewStripeCustomerBackfillWorker(p *StripeCustomerProvisioner, scanner WorkspacesMissingCustomerScanner, owner WorkspaceOwner, logger log.Logger) *StripeCustomerBackfillWorker {
	return &StripeCustomerBackfillWorker{
		provisioner:  p,
		scanner:      scanner,
		owner:        owner,
		log:          log.NewHelper(logger),
		initialDelay: 60 * time.Second,
		interval:     6 * time.Hour,
		batch:        500,
		perRunCap:    5000,
		stop:         make(chan struct{}),
		done:         make(chan struct{}),
	}
}

// Start begins the loop. Implements server.BackgroundWorker.
func (w *StripeCustomerBackfillWorker) Start(ctx context.Context) error {
	if w == nil || w.provisioner == nil || w.scanner == nil {
		// Kill-switch path: keep done signal so Stop is well-defined.
		if w != nil {
			go func() { close(w.done) }()
		}
		return nil
	}
	go w.loop()
	return nil
}

// Stop halts the loop and waits for the current runOnce to drain.
func (w *StripeCustomerBackfillWorker) Stop(ctx context.Context) error {
	if w == nil {
		return nil
	}
	close(w.stop)
	select {
	case <-w.done:
	case <-ctx.Done():
	}
	return nil
}

func (w *StripeCustomerBackfillWorker) loop() {
	defer close(w.done)
	changes := workspaceOwnershipChanges(w.owner)

	// Initial delay so we don't hammer Stripe during the boot storm.
	select {
	case <-time.After(w.initialDelay):
		w.runOnceTriggered(context.Background(), "startup")
	case <-changes:
		changes = workspaceOwnershipChanges(w.owner)
		w.runOnceTriggered(context.Background(), "membership_change")
	case <-w.stop:
		return
	}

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

// runOnce walks up to perRunCap workspaces from cursor 0, provisioning each.
// A single failure never breaks the loop; each item reports produced, noop, or
// failed so the batch summary cannot overstate Stripe or DB mutations.
func (w *StripeCustomerBackfillWorker) runOnce(ctx context.Context) {
	w.runOnceTriggered(ctx, "manual")
}

func (w *StripeCustomerBackfillWorker) runOnceTriggered(ctx context.Context, trigger string) {
	if w.provisioner == nil || w.scanner == nil {
		return
	}
	started := time.Now()
	run := WorkspaceWorkerRun{Worker: "stripe_customer_backfill", Trigger: trigger}
	defer func() {
		run.Duration = time.Since(started)
		observeWorkspaceWorkerRun(w.owner, run)
		logWorkspaceWorkerRun(w.log, run)
	}()
	cursor := int64(0)
	total := 0
	for total < w.perRunCap {
		limit := w.batch
		if remain := w.perRunCap - total; remain < limit {
			limit = remain
		}
		rows, err := w.scanner.ScanBatch(ctx, cursor, limit)
		if err != nil {
			run.Outcome = "failure"
			w.log.Warnw("msg", "stripe_customer_backfill: scan failed", "cursor", cursor, "err", err)
			return
		}
		if len(rows) == 0 {
			break
		}
		run.Scanned += len(rows)
		for i := range rows {
			r := &rows[i]
			if r.WorkspaceID > cursor {
				cursor = r.WorkspaceID
			}
			if w.owner != nil && !w.owner.OwnsWorkspace(r.WorkspaceID) {
				run.Skipped++
				continue
			}
			run.Owned++
			run.Processed++
			var result stripeCustomerOperationResult
			var processErr error
			if r.StripeCustomerID == "" {
				result, processErr = w.provisioner.ensureWithResult(ctx, r.WorkspaceID, r.OwnerEmail, r.WorkspaceName, r.WorkspaceKind)
			} else {
				// Contract-version bumps select existing rows so name + locale
				// converge without a one-off migration script.
				result, processErr = w.provisioner.syncProfileWithResult(ctx, r.WorkspaceID, r.WorkspaceName, r.WorkspaceKind)
			}
			if processErr != nil {
				run.Failed++
			} else if result.result == "produced" {
				run.Produced++
			} else {
				run.Noop++
			}
			total++
		}
	}
	if run.Processed == 0 {
		run.Outcome = "no_work"
	} else if run.Failed == run.Processed {
		run.Outcome = "failure"
	} else if run.Failed > 0 {
		run.Outcome = "partial_failure"
	} else {
		run.Outcome = "success"
	}
}
