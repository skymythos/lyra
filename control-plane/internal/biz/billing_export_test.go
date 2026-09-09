package biz

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type billingExportTestRepo struct {
	mu            sync.Mutex
	created       *BillingExportJob
	retryHash     string
	items         []*BillingExportJob
	summaries     []BillingExportSummary
	details       []BillingExportDetail
	failures      []BillingExportFailure
	markReadyErr  error
	readyRequests int64
	storedLocator *BillingExportStorageLocator
	deletedID     int64
	deleteOK      bool
}

func (r *billingExportTestRepo) Create(_ context.Context, job *BillingExportJob) error {
	r.created = job
	return nil
}
func (r *billingExportTestRepo) Retry(_ context.Context, workspaceID, userID, exportID int64, retryRequestHash string, locator *BillingExportStorageLocator) (*BillingExportJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, job := range r.items {
		if job.ID != exportID || job.WorkspaceID != workspaceID || job.RequestedByUserID != userID {
			continue
		}
		if retryRequestHash != "" && r.retryHash == retryRequestHash {
			return job, nil
		}
		if job.Status != BillingExportFailed {
			return nil, nil
		}
		job.Status = BillingExportQueued
		job.DataAsOf = nil
		job.ObjectKey = ""
		job.SHA256 = ""
		job.SizeBytes = 0
		job.RequestCount = 0
		job.ErrorReason = ""
		job.StartedAt = nil
		job.ReadyAt = nil
		job.StorageLocator = locator
		r.retryHash = retryRequestHash
		return job, nil
	}
	return nil, nil
}
func (r *billingExportTestRepo) List(_ context.Context, _, _ int64, _, _ int) ([]*BillingExportJob, int64, error) {
	return r.items, int64(len(r.items)), nil
}
func (r *billingExportTestRepo) Get(_ context.Context, workspaceID, userID, id int64) (*BillingExportJob, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, item := range r.items {
		if item.ID == id && item.WorkspaceID == workspaceID && item.RequestedByUserID == userID {
			copy := *item
			return &copy, nil
		}
	}
	return nil, nil
}
func (r *billingExportTestRepo) Delete(_ context.Context, workspaceID, userID, id int64, expectedStatus string) (bool, error) {
	r.deletedID = id
	if !r.deleteOK {
		return false, nil
	}
	for _, item := range r.items {
		if item.ID == id && item.WorkspaceID == workspaceID && item.RequestedByUserID == userID && item.Status == expectedStatus {
			return true, nil
		}
	}
	return false, nil
}
func (*billingExportTestRepo) ClaimNext(context.Context) (*BillingExportJob, error) {
	return nil, nil
}
func (r *billingExportTestRepo) Materialize(context.Context, int64, int64, int, time.Time, time.Time) ([]BillingExportSummary, []BillingExportDetail, []BillingExportFailure, time.Time, error) {
	return r.summaries, r.details, r.failures, time.Date(2026, 7, 20, 1, 2, 3, 0, time.UTC), nil
}
func (*billingExportTestRepo) FailStale(context.Context, time.Time) ([]*BillingExportJob, error) {
	return nil, nil
}
func (r *billingExportTestRepo) SetStorageLocator(_ context.Context, _ int64, _ int, locator *BillingExportStorageLocator) error {
	r.storedLocator = locator
	return nil
}
func (r *billingExportTestRepo) MarkReady(_ context.Context, _ int64, _ int, _, _ string, _ int64, requestCount int64) error {
	r.readyRequests = requestCount
	return r.markReadyErr
}
func (*billingExportTestRepo) MarkFailed(context.Context, int64, int, string) error { return nil }

type billingExportStorageStub struct {
	configured   bool
	availableErr error
}

type recordingBillingExportStorage struct {
	billingExportStorageStub
	deleted   string
	deleteErr error
}

func (s *recordingBillingExportStorage) Delete(_ context.Context, _ *BillingExportStorageLocator, key string) error {
	s.deleted = key
	return s.deleteErr
}

func (s *billingExportStorageStub) CurrentLocator() (*BillingExportStorageLocator, error) {
	if !s.configured {
		return nil, nil
	}
	return &BillingExportStorageLocator{Bucket: "exports", Region: "us-east-1", Prefix: "billing"}, nil
}
func (s *billingExportStorageStub) Available(context.Context, *BillingExportStorageLocator) error {
	return s.availableErr
}
func (*billingExportStorageStub) Put(context.Context, *BillingExportStorageLocator, string, string, []byte, string) error {
	return nil
}

func TestResolveBillingExportPeriodCalendarBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		period string
		want   time.Duration
	}{
		{"2026-03-08", 23 * time.Hour},
		{"2026-11-01", 25 * time.Hour},
		{"2024-02-29", 24 * time.Hour},
	}
	for _, test := range tests {
		start, end, err := ResolveBillingExportPeriod("day", test.period, "America/New_York", now)
		if err != nil {
			t.Fatalf("%s: %v", test.period, err)
		}
		if got := end.Sub(start); got != test.want {
			t.Fatalf("%s duration = %s, want %s", test.period, got, test.want)
		}
	}
	if _, _, err := ResolveBillingExportPeriod("day", "2026-02-30", "UTC", now); err == nil {
		t.Fatal("invalid date accepted")
	}
	if _, _, err := ResolveBillingExportPeriod("day", "2027-01-01", "UTC", now); err == nil {
		t.Fatal("future period accepted")
	}
	if _, _, err := ResolveBillingExportPeriod("day", "2026-01-01", "Not/AZone", now); err == nil {
		t.Fatal("invalid timezone accepted")
	}
	start, _, err := ResolveBillingExportPeriod("day", "2018-11-04", "America/Sao_Paulo", now)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := start.Format(time.RFC3339), "2018-11-04T03:00:00Z"; got != want {
		t.Fatalf("midnight gap start = %s, want %s", got, want)
	}
	if _, _, err := ResolveBillingExportPeriod("day", "2011-12-30", "Pacific/Apia", now); err == nil {
		t.Fatal("skipped civil date accepted")
	}
}

type billingExportRendererStub struct{}

func (*billingExportRendererStub) Render(*BillingExportJob, []BillingExportSummary, []BillingExportDetail, []BillingExportFailure) ([]byte, error) {
	return []byte("xlsx"), nil
}

type recordingBillingExportRenderer struct {
	failures []BillingExportFailure
}

func (r *recordingBillingExportRenderer) Render(_ *BillingExportJob, _ []BillingExportSummary, _ []BillingExportDetail, failures []BillingExportFailure) ([]byte, error) {
	r.failures = failures
	return []byte("xlsx"), nil
}

func TestBillingExportWorkerIncludesFailedCallsInWorkbookAndRequestCount(t *testing.T) {
	repo := &billingExportTestRepo{
		summaries: []BillingExportSummary{{Model: "model-a", RequestCount: 2}},
		failures:  []BillingExportFailure{{RequestID: "failed-request"}},
	}
	storage := &recordingBillingExportStorage{billingExportStorageStub: billingExportStorageStub{configured: true}}
	renderer := &recordingBillingExportRenderer{}
	worker := NewBillingExportWorker(repo, storage, renderer, log.NewStdLogger(io.Discard))
	job := &BillingExportJob{
		ID: 44, WorkspaceID: 7, Period: "2026-07", PeriodType: "month", Timezone: "UTC",
		Attempt:    2,
		RangeStart: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
		RangeEnd:   time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC), FileName: "bill.xlsx",
		StorageLocator: &BillingExportStorageLocator{Bucket: "exports", Region: "us-east-1", Prefix: "billing"},
	}
	if err := worker.process(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if len(renderer.failures) != 1 || renderer.failures[0].RequestID != "failed-request" {
		t.Fatalf("renderer failures = %#v", renderer.failures)
	}
	if repo.readyRequests != 3 {
		t.Fatalf("ready request count = %d, want 3", repo.readyRequests)
	}
}

func TestBillingExportWorkerPersistsResolvedLegacyStorageLocatorBeforeUpload(t *testing.T) {
	repo := &billingExportTestRepo{}
	storage := &recordingBillingExportStorage{billingExportStorageStub: billingExportStorageStub{configured: true}}
	worker := NewBillingExportWorker(repo, storage, &billingExportRendererStub{}, log.NewStdLogger(io.Discard))
	job := &BillingExportJob{
		ID: 45, WorkspaceID: 7, Period: "2026-07", PeriodType: "month", Timezone: "UTC",
		Attempt: 2, RangeStart: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
		RangeEnd: time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC), FileName: "bill.xlsx",
	}
	if err := worker.process(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if repo.storedLocator == nil || repo.storedLocator.Bucket != "exports" || job.StorageLocator != repo.storedLocator {
		t.Fatalf("resolved locator was not frozen before upload: job=%#v stored=%#v", job.StorageLocator, repo.storedLocator)
	}
}

