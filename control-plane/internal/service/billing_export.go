package service

import (
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type BillingExportService struct{ uc *biz.BillingExportUsecase }

func NewBillingExportService(uc *biz.BillingExportUsecase) *BillingExportService {
	return &BillingExportService{uc: uc}
}

type billingExportView struct {
	ID           string  `json:"id"`
	WorkspaceID  string  `json:"workspace_id"`
	PeriodType   string  `json:"period_type"`
	Period       string  `json:"period"`
	Timezone     string  `json:"timezone"`
	RangeStart   string  `json:"range_start"`
	RangeEnd     string  `json:"range_end"`
	DataAsOf     *string `json:"data_as_of"`
	Status       string  `json:"status"`
	FileName     string  `json:"file_name"`
	SizeBytes    int64   `json:"size_bytes"`
	RequestCount int64   `json:"request_count"`
	ErrorReason  *string `json:"error_reason"`
	RequestedAt  string  `json:"requested_at"`
	StartedAt    *string `json:"started_at"`
	ReadyAt      *string `json:"ready_at"`
}

func toBillingExportView(job *biz.BillingExportJob) billingExportView {
	view := billingExportView{ID: idcodec.Encode(idcodec.PrefixBillingExport, job.ID), WorkspaceID: idcodec.Encode(idcodec.PrefixWorkspace, job.WorkspaceID), PeriodType: job.PeriodType,
		Period: job.Period, Timezone: job.Timezone, RangeStart: job.RangeStart.UTC().Format(time.RFC3339),
		RangeEnd: job.RangeEnd.UTC().Format(time.RFC3339), Status: job.Status, FileName: job.FileName,
		SizeBytes: job.SizeBytes, RequestCount: job.RequestCount,
		RequestedAt: job.RequestedAt.UTC().Format(time.RFC3339)}
	if job.DataAsOf != nil {
		value := job.DataAsOf.UTC().Format(time.RFC3339)
		view.DataAsOf = &value
	}
	if job.ErrorReason != "" {
		value := job.ErrorReason
		view.ErrorReason = &value
	}
	if job.StartedAt != nil {
		value := job.StartedAt.UTC().Format(time.RFC3339)
		view.StartedAt = &value
	}
	if job.ReadyAt != nil {
		value := job.ReadyAt.UTC().Format(time.RFC3339)
		view.ReadyAt = &value
	}
	return view
}

type createBillingExportRequest struct {
	WorkspaceID string `json:"workspace_id"`
	PeriodType  string `json:"period_type"`
	Period      string `json:"period"`
}

type billingExportActionRequest struct {
	WorkspaceID string `json:"workspace_id"`
	ExportID    string `json:"export_id"`
}

func decodeBillingExportActionRequest(ctx transporthttp.Context) (int64, int64, error) {
	var req billingExportActionRequest
	if err := bindJSON(ctx, &req); err != nil {
		return 0, 0, err
	}
	workspaceID, err := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if err != nil {
		return 0, 0, apierr.New(apierr.ValidationFailed, "invalid workspace_id")
	}
	exportID, err := idcodec.Decode(idcodec.PrefixBillingExport, req.ExportID)
	if err != nil {
		return 0, 0, apierr.New(apierr.ValidationFailed, "invalid export_id")
	}
	return workspaceID, exportID, nil
}

func (s *BillingExportService) Create(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req createBillingExportRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	workspaceID, err := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if err != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	job, err := s.uc.Create(ctx, userID, workspaceID, req.PeriodType, req.Period)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toBillingExportView(job))
}

func (s *BillingExportService) List(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	workspaceID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 20))
	jobs, total, err := s.uc.List(ctx, userID, workspaceID, page.Offset(), page.Limit())
	if err != nil {
		return fail(ctx, err)
	}
	items := make([]billingExportView, 0, len(jobs))
	for _, job := range jobs {
		items = append(items, toBillingExportView(job))
	}
	return success(ctx, pagination.NewPage(items, total, page))
}

func (s *BillingExportService) DownloadURL(ctx transporthttp.Context) error {
	ctx.Response().Header().Set("Cache-Control", "no-store")
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	workspaceID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	exportID, err := idcodec.Decode(idcodec.PrefixBillingExport, ctx.Query().Get("export_id"))
	if err != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid export_id"))
	}
	download, err := s.uc.DownloadURL(ctx, userID, workspaceID, exportID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"url": download.URL, "expires_at": download.ExpiresAt.UTC().Format(time.RFC3339)})
}

func (s *BillingExportService) Retry(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	workspaceID, exportID, err := decodeBillingExportActionRequest(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	job, err := s.uc.Retry(ctx, userID, workspaceID, exportID, ctx.Request().Header.Get("Idempotency-Key"))
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toBillingExportView(job))
}

func (s *BillingExportService) Delete(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	workspaceID, exportID, err := decodeBillingExportActionRequest(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	if err := s.uc.Delete(ctx, userID, workspaceID, exportID); err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]bool{"deleted": true})
}
