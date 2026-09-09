package biz

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type walletAdmissionRepoStub struct {
	events      []WalletAdmissionSyncEvent
	completed   []int64
	retried     []int64
	completeErr error
}

func (r *walletAdmissionRepoStub) ClaimWalletAdmissionSync(context.Context, int) ([]WalletAdmissionSyncEvent, error) {
	return append([]WalletAdmissionSyncEvent(nil), r.events...), nil
}

func (r *walletAdmissionRepoStub) CompleteWalletAdmissionSync(_ context.Context, eventID int64) error {
	r.completed = append(r.completed, eventID)
	return r.completeErr
}

func (r *walletAdmissionRepoStub) RetryWalletAdmissionSync(_ context.Context, eventID int64) error {
	r.retried = append(r.retried, eventID)
	return nil
}

type walletAdmissionCacheStub struct {
	refreshErr error
	refreshed  []int64
}

var _ WalletAdmissionSyncRepo = (*walletAdmissionRepoStub)(nil)
var _ WalletAdmissionRefresher = (*walletAdmissionCacheStub)(nil)

func (c *walletAdmissionCacheStub) RefreshWorkspace(_ context.Context, workspaceID int64) error {
	c.refreshed = append(c.refreshed, workspaceID)
	return c.refreshErr
}

func TestWalletAdmissionSyncRetriesWhenCompletionFails(t *testing.T) {
	repo := &walletAdmissionRepoStub{
		events:      []WalletAdmissionSyncEvent{{ID: 12, WorkspaceID: 7}},
		completeErr: errors.New("postgres unavailable"),
	}
	cache := &walletAdmissionCacheStub{}
	NewWalletAdmissionSyncWorker(repo, cache, log.NewStdLogger(io.Discard)).syncBatch()

	if len(repo.retried) != 1 || repo.retried[0] != 12 {
		t.Fatalf("retried after completion failure = %#v, want [12]", repo.retried)
	}
}

func TestWalletAdmissionSyncRetriesInvalidPayloadWithoutRefreshing(t *testing.T) {
	repo := &walletAdmissionRepoStub{
		events: []WalletAdmissionSyncEvent{{ID: 13, InvalidPayload: true}},
	}
	cache := &walletAdmissionCacheStub{}
	NewWalletAdmissionSyncWorker(repo, cache, log.NewStdLogger(io.Discard)).syncBatch()

	if len(repo.retried) != 1 || repo.retried[0] != 13 {
		t.Fatalf("retried invalid payload = %#v, want [13]", repo.retried)
	}
	if len(cache.refreshed) != 0 {
		t.Fatalf("refreshed invalid payload = %#v, want none", cache.refreshed)
	}
}

func TestWalletAdmissionSyncRetriesUntilRedisRefreshSucceeds(t *testing.T) {
	repo := &walletAdmissionRepoStub{events: []WalletAdmissionSyncEvent{{ID: 11, WorkspaceID: 7}}}
	cache := &walletAdmissionCacheStub{refreshErr: errors.New("redis unavailable")}
	worker := NewWalletAdmissionSyncWorker(repo, cache, log.NewStdLogger(io.Discard))

	worker.syncBatch()
	if len(repo.completed) != 0 {
		t.Fatalf("completed after failed refresh = %#v, want none", repo.completed)
	}
	if len(repo.retried) != 1 || repo.retried[0] != 11 {
		t.Fatalf("retried after failed refresh = %#v, want [11]", repo.retried)
	}

	cache.refreshErr = nil
	worker.syncBatch()
	if len(repo.completed) != 1 || repo.completed[0] != 11 {
		t.Fatalf("completed after retry = %#v, want [11]", repo.completed)
	}
	if len(cache.refreshed) != 2 || cache.refreshed[0] != 7 || cache.refreshed[1] != 7 {
		t.Fatalf("refresh attempts = %#v, want [7 7]", cache.refreshed)
	}
}
