package biz

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type legalPublicationRepo struct {
	*legalDocumentFakeRepo
	intents []*LegalDocumentSnapshot
}

func (r *legalPublicationRepo) WithinTx(_ context.Context, fn func(LegalDocumentRepo) error) error {
	return fn(r)
}

func (r *legalPublicationRepo) EnsureNotificationIntent(_ context.Context, snapshot *LegalDocumentSnapshot) error {
	copy := *snapshot
	copy.Documents = cloneLegalDocuments(snapshot.Documents)
	r.intents = append(r.intents, &copy)
	return nil
}

func TestLegalDocumentPublishCreatesNotificationIntentInPublicationTransaction(t *testing.T) {
	repo := &legalPublicationRepo{legalDocumentFakeRepo: &legalDocumentFakeRepo{}}
	uc := NewLegalDocumentUsecase(repo)
	draft, err := uc.SaveDraft(context.Background(), completeLegalDocuments(), 0, nil)
	if err != nil {
		t.Fatal(err)
	}

	published, err := uc.Publish(context.Background(), draft.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(repo.intents) != 1 || repo.intents[0].Revision != published.Revision {
		t.Fatalf("notification intents = %#v, want revision %d", repo.intents, published.Revision)
	}
}

func TestLegalDocumentStalePublishCreatesNoRevisionOrNotificationIntent(t *testing.T) {
	repo := &legalPublicationRepo{legalDocumentFakeRepo: &legalDocumentFakeRepo{}}
	uc := NewLegalDocumentUsecase(repo)
	if _, err := uc.SaveDraft(context.Background(), completeLegalDocuments(), 0, nil); err != nil {
		t.Fatal(err)
	}

	if _, err := uc.Publish(context.Background(), 99, nil); err == nil {
		t.Fatal("stale publish succeeded")
	}
	if len(repo.revisions) != 0 || len(repo.intents) != 0 {
		t.Fatalf("stale side effects = revisions:%d intents:%d", len(repo.revisions), len(repo.intents))
	}
}

func TestLegalDocumentRollbackCreatesIntentForNewRevision(t *testing.T) {
	repo := &legalPublicationRepo{legalDocumentFakeRepo: &legalDocumentFakeRepo{}}
	uc := NewLegalDocumentUsecase(repo)
	draft, _ := uc.SaveDraft(context.Background(), completeLegalDocuments(), 0, nil)
	first, _ := uc.Publish(context.Background(), draft.Version, nil)
	draft, _ = uc.SaveDraft(context.Background(), completeLegalDocuments(), repo.draft.Version, nil)
	_, _ = uc.Publish(context.Background(), draft.Version, nil)

	rolled, err := uc.Rollback(context.Background(), first.Revision, repo.draft.Version, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rolled.Revision != 3 || len(repo.intents) != 3 || repo.intents[2].Revision != 3 {
		t.Fatalf("rollback = revision:%d intents:%#v", rolled.Revision, repo.intents)
	}
}

type legalBroadcastRepoStub struct {
	batches      []*LegalNotificationBatchResult
	jobs         []*LegalNotificationJob
	failureJobID int64
	nextErr      error
}

func (r *legalBroadcastRepoStub) ProcessNextBatch(context.Context, int) (*LegalNotificationBatchResult, error) {
	if len(r.batches) == 0 {
		return nil, nil
	}
	batch := r.batches[0]
	r.batches = r.batches[1:]
	err := r.nextErr
	r.nextErr = nil
	return batch, err
}

func TestLegalNotificationWorkerRecordsPlannerFailureBeforeRetry(t *testing.T) {
	repo := &legalBroadcastRepoStub{
		batches: []*LegalNotificationBatchResult{{JobID: 77}},
		nextErr: errors.New("temporary database error"),
	}
	worker := NewLegalNotificationWorker(repo, nil, log.NewStdLogger(io.Discard))

	worker.runOnce(context.Background())

	if repo.failureJobID != 77 {
		t.Fatalf("failure job id = %d, want 77", repo.failureJobID)
	}
}

func (r *legalBroadcastRepoStub) RecordFailure(_ context.Context, jobID int64, _ string, _ int) error {
	r.failureJobID = jobID
	return nil
}

func (r *legalBroadcastRepoStub) List(context.Context, int, int) ([]*LegalNotificationJob, int64, error) {
	return r.jobs, int64(len(r.jobs)), nil
}

func (r *legalBroadcastRepoStub) Get(_ context.Context, id int64) (*LegalNotificationJob, error) {
	for _, job := range r.jobs {
		if job.ID == id {
			return job, nil
		}
	}
	return nil, nil
}

type legalBroadcastCacheStub struct{ invalidated []int64 }

func (*legalBroadcastCacheStub) GetUnread(context.Context, int64) (int64, bool, int64) {
	return 0, false, 0
}
func (*legalBroadcastCacheStub) SetUnread(context.Context, int64, int64, int64) bool { return true }
func (c *legalBroadcastCacheStub) Invalidate(_ context.Context, userID int64) {
	c.invalidated = append(c.invalidated, userID)
}

func TestLegalNotificationWorkerDrainsRecoverableBatchesAndInvalidatesSiteRecipients(t *testing.T) {
	repo := &legalBroadcastRepoStub{batches: []*LegalNotificationBatchResult{
		{JobID: 41, SiteUserIDs: []int64{7, 9}},
		{JobID: 41, Completed: true, SiteUserIDs: []int64{11}},
	}}
	cache := &legalBroadcastCacheStub{}
	worker := NewLegalNotificationWorker(repo, cache, log.NewStdLogger(io.Discard))

	worker.runOnce(context.Background())

	if len(repo.batches) != 0 {
		t.Fatalf("remaining batches = %d, want drained", len(repo.batches))
	}
	if got := cache.invalidated; len(got) != 3 || got[0] != 7 || got[1] != 9 || got[2] != 11 {
		t.Fatalf("invalidated users = %#v", got)
	}
}
