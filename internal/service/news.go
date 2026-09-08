package service

import (
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type NewsService struct{ uc *biz.NewsUsecase }

func NewNewsService(uc *biz.NewsUsecase) *NewsService { return &NewsService{uc: uc} }

type newsModelView struct {
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	Family   string `json:"family"`
	Position int    `json:"position"`
}

type newsPostView struct {
	ID                string          `json:"id"`
	Slug              string          `json:"slug"`
	Title             string          `json:"title"`
	Summary           string          `json:"summary"`
	ContentOrigin     string          `json:"content_origin"`
	ContentFormat     string          `json:"content_format"`
	BodyMarkdown      string          `json:"body_markdown"`
	SourceName        string          `json:"source_name"`
	SourceAuthor      string          `json:"source_author,omitempty"`
	SourceURL         string          `json:"source_url"`
	SourceKind        string          `json:"source_kind"`
	YouTubeVideoID    string          `json:"youtube_video_id,omitempty"`
	Models            []newsModelView `json:"models"`
	PublishedAt       string          `json:"published_at"`
	SourcePublishedAt string          `json:"source_published_at"`
}

type newsPostAdminView struct {
	ID                string          `json:"id"`
	Slug              string          `json:"slug"`
	Title             string          `json:"title"`
	Summary           string          `json:"summary"`
	ContentOrigin     string          `json:"content_origin"`
	ContentFormat     string          `json:"content_format"`
	BodyMarkdown      string          `json:"body_markdown"`
	SourceName        string          `json:"source_name"`
	SourceAuthor      string          `json:"source_author,omitempty"`
	SourceURL         string          `json:"source_url"`
	SourceKind        string          `json:"source_kind"`
	YouTubeVideoID    string          `json:"youtube_video_id,omitempty"`
	Models            []newsModelView `json:"models"`
	Status            string          `json:"status"`
	PublishedAt       *string         `json:"published_at,omitempty"`
	SourcePublishedAt string          `json:"source_published_at"`
	CreatedAt         string          `json:"created_at"`
	UpdatedAt         string          `json:"updated_at"`
}

func toNewsPostView(item *biz.News) newsPostView {
	models := make([]newsModelView, 0, len(item.Models))
	for _, model := range item.Models {
		models = append(models, newsModelView{Slug: model.Slug, Name: model.Name, Family: model.Family, Position: model.Position})
	}
	view := newsPostView{
		ID: idcodec.Encode(idcodec.PrefixNews, item.ID), Slug: item.Slug, Title: item.Title, Summary: item.Summary,
		ContentOrigin: item.ContentOrigin, ContentFormat: item.ContentFormat, BodyMarkdown: item.BodyMarkdown,
		SourceName: item.SourceName, SourceAuthor: item.SourceAuthor, SourceURL: item.SourceURL,
		SourceKind: item.SourceKind, YouTubeVideoID: item.YouTubeVideoID, Models: models,
		PublishedAt:       item.PublishedAt.UTC().Format(time.RFC3339),
		SourcePublishedAt: item.SourcePublishedAt.UTC().Format(time.RFC3339),
	}
	return view
}

func toNewsPostAdminView(item *biz.News) newsPostAdminView {
	view := newsPostAdminView{
		ID: idcodec.Encode(idcodec.PrefixNews, item.ID), Slug: item.Slug, Title: item.Title, Summary: item.Summary,
		ContentOrigin: item.ContentOrigin, ContentFormat: item.ContentFormat, BodyMarkdown: item.BodyMarkdown,
		SourceName: item.SourceName, SourceAuthor: item.SourceAuthor, SourceURL: item.SourceURL,
		SourceKind: item.SourceKind, YouTubeVideoID: item.YouTubeVideoID,
		Models: toNewsModels(item.Models), Status: item.Status,
		SourcePublishedAt: item.SourcePublishedAt.UTC().Format(time.RFC3339),
		CreatedAt:         item.CreatedAt.UTC().Format(time.RFC3339), UpdatedAt: item.UpdatedAt.UTC().Format(time.RFC3339),
	}
	if !item.PublishedAt.IsZero() {
		publishedAt := item.PublishedAt.UTC().Format(time.RFC3339)
		view.PublishedAt = &publishedAt
	}
	return view
}

func toNewsModels(models []biz.NewsModel) []newsModelView {
	views := make([]newsModelView, 0, len(models))
	for _, model := range models {
		views = append(views, newsModelView{Slug: model.Slug, Name: model.Name, Family: model.Family, Position: model.Position})
	}
	return views
}

func (s *NewsService) List(ctx transporthttp.Context) error {
	q := ctx.Query()
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 20))
	items, total, err := s.uc.List(ctx, biz.NewsListFilter{Status: biz.NewsStatusPublished, ModelSlug: q.Get("model_slug"), Offset: page.Offset(), Limit: page.Limit()})
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]newsPostView, 0, len(items))
	for _, item := range items {
		views = append(views, toNewsPostView(item))
	}
	return success(ctx, pagination.NewPage(views, total, page))
}

