package biz

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// LowBalanceCandidate is one wallet triggering the low_balance rule.
type LowBalanceCandidate struct {
	WorkspaceID          int64
	WorkspaceLabel       string
	Recipients           []BalanceAlertRecipient
	BalanceUsdCents      int64
	BalanceAlertUsdCents int64
}

type BalanceAlertRecipient struct {
	UserID int64
	Email  string
}

type BalanceAlert struct {
	WorkspaceID          int64
	WorkspaceLabel       string
	UserID               int64
	Email                string
	BalanceUsdCents      int64
	BalanceAlertUsdCents int64
}

type BalanceAlertMailer interface {
	QueueLowBalance(ctx context.Context, alert BalanceAlert) (queued bool, err error)
}

type BalanceAlertIssuanceRepo interface {
	EnsureBalanceAlertIssuances(ctx context.Context, now time.Time) (int, error)
	ProcessNextBalanceAlertIssuance(ctx context.Context) (userIDs []int64, processed bool, err error)
}

// ExpiringSubscription is one subscription with the current period ending
// soon and cancel_at_period_end=true (§12 subscription_expiring rule).
type ExpiringSubscription struct {
	WorkspaceID    int64
	WorkspaceLabel string
	OwnerUserIDs   []int64
	Tier           string
	PeriodEnd      time.Time
}

// NotifierRepo sources candidate rows for the notification triggers. Each
// method returns everything ready to notify; workers apply each channel's
// debounce before publishing or queueing delivery.
type NotifierRepo interface {
	// LowBalanceCandidates returns wallets where balance dropped below the
	// user-configured alert threshold. Rows with alert=0 are skipped (opt-in).
	LowBalanceCandidates(ctx context.Context) ([]LowBalanceCandidate, error)
	// ExpiringSubscriptions returns subs where current_period_end is within
	// the given lookahead window AND cancel_at_period_end=true (a plain
	// auto-renewal doesn't need to warn).
	ExpiringSubscriptions(ctx context.Context, lookahead time.Duration) ([]ExpiringSubscription, error)
}

// BalanceAlertNotifier materializes and processes durable low-balance
// notification rounds every 30 minutes.
type BalanceAlertNotifier struct {
	issuances    BalanceAlertIssuanceRepo
	notification *NotificationUsecase
	log          *log.Helper
	interval     time.Duration
	stop         chan struct{}
	done         chan struct{}
}

// NewBalanceAlertNotifier constructs the worker.
func NewBalanceAlertNotifier(issuances BalanceAlertIssuanceRepo, notification *NotificationUsecase, logger log.Logger) *BalanceAlertNotifier {
	return &BalanceAlertNotifier{
		issuances:    issuances,
		notification: notification,
		log:          log.NewHelper(logger),
		interval:     30 * time.Minute,
		stop:         make(chan struct{}),
		done:         make(chan struct{}),
	}
}

// Start begins the loop. Implements server.BackgroundWorker.
func (w *BalanceAlertNotifier) Start(ctx context.Context) error {
	go w.loop()
	return nil
}

// Stop halts the loop.
func (w *BalanceAlertNotifier) Stop(ctx context.Context) error {
	close(w.stop)
	select {
	case <-w.done:
	case <-ctx.Done():
	}
	return nil
}

