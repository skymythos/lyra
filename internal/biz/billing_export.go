package biz

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

const (
	BillingExportQueued  = "queued"
	BillingExportRunning = "running"
	BillingExportReady   = "ready"
	BillingExportFailed  = "failed"

	// BillingExportFailureRowLimit bounds workbook memory and stays well below
	// Excel's per-sheet row limit after the header row.
	BillingExportFailureRowLimit = 100_000
)

type BillingExportJob struct {
	ID                int64
	WorkspaceID       int64
	RequestedByUserID int64
	PeriodType        string
	Period            string
	Timezone          string
	RangeStart        time.Time
	RangeEnd          time.Time
	DataAsOf          *time.Time
	Status            string
	ObjectKey         string
	FileName          string
	SHA256            string
	SizeBytes         int64
	RequestCount      int64
	ErrorReason       string
	Attempt           int
	RequestedAt       time.Time
	QueuedAt          time.Time
	StartedAt         *time.Time
	ReadyAt           *time.Time
	StorageLocator    *BillingExportStorageLocator
}

// BillingExportStorageLocator freezes the non-secret object-store location
// used by a job. Credentials intentionally remain in the live system config so
// operators can rotate them without copying secrets into every export row.
type BillingExportStorageLocator struct {
	Bucket             string `json:"bucket"`
	Region             string `json:"region"`
	Prefix             string `json:"prefix"`
	EndpointURL        string `json:"endpoint_url,omitempty"`
	PresignEndpointURL string `json:"presign_endpoint_url,omitempty"`
	ForcePathStyle     bool   `json:"force_path_style"`
}

type BillingExportSummary struct {
	Vendor            string
	Family            string
	Model             string
	RequestCount      int64
	OriginalAmountUSD string
	ActualAmountUSD   string
}

type BillingExportDetail struct {
	Vendor            string
	Family            string
	Model             string
	ItemID            string
	Unit              string
	PriceUnit         string
	UnitPriceUSD      string `gorm:"column:unit_price_usd"`
	Quantity          string
	OriginalAmountUSD string
	ActualAmountUSD   string
	RequestCount      int64
}

type BillingExportFailure struct {
	Time          time.Time
	RequestID     string
	MemberName    string
	APIKeyName    string
	Model         string
	ResponseModel string
	DurationMs    int
	ErrorCode     string
}

type BillingExportRepo interface {
	Create(ctx context.Context, job *BillingExportJob) error
	Retry(ctx context.Context, workspaceID, userID, exportID int64, retryRequestHash string, locator *BillingExportStorageLocator) (*BillingExportJob, error)
	List(ctx context.Context, workspaceID, userID int64, offset, limit int) ([]*BillingExportJob, int64, error)
	Get(ctx context.Context, workspaceID, userID, exportID int64) (*BillingExportJob, error)
	Delete(ctx context.Context, workspaceID, userID, exportID int64, expectedStatus string) (bool, error)
	ClaimNext(ctx context.Context) (*BillingExportJob, error)
	Materialize(ctx context.Context, jobID, workspaceID int64, attempt int, start, end time.Time) ([]BillingExportSummary, []BillingExportDetail, []BillingExportFailure, time.Time, error)
	FailStale(ctx context.Context, olderThan time.Time) ([]*BillingExportJob, error)
	SetStorageLocator(ctx context.Context, id int64, attempt int, locator *BillingExportStorageLocator) error
	MarkReady(ctx context.Context, id int64, attempt int, objectKey, sha256 string, sizeBytes, requestCount int64) error
	MarkFailed(ctx context.Context, id int64, attempt int, reason string) error
}

type BillingExportStorage interface {
	CurrentLocator() (*BillingExportStorageLocator, error)
	Available(ctx context.Context, locator *BillingExportStorageLocator) error
	Put(ctx context.Context, locator *BillingExportStorageLocator, objectKey, fileName string, content []byte, sha256 string) error
	PresignGet(ctx context.Context, locator *BillingExportStorageLocator, objectKey, fileName string) (string, time.Time, error)
	Delete(ctx context.Context, locator *BillingExportStorageLocator, objectKey string) error
}

type BillingExportRenderer interface {
	Render(job *BillingExportJob, summaries []BillingExportSummary, details []BillingExportDetail, failures []BillingExportFailure) ([]byte, error)
}

type BillingExportDownload struct {
	URL       string
	ExpiresAt time.Time
	SHA256    string
}

type BillingExportUsecase struct {
	repo    BillingExportRepo
	storage BillingExportStorage
	ws      *WorkspaceUsecase
	log     *log.Helper
}

