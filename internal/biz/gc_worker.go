package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

// GCRepo drains expired rows across small housekeeping tables (§1.4 workers).
type GCRepo interface {
	// GCSessions removes sessions that are revoked >30d or expired.
	GCSessions(ctx context.Context, revokedOlderThan, expiredBefore time.Time) (int64, error)
	// GCInvites removes unaccepted invites past their expiry.
	GCInvites(ctx context.Context, expiredBefore time.Time) (int64, error)
	// GCTopupSessions cancels provider-expired payments and fails stale local
	// records that never completed Stripe Session creation.
	GCTopupSessions(ctx context.Context, expiredBefore, legacyOlderThan, creatingOlderThan time.Time) (int64, error)
	// GCOAuthStates removes state records past their expiry.
	GCOAuthStates(ctx context.Context, expiredBefore time.Time) (int64, error)
	// GCMFAChallenges removes consumed or expired login challenges.
	GCMFAChallenges(ctx context.Context, expiredBefore time.Time) (int64, error)
	// GCPasswordResetTokens removes used or expired tokens.
	GCPasswordResetTokens(ctx context.Context, expiredBefore time.Time) (int64, error)
	// GCEmailDedupe removes email-dedupe rows past their TTL.
	GCEmailDedupe(ctx context.Context, expiredBefore time.Time) (int64, error)
	// GCNotifications removes notifications older than createdBefore,
	// regardless of read state (§12 retention).
	GCNotifications(ctx context.Context, createdBefore time.Time) (int64, error)
}

// GCWorker is a lightweight periodic house-keeping loop bundling the small GC
// jobs (§1.4 session_gc / invite_gc / topup_expiry_gc / oauth_state / reset).
// Runs every 15 minutes; each pass logs the row counts.
type GCWorker struct {
	repo     GCRepo
	log      *log.Helper
	interval time.Duration
	stop     chan struct{}
	done     chan struct{}
}

// NewGCWorker constructs the worker.
func NewGCWorker(repo GCRepo, logger log.Logger) *GCWorker {
	return &GCWorker{
		repo:     repo,
		log:      log.NewHelper(logger),
		interval: 15 * time.Minute,
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

// Start begins the loop. Implements server.BackgroundWorker.
func (w *GCWorker) Start(ctx context.Context) error {
	go w.loop()
	return nil
}

// Stop halts the loop.
func (w *GCWorker) Stop(ctx context.Context) error {
	close(w.stop)
	select {
	case <-w.done:
	case <-ctx.Done():
	}
	return nil
}

func (w *GCWorker) loop() {
	defer close(w.done)
	// Fire once at startup, then on tick.
	w.runOnce()
	t := time.NewTicker(w.interval)
	defer t.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-t.C:
			w.runOnce()
		}
	}
}

func (w *GCWorker) runOnce() {
	ctx := context.Background()
	now := time.Now()
	if n, err := w.repo.GCSessions(ctx, now.AddDate(0, 0, -30), now); err == nil && n > 0 {
		w.log.Infow("msg", "gc sessions", "removed", n)
	}
	if n, err := w.repo.GCInvites(ctx, now); err == nil && n > 0 {
		w.log.Infow("msg", "gc invites", "removed", n)
	}
	if n, err := w.repo.GCTopupSessions(ctx, now, now.Add(-24*time.Hour), now.Add(-15*time.Minute)); err == nil && n > 0 {
		w.log.Infow("msg", "gc topup payments", "closed", n)
	}
	if n, err := w.repo.GCOAuthStates(ctx, now); err == nil && n > 0 {
		w.log.Infow("msg", "gc oauth states", "removed", n)
	}
	if n, err := w.repo.GCMFAChallenges(ctx, now); err == nil && n > 0 {
		w.log.Infow("msg", "gc mfa challenges", "removed", n)
	}
	if n, err := w.repo.GCPasswordResetTokens(ctx, now); err == nil && n > 0 {
		w.log.Infow("msg", "gc password reset tokens", "removed", n)
	}
	if n, err := w.repo.GCEmailDedupe(ctx, now); err == nil && n > 0 {
		w.log.Infow("msg", "gc email dedupe", "removed", n)
	}
	if n, err := w.repo.GCNotifications(ctx, now.Add(-72*time.Hour)); err == nil && n > 0 {
		w.log.Infow("msg", "gc notifications", "removed", n)
	}
}
