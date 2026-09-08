package biz

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type modelEntitlementProjectionRepoStub struct {
	events    []ModelEntitlementProjectionEvent
	completed []int64
	retried   []int64
}

func (r *modelEntitlementProjectionRepoStub) ClaimModelEntitlementProjections(context.Context, int) ([]ModelEntitlementProjectionEvent, error) {
	return append([]ModelEntitlementProjectionEvent(nil), r.events...), nil
}
func (r *modelEntitlementProjectionRepoStub) CompleteModelEntitlementProjection(_ context.Context, eventID int64) error {
	r.completed = append(r.completed, eventID)
	return nil
}
func (r *modelEntitlementProjectionRepoStub) RetryModelEntitlementProjection(_ context.Context, eventID int64) error {
	r.retried = append(r.retried, eventID)
	return nil
}

func TestModelEntitlementProjectionRetriesRedisFailure(t *testing.T) {
	repo := &modelEntitlementProjectionRepoStub{events: []ModelEntitlementProjectionEvent{{ID: 9, WorkspaceID: 42}}}
	cache := &modelAccessCacheStub{refreshErr: errors.New("redis unavailable")}
	worker := NewModelEntitlementProjectionWorker(repo, cache, log.NewStdLogger(io.Discard))

	worker.syncBatch()
	if len(repo.completed) != 0 || len(repo.retried) != 1 || repo.retried[0] != 9 {
		t.Fatalf("completed=%v retried=%v, want none and [9]", repo.completed, repo.retried)
	}
	cache.refreshErr = nil
	worker.syncBatch()
	if len(repo.completed) != 1 || repo.completed[0] != 9 {
		t.Fatalf("completed=%v, want [9]", repo.completed)
	}
}