func TestBillingExportWorkerDeletesUploadedObjectWhenReadyTransitionFails(t *testing.T) {
	repo := &billingExportTestRepo{markReadyErr: errors.New("write failed")}
	storage := &recordingBillingExportStorage{billingExportStorageStub: billingExportStorageStub{configured: true}}
	worker := NewBillingExportWorker(repo, storage, &billingExportRendererStub{}, log.NewStdLogger(io.Discard))
	job := &BillingExportJob{ID: 42, WorkspaceID: 7, Period: "2026-06", PeriodType: "month", Timezone: "UTC",
		Attempt:    3,
		RangeStart: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), RangeEnd: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), FileName: "bill.xlsx",
		StorageLocator: &BillingExportStorageLocator{Bucket: "exports", Region: "us-east-1", Prefix: "billing"}}
	if err := worker.process(context.Background(), job); err == nil {
		t.Fatal("process unexpectedly succeeded")
	}
	if storage.deleted == "" {
		t.Fatal("uploaded object was not deleted")
	}
	if want := "ws_7/2026/bex_16/attempt-3.xlsx"; storage.deleted != want {
		t.Fatalf("object key = %q, want %q", storage.deleted, want)
	}
}

func TestBillingExportObjectKeyIsAttemptScoped(t *testing.T) {
	job := &BillingExportJob{
		ID: 42, WorkspaceID: 7, RangeStart: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), Attempt: 1,
	}
	first := billingExportObjectKey(job)
	job.Attempt = 2
	second := billingExportObjectKey(job)
	if first == second || !strings.Contains(first, "attempt-1.xlsx") || !strings.Contains(second, "attempt-2.xlsx") {
		t.Fatalf("attempt object keys are not isolated: %q, %q", first, second)
	}
}
func (*billingExportStorageStub) PresignGet(context.Context, *BillingExportStorageLocator, string, string) (string, time.Time, error) {
	return "https://example.test/file", time.Now().Add(time.Minute), nil
}
func (*billingExportStorageStub) Delete(context.Context, *BillingExportStorageLocator, string) error {
	return nil
}