func NewBillingExportUsecase(repo BillingExportRepo, storage BillingExportStorage, ws *WorkspaceUsecase, logger log.Logger) *BillingExportUsecase {
	return &BillingExportUsecase{repo: repo, storage: storage, ws: ws, log: log.NewHelper(logger)}
}

func (uc *BillingExportUsecase) Create(ctx context.Context, userID, workspaceID int64, periodType, period string) (*BillingExportJob, error) {
	workspace, err := uc.ws.RequireBillingExportWorkspace(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	locator, err := uc.availableStorage(ctx)
	if err != nil {
		uc.log.Errorw("msg", "billing_export_create_storage", "workspace_id", workspaceID, "err", err)
		return nil, err
	}
	timezone := workspace.Timezone
	start, end, err := ResolveBillingExportPeriod(periodType, period, timezone, time.Now())
	if err != nil {
		return nil, err
	}
	job := newQueuedBillingExportJob(userID, workspaceID, periodType, period, timezone, start, end, locator)
	if err := uc.repo.Create(ctx, job); err != nil {
		uc.log.Errorw("msg", "billing_export_create_repo", "workspace_id", workspaceID, "err", err)
		return nil, err
	}
	return job, nil
}

func (uc *BillingExportUsecase) List(ctx context.Context, userID, workspaceID int64, offset, limit int) ([]*BillingExportJob, int64, error) {
	if err := uc.authorize(ctx, userID, workspaceID); err != nil {
		return nil, 0, err
	}
	return uc.repo.List(ctx, workspaceID, userID, offset, limit)
}

func (uc *BillingExportUsecase) DownloadURL(ctx context.Context, userID, workspaceID, exportID int64) (*BillingExportDownload, error) {
	if err := uc.authorize(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	job, err := uc.repo.Get(ctx, workspaceID, userID, exportID)
	if err != nil {
		return nil, err
	}
	if job == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "billing export not found")
	}
	if job.Status != BillingExportReady || strings.TrimSpace(job.ObjectKey) == "" {
		return nil, apierr.New(apierr.Conflict, "billing export is not ready").WithDetails(map[string]any{"status": job.Status})
	}
	locator := job.StorageLocator
	if locator == nil {
		locator, err = uc.storage.CurrentLocator()
		if err != nil || locator == nil {
			return nil, apierr.New(apierr.UpstreamError, "billing export storage unavailable").WithCause(err)
		}
	}
	url, expiresAt, err := uc.storage.PresignGet(ctx, locator, job.ObjectKey, job.FileName)
	if err != nil {
		return nil, apierr.New(apierr.UpstreamError, "create billing export download URL").WithCause(err)
	}
	return &BillingExportDownload{URL: url, ExpiresAt: expiresAt, SHA256: job.SHA256}, nil
}

func (uc *BillingExportUsecase) Retry(ctx context.Context, userID, workspaceID, exportID int64, retryRequestKey string) (*BillingExportJob, error) {
	if err := uc.authorize(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	previous, err := uc.repo.Get(ctx, workspaceID, userID, exportID)
	if err != nil {
		return nil, err
	}
	if previous == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "billing export not found")
	}
	retryRequestHash := ""
	if retryRequestKey = strings.TrimSpace(retryRequestKey); retryRequestKey != "" {
		sum := sha256.Sum256([]byte(retryRequestKey))
		retryRequestHash = hex.EncodeToString(sum[:])
	}
	locator := previous.StorageLocator
	job, err := uc.repo.Retry(ctx, workspaceID, userID, exportID, retryRequestHash, locator)
	if err != nil {
		return nil, err
	}
	if job == nil {
		return nil, apierr.New(apierr.Conflict, "only failed billing exports can be retried").
			WithDetails(map[string]any{"status": previous.Status})
	}
	return job, nil
}

func (uc *BillingExportUsecase) Delete(ctx context.Context, userID, workspaceID, exportID int64) error {
	if err := uc.authorize(ctx, userID, workspaceID); err != nil {
		return err
	}
	job, err := uc.repo.Get(ctx, workspaceID, userID, exportID)
	if err != nil {
		return err
	}
	if job == nil {
		return apierr.New(apierr.ResourceNotFound, "billing export not found")
	}
	if job.Status == BillingExportQueued || job.Status == BillingExportRunning {
		return apierr.New(apierr.Conflict, "active billing exports cannot be deleted").
			WithDetails(map[string]any{"status": job.Status})
	}
	deleted, err := uc.repo.Delete(ctx, workspaceID, userID, exportID, job.Status)
	if err != nil {
		return err
	}
	if !deleted {
		return apierr.New(apierr.Conflict, "billing export status changed; refresh and try again")
	}
	if strings.TrimSpace(job.ObjectKey) != "" && uc.storage != nil {
		locator := job.StorageLocator
		if locator == nil {
			locator, err = uc.storage.CurrentLocator()
		}
		if err != nil || locator == nil {
			uc.log.Warnw("msg", "billing_export_delete_object_locator", "export_id", exportID, "err", err)
		} else if err := uc.storage.Delete(ctx, locator, job.ObjectKey); err != nil {
			uc.log.Warnw("msg", "billing_export_delete_object", "export_id", exportID, "err", err)
		}
	}
	return nil
}