func (w *BalanceAlertNotifier) loop() {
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

func (w *BalanceAlertNotifier) runOnce(ctx context.Context) {
	created, err := w.issuances.EnsureBalanceAlertIssuances(ctx, time.Now())
	if err != nil {
		w.log.Warnw("msg", "balance alert issuance scan", "err", err)
	}
	processed := 0
	for {
		userIDs, found, processErr := w.issuances.ProcessNextBalanceAlertIssuance(ctx)
		if !found {
			if processErr != nil {
				w.log.Warnw("msg", "balance alert notification", "err", processErr)
			}
			break
		}
		processed++
		if w.notification != nil && w.notification.cache != nil {
			for _, userID := range userIDs {
				w.notification.cache.Invalidate(ctx, userID)
			}
		}
		if processErr != nil {
			w.log.Warnw("msg", "balance alert notification", "err", processErr)
		}
	}
	if created > 0 || processed > 0 {
		w.log.Infow("msg", "balance alert notifications", "created", created, "processed", processed)
	}
}

// SubscriptionExpiryNotifier walks NotifierRepo.ExpiringSubscriptions every
// hour and emits a subscription_expiring notification per owner, debounced
// by 3 days (so the same subscription notifies at most twice: 7d and 1d out
// with independent runs).
type SubscriptionExpiryNotifier struct {
	repo         NotifierRepo
	notification *NotificationUsecase
	owner        WorkspaceOwner
	log          *log.Helper
	interval     time.Duration
	lookahead    time.Duration
	debounce     time.Duration
	stop         chan struct{}
	done         chan struct{}
}

// NewSubscriptionExpiryNotifier constructs the worker.
func NewSubscriptionExpiryNotifier(repo NotifierRepo, notification *NotificationUsecase, owner WorkspaceOwner, logger log.Logger) *SubscriptionExpiryNotifier {
	return &SubscriptionExpiryNotifier{
		repo:         repo,
		notification: notification,
		owner:        owner,
		log:          log.NewHelper(logger),
		interval:     1 * time.Hour,
		lookahead:    7 * 24 * time.Hour,
		debounce:     3 * 24 * time.Hour,
		stop:         make(chan struct{}),
		done:         make(chan struct{}),
	}
}

// Start begins the loop. Implements server.BackgroundWorker.
func (w *SubscriptionExpiryNotifier) Start(ctx context.Context) error {
	go w.loop()
	return nil
}

// Stop halts the loop.
func (w *SubscriptionExpiryNotifier) Stop(ctx context.Context) error {
	close(w.stop)
	select {
	case <-w.done:
	case <-ctx.Done():
	}
	return nil
}

func (w *SubscriptionExpiryNotifier) loop() {
	defer close(w.done)
	changes := workspaceOwnershipChanges(w.owner)
	w.runOnceTriggered(context.Background(), "startup")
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

func (w *SubscriptionExpiryNotifier) runOnce(ctx context.Context) {
	w.runOnceTriggered(ctx, "manual")
}

func (w *SubscriptionExpiryNotifier) runOnceTriggered(ctx context.Context, trigger string) {
	started := time.Now()
	run := WorkspaceWorkerRun{Worker: "subscription_expiry", Trigger: trigger}
	defer func() {
		run.Duration = time.Since(started)
		observeWorkspaceWorkerRun(w.owner, run)
		logWorkspaceWorkerRun(w.log, run)
	}()
	rows, err := w.repo.ExpiringSubscriptions(ctx, w.lookahead)
	if err != nil {
		run.Outcome = "failure"
		run.Failed = 1
		w.log.Warnw("msg", "subscription expiry", "err", err)
		return
	}
	run.Scanned = len(rows)
	if len(rows) == 0 {
		run.Outcome = "no_work"
		return
	}
	since := time.Now().Add(-w.debounce)
	emitted := 0
	for _, row := range rows {
		if w.owner != nil && !w.owner.OwnsWorkspace(row.WorkspaceID) {
			run.Skipped++
			continue
		}
		run.Owned++
		title, _ := json.Marshal(map[string]string{
			"en": "Subscription expiring soon",
			"zh": "订阅即将到期",
		})
		body, _ := json.Marshal(map[string]any{
			"workspace_id":    fmt.Sprintf("%d", row.WorkspaceID),
			"workspace_label": row.WorkspaceLabel,
			"tier":            row.Tier,
			"period_end":      row.PeriodEnd.UTC().Format(time.RFC3339),
			"days_left":       int(time.Until(row.PeriodEnd).Hours() / 24),
		})
		for _, uid := range row.OwnerUserIDs {
			run.Processed++
			n := &Notification{
				UserID:      uid,
				WorkspaceID: row.WorkspaceID,
				SourceRef:   fmt.Sprintf("subscription_expiring:%d:%d", row.WorkspaceID, row.PeriodEnd.UTC().Unix()),
				Kind:        "subscription_expiring",
				Severity:    "warn",
				Title:       title,
				Body:        body,
			}
			created, err := w.notification.PublishDebounced(ctx, n, since)
			if err != nil {
				run.Failed++
				w.log.Warnw("msg", "subscription expiry publish", "user", uid, "err", err)
				continue
			}
			if created {
				emitted++
				run.Produced++
			}
		}
	}
	if run.Owned == 0 {
		run.Outcome = "no_work"
	} else if run.Failed > 0 {
		run.Outcome = "partial_failure"
	} else {
		run.Outcome = "success"
	}
	if emitted > 0 {
		w.log.Infow("msg", "subscription expiry", "emitted", emitted, "candidates", len(rows))
	}
}