func (s *NewsService) Get(ctx transporthttp.Context) error {
	item, err := s.uc.GetPublished(ctx, ctx.Query().Get("slug"))
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toNewsPostView(item))
}

type newsPostInput struct {
	Title             string   `json:"title"`
	Summary           string   `json:"summary"`
	ContentOrigin     string   `json:"content_origin"`
	ContentFormat     string   `json:"content_format"`
	BodyMarkdown      string   `json:"body_markdown"`
	SourceName        string   `json:"source_name"`
	SourceAuthor      string   `json:"source_author"`
	SourceURL         string   `json:"source_url"`
	SourcePublishedAt *string  `json:"source_published_at"`
	ModelSlugs        []string `json:"model_slugs"`
}

func (in newsPostInput) toBiz() (*biz.News, error) {
	models := make([]biz.NewsModel, 0, len(in.ModelSlugs))
	for _, slug := range in.ModelSlugs {
		models = append(models, biz.NewsModel{Slug: strings.TrimSpace(slug)})
	}
	item := &biz.News{Title: in.Title, Summary: in.Summary, ContentOrigin: in.ContentOrigin,
		ContentFormat: in.ContentFormat, BodyMarkdown: in.BodyMarkdown, SourceName: in.SourceName,
		SourceAuthor: in.SourceAuthor, SourceURL: in.SourceURL, Models: models}
	if in.SourcePublishedAt != nil && strings.TrimSpace(*in.SourcePublishedAt) != "" {
		parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(*in.SourcePublishedAt))
		if err != nil {
			return nil, apierr.New(apierr.ValidationFailed, "source_published_at must be RFC3339")
		}
		item.SourcePublishedAt = parsed
	}
	return item, nil
}

func (s *NewsService) AdminCreate(ctx transporthttp.Context) error {
	var req newsPostInput
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	item, err := req.toBiz()
	if err != nil {
		return fail(ctx, err)
	}
	created, err := s.uc.Create(ctx, item)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"item": toNewsPostAdminView(created)})
}

func (s *NewsService) AdminUpdate(ctx transporthttp.Context) error {
	var req struct {
		ID string `json:"id"`
		newsPostInput
	}
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	id, err := newsID(req.ID)
	if err != nil {
		return fail(ctx, err)
	}
	item, err := req.newsPostInput.toBiz()
	if err != nil {
		return fail(ctx, err)
	}
	updated, err := s.uc.Update(ctx, id, item)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"item": toNewsPostAdminView(updated)})
}

func (s *NewsService) AdminPublish(ctx transporthttp.Context) error {
	id, err := bindNewsID(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	item, err := s.uc.Publish(ctx, id)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"item": toNewsPostAdminView(item)})
}

func (s *NewsService) AdminArchive(ctx transporthttp.Context) error {
	id, err := bindNewsID(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	item, err := s.uc.Archive(ctx, id)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"item": toNewsPostAdminView(item)})
}

func (s *NewsService) AdminGet(ctx transporthttp.Context) error {
	id, err := bindNewsID(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	item, err := s.uc.Get(ctx, id)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"item": toNewsPostAdminView(item)})
}

func (s *NewsService) AdminList(ctx transporthttp.Context) error {
	var req struct {
		Q             string `json:"q"`
		Status        string `json:"status"`
		ContentOrigin string `json:"content_origin"`
		ContentFormat string `json:"content_format"`
		Page          int    `json:"page"`
		PageSize      int    `json:"page_size"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	page := pagination.Normalize(req.Page, req.PageSize)
	items, total, err := s.uc.List(ctx, biz.NewsListFilter{Query: req.Q, Status: req.Status,
		ContentOrigin: req.ContentOrigin, ContentFormat: req.ContentFormat, Offset: page.Offset(), Limit: page.Limit()})
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]newsPostAdminView, 0, len(items))
	for _, item := range items {
		views = append(views, toNewsPostAdminView(item))
	}
	return success(ctx, pagination.NewPage(views, total, page))
}

func bindNewsID(ctx transporthttp.Context) (int64, error) {
	var req struct {
		ID string `json:"id"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return 0, err
	}
	return newsID(req.ID)
}

func newsID(encoded string) (int64, error) {
	id, err := idcodec.Decode(idcodec.PrefixNews, encoded)
	if err != nil || id <= 0 {
		return 0, apierr.New(apierr.ValidationFailed, "invalid news id")
	}
	return id, nil
}