func newQueuedBillingExportJob(userID, workspaceID int64, periodType, period, timezone string,
	start, end time.Time, locator *BillingExportStorageLocator) *BillingExportJob {
	now := time.Now().UTC()
	return &BillingExportJob{
		ID: newID(), WorkspaceID: workspaceID, RequestedByUserID: userID,
		PeriodType: periodType, Period: period, Timezone: timezone,
		RangeStart: start, RangeEnd: end, Status: BillingExportQueued,
		FileName:    billingExportFileName(periodType, period, timezone),
		RequestedAt: now, QueuedAt: now, StorageLocator: locator,
	}
}

func (uc *BillingExportUsecase) authorize(ctx context.Context, userID, workspaceID int64) error {
	return uc.ws.RequireBillingExportAccess(ctx, userID, workspaceID)
}

func (uc *BillingExportUsecase) availableStorage(ctx context.Context) (*BillingExportStorageLocator, error) {
	if uc.storage == nil {
		return nil, apierr.New(apierr.UpstreamError, "billing export storage unavailable")
	}
	locator, err := uc.storage.CurrentLocator()
	if err != nil || locator == nil {
		return nil, apierr.New(apierr.UpstreamError, "billing export storage unavailable").WithCause(err)
	}
	if err := uc.storage.Available(ctx, locator); err != nil {
		return nil, apierr.New(apierr.UpstreamError, "billing export storage unavailable").WithCause(err)
	}
	return locator, nil
}

var (
	dayPeriodPattern   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	monthPeriodPattern = regexp.MustCompile(`^\d{4}-\d{2}$`)
	yearPeriodPattern  = regexp.MustCompile(`^\d{4}$`)
)

func ResolveBillingExportPeriod(periodType, period, timezone string, now time.Time) (time.Time, time.Time, error) {
	loc, err := time.LoadLocation(strings.TrimSpace(timezone))
	if err != nil || strings.TrimSpace(timezone) == "" {
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "timezone must be a valid IANA timezone")
	}
	var layout string
	var valid bool
	switch periodType {
	case "day":
		layout, valid = "2006-01-02", dayPeriodPattern.MatchString(period)
	case "month":
		layout, valid = "2006-01", monthPeriodPattern.MatchString(period)
	case "year":
		layout, valid = "2006", yearPeriodPattern.MatchString(period)
	default:
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "period_type must be day, month or year")
	}
	if !valid {
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "period has invalid format")
	}
	parsed, err := time.Parse(layout, period)
	if err != nil {
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "period is invalid")
	}
	year, month, day := parsed.Date()
	start, err := localDateStart(year, month, day, loc)
	if err != nil {
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "period begins on a skipped civil date")
	}
	endDate := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	switch periodType {
	case "day":
		endDate = endDate.AddDate(0, 0, 1)
	case "month":
		endDate = endDate.AddDate(0, 1, 0)
	case "year":
		endDate = endDate.AddDate(1, 0, 0)
	}
	endYear, endMonth, endDay := endDate.Date()
	end, err := localDateStart(endYear, endMonth, endDay, loc)
	if err != nil {
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "period ends on a skipped civil date")
	}
	if start.After(now) {
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "future periods are not allowed")
	}
	return start.UTC(), end.UTC(), nil
}

func localDateStart(year int, month time.Month, day int, loc *time.Location) (time.Time, error) {
	target := year*10000 + int(month)*100 + day
	anchor := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	from := anchor.Add(-36 * time.Hour)
	to := anchor.Add(36 * time.Hour)
	previous := from
	for probe := from; !probe.After(to); probe = probe.Add(time.Minute) {
		py, pm, pd := probe.In(loc).Date()
		if py*10000+int(pm)*100+pd != target {
			previous = probe
			continue
		}
		lo, hi := previous, probe
		for hi.Sub(lo) > time.Nanosecond {
			mid := lo.Add(hi.Sub(lo) / 2)
			my, mm, md := mid.In(loc).Date()
			if my*10000+int(mm)*100+md < target {
				lo = mid
			} else {
				hi = mid
			}
		}
		return hi, nil
	}
	return time.Time{}, fmt.Errorf("civil date does not exist in timezone")
}