func TestResolveBillingExportPeriod(t *testing.T) {
	start, end, err := ResolveBillingExportPeriod("month", "2026-02", "Asia/Shanghai", time.Date(2026, 7, 21, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := start.Format(time.RFC3339), "2026-01-31T16:00:00Z"; got != want {
		t.Fatalf("start = %s, want %s", got, want)
	}
	if got, want := end.Format(time.RFC3339), "2026-02-28T16:00:00Z"; got != want {
		t.Fatalf("end = %s, want %s", got, want)
	}
}

func TestBillingExportCreateAuthorizationAndStorage(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	repo := &billingExportTestRepo{}
	storage := &billingExportStorageStub{configured: true}
	uc := NewBillingExportUsecase(repo, storage, ws, log.NewStdLogger(io.Discard))

	wsRepo.accesses[[2]int64{1, 10}] = &WorkspaceAccess{Role: RoleManager, MemberID: 20}
	wsRepo.workspace = &Workspace{ID: 10, Type: WorkspaceTypeEnterprise, Timezone: "America/New_York"}
	job, err := uc.Create(context.Background(), 1, 10, "day", "2026-07-20")
	if err != nil {
		t.Fatal(err)
	}
	if job.Status != BillingExportQueued || repo.created == nil {
		t.Fatalf("job = %#v, created = %#v", job, repo.created)
	}
	if job.Timezone != "America/New_York" ||
		job.RangeStart.Format(time.RFC3339) != "2026-07-20T04:00:00Z" ||
		job.RangeEnd.Format(time.RFC3339) != "2026-07-21T04:00:00Z" {
		t.Fatalf("job did not use workspace timezone: %#v", job)
	}

	wsRepo.accesses[[2]int64{2, 10}] = &WorkspaceAccess{Role: RoleMember, MemberID: 21}
	if _, err := uc.Create(context.Background(), 2, 10, "day", "2026-07-20"); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("member create err = %v", err)
	}

	storage.configured = false
	if _, err := uc.Create(context.Background(), 1, 10, "day", "2026-07-20"); apierr.From(err).Code != apierr.UpstreamError {
		t.Fatalf("unconfigured storage err = %v", err)
	}
	storage.configured = true
	storage.availableErr = errors.New("bucket unavailable")
	if _, err := uc.Create(context.Background(), 1, 10, "day", "2026-07-20"); apierr.From(err).Code != apierr.UpstreamError {
		t.Fatalf("unavailable storage err = %v", err)
	}
}

func TestBillingExportDownloadIsCreatorScoped(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.accesses[[2]int64{1, 10}] = &WorkspaceAccess{Role: RoleAdmin, MemberID: 20}
	repo := &billingExportTestRepo{items: []*BillingExportJob{{
		ID: 99, WorkspaceID: 10, RequestedByUserID: 1, Status: BillingExportReady,
		ObjectKey: "private/99.xlsx", FileName: "bill.xlsx", SHA256: "abc",
		StorageLocator: &BillingExportStorageLocator{Bucket: "exports", Region: "us-east-1"},
	}}}
	uc := NewBillingExportUsecase(repo, &billingExportStorageStub{configured: true}, ws, log.NewStdLogger(io.Discard))
	got, err := uc.DownloadURL(context.Background(), 1, 10, 99)
	if err != nil || got.URL == "" {
		t.Fatalf("download = %#v, %v", got, err)
	}
	if _, err := uc.DownloadURL(context.Background(), 2, 10, 99); err == nil {
		t.Fatal("other user must not download creator-scoped export")
	}
}

func TestBillingExportRetryRequeuesSameFailedJob(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.accesses[[2]int64{1, 10}] = &WorkspaceAccess{Role: RoleManager, MemberID: 20}
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	failed := &BillingExportJob{ID: 99, WorkspaceID: 10, RequestedByUserID: 1,
		PeriodType: "month", Period: "2026-07", Timezone: "UTC", RangeStart: start, RangeEnd: end,
		Status: BillingExportFailed, ErrorReason: "generation failed", FileName: "old.xlsx", Attempt: 3,
		ObjectKey: "old/attempt-3.xlsx", SHA256: "old-sha", SizeBytes: 42, RequestCount: 7}
	repo := &billingExportTestRepo{items: []*BillingExportJob{failed}}
	uc := NewBillingExportUsecase(repo, &billingExportStorageStub{configured: true}, ws, log.NewStdLogger(io.Discard))

	retried, err := uc.Retry(context.Background(), 1, 10, 99, "request-1")
	if err != nil {
		t.Fatal(err)
	}
	if retried != failed || retried.ID != failed.ID || retried.Status != BillingExportQueued || repo.created != nil {
		t.Fatalf("retried = %#v, created = %#v", retried, repo.created)
	}
	if retried.RangeStart != start || retried.RangeEnd != end || retried.Period != failed.Period || retried.Timezone != failed.Timezone {
		t.Fatalf("retry did not preserve frozen range: %#v", retried)
	}
	if retried.ErrorReason != "" || retried.DataAsOf != nil || retried.StartedAt != nil || retried.ReadyAt != nil {
		t.Fatalf("retry inherited terminal state: %#v", retried)
	}
	if retried.ObjectKey != "" || retried.SHA256 != "" || retried.SizeBytes != 0 || retried.RequestCount != 0 || retried.Attempt != 3 {
		t.Fatalf("retry did not reset output fields or changed attempt: %#v", retried)
	}

	failed.Status = BillingExportReady
	if _, err := uc.Retry(context.Background(), 1, 10, 99, "request-2"); apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("ready retry err = %v", err)
	}
}

