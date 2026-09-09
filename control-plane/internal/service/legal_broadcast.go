package service

import (
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type LegalNotificationService struct{ uc *biz.LegalNotificationUsecase }

func NewLegalNotificationService(uc *biz.LegalNotificationUsecase) *LegalNotificationService {
	return &LegalNotificationService{uc: uc}
}

type legalNotificationJobView struct {
	ID                    string  `json:"id"`
	LegalRevision         int64   `json:"legal_revision"`
	Status                string  `json:"status"`
	TotalRecipients       int64   `json:"total_recipients"`
	SiteNotified          int64   `json:"site_notified"`
	Queued                int64   `json:"queued"`
	Skipped               int64   `json:"skipped"`
	CursorUserID          int64   `json:"cursor_user_id"`
	AudienceSnapshottedAt *string `json:"audience_snapshotted_at,omitempty"`
	LastError             *string `json:"last_error,omitempty"`
	StartedAt             *string `json:"started_at,omitempty"`
	CompletedAt           *string `json:"completed_at,omitempty"`
	CreatedAt             string  `json:"created_at"`
	UpdatedAt             string  `json:"updated_at"`
}

func toLegalNotificationJobView(job *biz.LegalNotificationJob) legalNotificationJobView {
	view := legalNotificationJobView{
		ID:            idcodec.Encode(idcodec.PrefixLegalBroadcast, job.ID),
		LegalRevision: job.LegalRevision, Status: job.Status,
		TotalRecipients: job.TotalRecipients, SiteNotified: job.SiteNotified,
		Queued: job.MailQueued, Skipped: job.Skipped,
		CursorUserID: job.CursorUserID,
		CreatedAt:    job.CreatedAt.UTC().Format(time.RFC3339),
		UpdatedAt:    job.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if job.LastError != "" {
		view.LastError = &job.LastError
	}
	if job.StartedAt != nil {
		value := job.StartedAt.UTC().Format(time.RFC3339)
		view.StartedAt = &value
	}
	if job.AudienceSnapshottedAt != nil {
		value := job.AudienceSnapshottedAt.UTC().Format(time.RFC3339)
		view.AudienceSnapshottedAt = &value
	}
	if job.CompletedAt != nil {
		value := job.CompletedAt.UTC().Format(time.RFC3339)
		view.CompletedAt = &value
	}
	return view
}

// List exposes static fan-out planning progress. Per-message delivery state is
// intentionally absent and remains authoritative in tclaw-admin.
func (s *LegalNotificationService) List(ctx transporthttp.Context) error {
	q := ctx.Query()
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 20))
	items, total, err := s.uc.List(ctx, page.Offset(), page.Limit())
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]legalNotificationJobView, 0, len(items))
	for _, job := range items {
		views = append(views, toLegalNotificationJobView(job))
	}
	return success(ctx, pagination.NewPage(views, total, page))
}

func (s *LegalNotificationService) Get(ctx transporthttp.Context) error {
	id, err := idcodec.Decode(idcodec.PrefixLegalBroadcast, ctx.Query().Get("id"))
	if err != nil || id <= 0 {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid legal mail broadcast id"))
	}
	job, err := s.uc.Get(ctx, id)
	if err != nil {
		return fail(ctx, err)
	}
	if job == nil {
		return fail(ctx, apierr.New(apierr.ResourceNotFound, "legal mail broadcast not found"))
	}
	return success(ctx, toLegalNotificationJobView(job))
}