func billingExportFileName(periodType, period, timezone string) string {
	tz := strings.NewReplacer("/", "-", "\\", "-", " ", "-").Replace(timezone)
	return fmt.Sprintf("bill_%s_%s_%s.xlsx", periodType, period, tz)
}

func billingExportObjectKey(job *BillingExportJob) string {
	return fmt.Sprintf("%s/%04d/%s/attempt-%d.xlsx", idcodec.Encode(idcodec.PrefixWorkspace, job.WorkspaceID), job.RangeStart.Year(), idcodec.Encode(idcodec.PrefixBillingExport, job.ID), job.Attempt)
}

type BillingExportWorker struct {
	repo     BillingExportRepo
	storage  BillingExportStorage
	renderer BillingExportRenderer
	log      *log.Helper
	interval time.Duration
	stop     chan struct{}
	done     chan struct{}
}

func NewBillingExportWorker(repo BillingExportRepo, storage BillingExportStorage, renderer BillingExportRenderer, logger log.Logger) *BillingExportWorker {
	return &BillingExportWorker{repo: repo, storage: storage, renderer: renderer, log: log.NewHelper(logger), interval: 5 * time.Second, stop: make(chan struct{}), done: make(chan struct{})}
}

func (w *BillingExportWorker) Start(context.Context) error {
	go w.loop()
	return nil
}

func (w *BillingExportWorker) Stop(ctx context.Context) error {
	close(w.stop)
	select {
	case <-w.done:
	case <-ctx.Done():
		return ctx.Err()
	}
	return nil
}

func (w *BillingExportWorker) loop() {
	defer close(w.done)
	w.runOnce(context.Background())
	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-w.stop:
			return
		case <-ticker.C:
			w.runOnce(context.Background())
		}
	}
}

func (w *BillingExportWorker) runOnce(ctx context.Context) {
	stale, err := w.repo.FailStale(ctx, time.Now().Add(-30*time.Minute))
	if err != nil {
		w.log.Errorw("msg", "billing_export_stale_fail", "err", err)
		return
	}
	for _, job := range stale {
		if w.storage != nil && job.StorageLocator != nil {
			if err := w.storage.Delete(ctx, job.StorageLocator, billingExportObjectKey(job)); err != nil {
				w.log.Warnw("msg", "billing_export_stale_delete", "export_id", job.ID, "err", err)
			}
		} else {
			w.log.Warnw("msg", "billing_export_stale_delete_skipped", "export_id", job.ID)
		}
	}
	if w.storage == nil {
		return
	}
	for {
		job, err := w.repo.ClaimNext(ctx)
		if err != nil {
			w.log.Errorw("msg", "billing_export_claim", "err", err)
			return
		}
		if job == nil {
			return
		}
		if err := w.process(ctx, job); err != nil {
			w.log.Errorw("msg", "billing_export_generate", "export_id", job.ID, "err", err)
			_ = w.repo.MarkFailed(ctx, job.ID, job.Attempt, "Billing export generation failed. Retry the task.")
		}
	}
}

func (w *BillingExportWorker) process(ctx context.Context, job *BillingExportJob) error {
	if job.StorageLocator == nil {
		locator, err := w.storage.CurrentLocator()
		if err != nil {
			return fmt.Errorf("load billing export storage locator: %w", err)
		}
		if locator == nil {
			return fmt.Errorf("billing export storage locator is missing")
		}
		if err := w.repo.SetStorageLocator(ctx, job.ID, job.Attempt, locator); err != nil {
			return fmt.Errorf("persist billing export storage locator: %w", err)
		}
		job.StorageLocator = locator
	}
	summaries, details, failures, dataAsOf, err := w.repo.Materialize(ctx, job.ID, job.WorkspaceID, job.Attempt, job.RangeStart, job.RangeEnd)
	if err != nil {
		return err
	}
	job.DataAsOf = &dataAsOf
	content, err := w.renderer.Render(job, summaries, details, failures)
	if err != nil {
		return fmt.Errorf("build workbook: %w", err)
	}
	hash := sha256.Sum256(content)
	sha := hex.EncodeToString(hash[:])
	objectKey := billingExportObjectKey(job)
	if err := w.storage.Put(ctx, job.StorageLocator, objectKey, job.FileName, content, sha); err != nil {
		return fmt.Errorf("upload workbook: %w", err)
	}
	var requests int64
	for _, summary := range summaries {
		requests += summary.RequestCount
	}
	requests += int64(len(failures))
	if err := w.repo.MarkReady(ctx, job.ID, job.Attempt, objectKey, sha, int64(len(content)), requests); err != nil {
		_ = w.storage.Delete(ctx, job.StorageLocator, objectKey)
		return fmt.Errorf("mark workbook ready: %w", err)
	}
	return nil
}