func TestBillingExportRetryReplayDoesNotDependOnStorageProbe(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.accesses[[2]int64{1, 10}] = &WorkspaceAccess{Role: RoleManager, MemberID: 20}
	locator := &BillingExportStorageLocator{Bucket: "exports", Region: "us-east-1", Prefix: "billing"}
	failed := &BillingExportJob{
		ID: 99, WorkspaceID: 10, RequestedByUserID: 1,
		PeriodType: "month", Period: "2026-07", Timezone: "UTC",
		Status: BillingExportFailed, StorageLocator: locator,
	}
	repo := &billingExportTestRepo{items: []*BillingExportJob{failed}}
	storage := &billingExportStorageStub{configured: true, availableErr: errors.New("temporary outage")}
	uc := NewBillingExportUsecase(repo, storage, ws, log.NewStdLogger(io.Discard))

	first, err := uc.Retry(context.Background(), 1, 10, 99, "same-request")
	if err != nil {
		t.Fatalf("first retry should requeue without an availability probe: %v", err)
	}
	replayed, err := uc.Retry(context.Background(), 1, 10, 99, "same-request")
	if err != nil {
		t.Fatalf("same-key replay should return the existing task: %v", err)
	}
	if replayed.ID != first.ID || replayed.Status != BillingExportQueued {
		t.Fatalf("replayed = %#v, first = %#v", replayed, first)
	}
}

func TestBillingExportRetryWithLegacyMissingLocatorDoesNotReadStorageConfig(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.accesses[[2]int64{1, 10}] = &WorkspaceAccess{Role: RoleManager, MemberID: 20}
	failed := &BillingExportJob{
		ID: 99, WorkspaceID: 10, RequestedByUserID: 1,
		PeriodType: "month", Period: "2026-07", Timezone: "UTC",
		Status: BillingExportFailed,
	}
	repo := &billingExportTestRepo{items: []*BillingExportJob{failed}}
	storage := &billingExportStorageStub{configured: false, availableErr: errors.New("temporary outage")}
	uc := NewBillingExportUsecase(repo, storage, ws, log.NewStdLogger(io.Discard))

	first, err := uc.Retry(context.Background(), 1, 10, 99, "same-request")
	if err != nil {
		t.Fatalf("legacy retry must be a database transition even without a locator: %v", err)
	}
	replayed, err := uc.Retry(context.Background(), 1, 10, 99, "same-request")
	if err != nil || replayed.ID != first.ID || replayed.Status != BillingExportQueued {
		t.Fatalf("replayed = %#v, err = %v", replayed, err)
	}
}

func TestBillingExportConcurrentRetryReturnsOneJob(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.accesses[[2]int64{1, 10}] = &WorkspaceAccess{Role: RoleManager, MemberID: 20}
	failed := &BillingExportJob{ID: 99, WorkspaceID: 10, RequestedByUserID: 1,
		PeriodType: "month", Period: "2026-07", Timezone: "UTC",
		RangeStart: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), RangeEnd: time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
		Status: BillingExportFailed}
	repo := &billingExportTestRepo{items: []*BillingExportJob{failed}}
	uc := NewBillingExportUsecase(repo, &billingExportStorageStub{configured: true}, ws, log.NewStdLogger(io.Discard))

	results := make(chan *BillingExportJob, 2)
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			job, err := uc.Retry(context.Background(), 1, 10, 99, "same-request")
			results <- job
			errs <- err
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var id int64
	for job := range results {
		if job == nil {
			t.Fatal("nil retry job")
		}
		if id == 0 {
			id = job.ID
		} else if job.ID != id {
			t.Fatalf("concurrent retry IDs differ: %d != %d", job.ID, id)
		}
	}
}

func TestBillingExportRetryReusesIDAfterAnotherFailedAttempt(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.accesses[[2]int64{1, 10}] = &WorkspaceAccess{Role: RoleManager, MemberID: 20}
	failed := &BillingExportJob{ID: 99, WorkspaceID: 10, RequestedByUserID: 1,
		PeriodType: "month", Period: "2026-07", Timezone: "UTC",
		RangeStart: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), RangeEnd: time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
		Status: BillingExportFailed}
	repo := &billingExportTestRepo{items: []*BillingExportJob{failed}}
	uc := NewBillingExportUsecase(repo, &billingExportStorageStub{configured: true}, ws, log.NewStdLogger(io.Discard))

	first, err := uc.Retry(context.Background(), 1, 10, 99, "request-1")
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != 99 {
		t.Fatalf("first retry changed ID to %d", first.ID)
	}
	failed.Status = BillingExportFailed
	failed.ErrorReason = "failed again"
	second, err := uc.Retry(context.Background(), 1, 10, 99, "request-2")
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != 99 || second != failed || second.Status != BillingExportQueued {
		t.Fatalf("second retry = %#v", second)
	}
}

