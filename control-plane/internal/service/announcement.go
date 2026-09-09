package service

import (
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type AnnouncementService struct{ uc *biz.AnnouncementUsecase }

func NewAnnouncementService(uc *biz.AnnouncementUsecase) *AnnouncementService {
	return &AnnouncementService{uc: uc}
}

type localizedAnnouncementContent struct {
	Title          map[string]string `json:"title"`
	Summary        map[string]string `json:"summary"`
	Body           map[string]string `json:"body"`
	HighlightTitle map[string]string `json:"highlight_title,omitempty"`
	HighlightBody  map[string]string `json:"highlight_body,omitempty"`
	CTALabel       map[string]string `json:"cta_label"`
	EmailSubject   map[string]string `json:"email_subject,omitempty"`
	EmailPreheader map[string]string `json:"email_preheader,omitempty"`
}

type announcementView struct {
	ID          string                       `json:"id"`
	Slug        string                       `json:"slug"`
	Category    string                       `json:"category"`
	Severity    string                       `json:"severity"`
	ModelSlug   string                       `json:"model_slug,omitempty"`
	Content     localizedAnnouncementContent `json:"content"`
	PublishedAt string                       `json:"published_at"`
	Delivery    *announcementDeliveryView    `json:"delivery,omitempty"`
}

type announcementDeliveryView struct {
	Status          string `json:"status"`
	TotalRecipients int64  `json:"total_recipients"`
	SiteNotified    int64  `json:"site_notified"`
	MailQueued      int64  `json:"mail_queued"`
	Skipped         int64  `json:"skipped"`
	LastError       string `json:"last_error,omitempty"`
}

func toAnnouncementView(item *biz.Announcement, includeDelivery bool) announcementView {
	view := announcementView{
		ID: idcodec.Encode(idcodec.PrefixAnnouncement, item.ID), Slug: item.Slug,
		Category: item.Category, Severity: item.Severity, ModelSlug: item.ModelSlug,
		Content: localizedAnnouncementContent{
			Title: item.Content.Title, Summary: item.Content.Summary, Body: item.Content.Body,
			HighlightTitle: item.Content.HighlightTitle, HighlightBody: item.Content.HighlightBody,
			CTALabel: item.Content.CTALabel,
		},
		PublishedAt: item.PublishedAt.UTC().Format(time.RFC3339),
	}
	if includeDelivery {
		view.Content.EmailSubject = item.Content.EmailSubject
		view.Content.EmailPreheader = item.Content.EmailPreheader
		view.Delivery = &announcementDeliveryView{
			Status: item.Delivery.Status, TotalRecipients: item.Delivery.TotalRecipients,
			SiteNotified: item.Delivery.SiteNotified, MailQueued: item.Delivery.MailQueued,
			Skipped: item.Delivery.Skipped, LastError: item.Delivery.LastError,
		}
	}
	return view
}

type publishAnnouncementRequest struct {
	Slug      string                       `json:"slug"`
	Category  string                       `json:"category"`
	Severity  string                       `json:"severity"`
	ModelSlug string                       `json:"model_slug"`
	Content   localizedAnnouncementContent `json:"content"`
}

func (s *AnnouncementService) AdminPublish(ctx transporthttp.Context) error {
	var req publishAnnouncementRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	result, err := s.uc.Publish(ctx, &biz.Announcement{
		Slug: req.Slug, Category: req.Category, Severity: req.Severity, ModelSlug: req.ModelSlug,
		Content: biz.AnnouncementContent{
			Title: req.Content.Title, Summary: req.Content.Summary, Body: req.Content.Body,
			HighlightTitle: req.Content.HighlightTitle, HighlightBody: req.Content.HighlightBody,
			CTALabel: req.Content.CTALabel, EmailSubject: req.Content.EmailSubject,
			EmailPreheader: req.Content.EmailPreheader,
		},
	})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{
		"announcement": toAnnouncementView(result.Announcement, true), "recipients": result.Recipients,
		"mail_recipients": result.MailRecipients, "created": result.Created,
	})
}

func (s *AnnouncementService) List(ctx transporthttp.Context) error {
	q := ctx.Query()
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 10))
	items, total, err := s.uc.List(ctx, page.Offset(), page.Limit())
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]announcementView, 0, len(items))
	for _, item := range items {
		views = append(views, toAnnouncementView(item, false))
	}
	return success(ctx, pagination.NewPage(views, total, page))
}

func (s *AnnouncementService) AdminList(ctx transporthttp.Context) error {
	q := ctx.Query()
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 10))
	items, total, err := s.uc.List(ctx, page.Offset(), page.Limit())
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]announcementView, 0, len(items))
	for _, item := range items {
		views = append(views, toAnnouncementView(item, true))
	}
	return success(ctx, pagination.NewPage(views, total, page))
}

func (s *AnnouncementService) Get(ctx transporthttp.Context) error {
	item, err := s.uc.Get(ctx, ctx.Query().Get("slug"))
	if err != nil {
		return fail(ctx, err)
	}
	if item == nil {
		return fail(ctx, apierr.New(apierr.ResourceNotFound, "announcement not found"))
	}
	return success(ctx, toAnnouncementView(item, false))
}
