package biz

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type gcRepoCutoffStub struct {
	notificationCutoff time.Time
}

func (*gcRepoCutoffStub) GCSessions(context.Context, time.Time, time.Time) (int64, error) {
	return 0, nil
}
func (*gcRepoCutoffStub) GCInvites(context.Context, time.Time) (int64, error) { return 0, nil }
func (*gcRepoCutoffStub) GCTopupSessions(context.Context, time.Time, time.Time, time.Time) (int64, error) {
	return 0, nil
}
func (*gcRepoCutoffStub) GCOAuthStates(context.Context, time.Time) (int64, error) {
	return 0, nil
}
func (*gcRepoCutoffStub) GCMFAChallenges(context.Context, time.Time) (int64, error) {
	return 0, nil
}
func (*gcRepoCutoffStub) GCPasswordResetTokens(context.Context, time.Time) (int64, error) {
	return 0, nil
}
func (*gcRepoCutoffStub) GCEmailDedupe(context.Context, time.Time) (int64, error) {
	return 0, nil
}
func (r *gcRepoCutoffStub) GCNotifications(_ context.Context, createdBefore time.Time) (int64, error) {
	r.notificationCutoff = createdBefore
	return 0, nil
}

func TestGCWorkerUsesThreeDayNotificationRetention(t *testing.T) {
	repo := &gcRepoCutoffStub{}
	startedAt := time.Now()
	NewGCWorker(repo, log.NewStdLogger(io.Discard)).runOnce()
	want := startedAt.Add(-72 * time.Hour)
	if delta := repo.notificationCutoff.Sub(want); delta < 0 || delta > time.Second {
		t.Fatalf("notification cutoff = %v, want about %v (delta %v)", repo.notificationCutoff, want, delta)
	}
}