func TestBillingExportDeleteRejectsRunningAndCleansReadyObject(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.accesses[[2]int64{1, 10}] = &WorkspaceAccess{Role: RoleAdmin, MemberID: 20}
	ready := &BillingExportJob{ID: 99, WorkspaceID: 10, RequestedByUserID: 1, Status: BillingExportReady,
		ObjectKey: "private/99.xlsx", StorageLocator: &BillingExportStorageLocator{Bucket: "exports", Region: "us-east-1"}}
	repo := &billingExportTestRepo{items: []*BillingExportJob{ready}, deleteOK: true}
	storage := &recordingBillingExportStorage{billingExportStorageStub: billingExportStorageStub{configured: true}}
	uc := NewBillingExportUsecase(repo, storage, ws, log.NewStdLogger(io.Discard))

	if err := uc.Delete(context.Background(), 1, 10, 99); err != nil {
		t.Fatal(err)
	}
	if repo.deletedID != 99 || storage.deleted != ready.ObjectKey {
		t.Fatalf("deleted id = %d, object = %q", repo.deletedID, storage.deleted)
	}

	running := &BillingExportJob{ID: 100, WorkspaceID: 10, RequestedByUserID: 1, Status: BillingExportRunning}
	repo.items = []*BillingExportJob{running}
	repo.deletedID = 0
	if err := uc.Delete(context.Background(), 1, 10, 100); apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("running delete err = %v", err)
	}
	if repo.deletedID != 0 {
		t.Fatal("running job reached repository delete")
	}

	queued := &BillingExportJob{ID: 101, WorkspaceID: 10, RequestedByUserID: 1, Status: BillingExportQueued}
	repo.items = []*BillingExportJob{queued}
	if err := uc.Delete(context.Background(), 1, 10, 101); apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("queued delete err = %v", err)
	}
}

func TestBillingExportDeleteSucceedsWhenBestEffortObjectCleanupFails(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.accesses[[2]int64{1, 10}] = &WorkspaceAccess{Role: RoleAdmin, MemberID: 20}
	ready := &BillingExportJob{ID: 99, WorkspaceID: 10, RequestedByUserID: 1, Status: BillingExportReady,
		ObjectKey: "private/99.xlsx", StorageLocator: &BillingExportStorageLocator{Bucket: "exports", Region: "us-east-1"}}
	repo := &billingExportTestRepo{items: []*BillingExportJob{ready}, deleteOK: true}
	storage := &recordingBillingExportStorage{
		billingExportStorageStub: billingExportStorageStub{configured: true},
		deleteErr:                errors.New("s3 unavailable"),
	}
	uc := NewBillingExportUsecase(repo, storage, ws, log.NewStdLogger(io.Discard))

	if err := uc.Delete(context.Background(), 1, 10, 99); err != nil {
		t.Fatalf("delete err = %v", err)
	}
	if repo.deletedID != 99 || storage.deleted != ready.ObjectKey {
		t.Fatalf("deleted id = %d, attempted object = %q", repo.deletedID, storage.deleted)
	}
}

func TestBillingExportActionsAreCreatorScopedWithinWorkspace(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.accesses[[2]int64{1, 10}] = &WorkspaceAccess{Role: RoleAdmin, MemberID: 20}
	wsRepo.accesses[[2]int64{2, 10}] = &WorkspaceAccess{Role: RoleManager, MemberID: 21}
	failed := &BillingExportJob{ID: 99, WorkspaceID: 10, RequestedByUserID: 1, Status: BillingExportFailed}
	repo := &billingExportTestRepo{items: []*BillingExportJob{failed}, deleteOK: true}
	storage := &recordingBillingExportStorage{billingExportStorageStub: billingExportStorageStub{configured: true}}
	uc := NewBillingExportUsecase(repo, storage, ws, log.NewStdLogger(io.Discard))

	if _, err := uc.Retry(context.Background(), 2, 10, 99, "other-user"); apierr.From(err).Code != apierr.ResourceNotFound {
		t.Fatalf("other creator retry err = %v", err)
	}
	if repo.created != nil {
		t.Fatal("other creator created a retry")
	}
	if err := uc.Delete(context.Background(), 2, 10, 99); apierr.From(err).Code != apierr.ResourceNotFound {
		t.Fatalf("other creator delete err = %v", err)
	}
	if repo.deletedID != 0 || storage.deleted != "" {
		t.Fatal("other creator deleted task or object")
	}
}
