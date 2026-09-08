package biz

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

const (
	NewsStatusDraft           = "draft"
	NewsStatusPublished       = "published"
	NewsStatusArchived        = "archived"
	NewsContentOriginOfficial = "official"
	NewsContentOriginExternal = "external"
	NewsContentFormatArticle  = "article"
	NewsContentFormatVideo    = "video"

	NewsSourceKindYouTube  = "youtube"
	NewsSourceKindOther    = "other"
	newsSummaryMaxRunes    = 2000
	newsBodyMaxRunes       = 100000
	newsSlugHashLength     = 12
	newsSlugFallbackLength = 24
)

var (
	newsSlugPattern       = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
	youTubeVideoIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	htmlTagPattern        = regexp.MustCompile(`(?i)<[a-z][^>]*>`)
	ErrNewsSlugConflict   = errors.New("news slug already exists")
)

type NewsModel struct {
	Slug     string
	Name     string
	Family   string
	Position int
}

type News struct {
	ID                int64
	Slug              string
	Title             string
	Summary           string
	ContentOrigin     string
	ContentFormat     string
	BodyMarkdown      string
	SourceName        string
	SourceAuthor      string
	SourceURL         string
	SourceKind        string
	YouTubeVideoID    string
	SourcePublishedAt time.Time
	Status            string
	PublishedAt       time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
	Models            []NewsModel
}

type NewsListFilter struct {
	Query         string
	Status        string
	ModelSlug     string
	ContentOrigin string
	ContentFormat string
	Offset        int
	Limit         int
}

type NewsRepo interface {
	Create(context.Context, *News) (*News, error)
	Update(context.Context, *News) (*News, error)
	GetByID(context.Context, int64) (*News, error)
	GetBySlug(context.Context, string) (*News, error)
	List(context.Context, NewsListFilter) ([]*News, int64, error)
}

type NewsUsecase struct {
	repo    NewsRepo
	catalog *CatalogUsecase
	now     func() time.Time
}

func NewNewsUsecase(repo NewsRepo, catalog *CatalogUsecase) *NewsUsecase {
	return &NewsUsecase{repo: repo, catalog: catalog, now: func() time.Time { return time.Now().UTC() }}
}

func (uc *NewsUsecase) Create(ctx context.Context, item *News) (*News, error) {
	if item == nil {
		return nil, apierr.New(apierr.ValidationFailed, "news item is required")
	}
	item = cloneNews(item)
	item.ID = newID()
	// Creation never publishes. An explicit Publish action is the only state
	// transition that can make a News post visible to anonymous readers.
	item.Status = NewsStatusDraft
	now := uc.now()
	if item.SourcePublishedAt.IsZero() {
		item.SourcePublishedAt = now
	}
	if err := uc.prepare(ctx, item, true); err != nil {
		return nil, err
	}
	item.Slug = newsSlug(item.ID)
	item.CreatedAt, item.UpdatedAt = now, now
	if item.Status == NewsStatusPublished {
		item.PublishedAt = now
	}
	created, err := uc.repo.Create(ctx, item)
	if errors.Is(err, ErrNewsSlugConflict) {
		item.Slug = newsSlugFallback(item.ID)
		created, err = uc.repo.Create(ctx, item)
	}
	return created, err
}

func (uc *NewsUsecase) Update(ctx context.Context, id int64, update *News) (*News, error) {
	if id <= 0 || update == nil {
		return nil, apierr.New(apierr.ValidationFailed, "news id and item are required")
	}
	current, err := uc.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if current == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "news post not found")
	}
	if current.Status != NewsStatusDraft &&
		(strings.TrimSpace(update.ContentOrigin) != current.ContentOrigin ||
			strings.TrimSpace(update.ContentFormat) != current.ContentFormat) {
		return nil, apierr.New(apierr.ValidationFailed, "published news content dimensions are immutable")
	}
	item := cloneNews(update)
	item.ID, item.Slug = current.ID, current.Slug
	item.Status, item.PublishedAt, item.CreatedAt = current.Status, current.PublishedAt, current.CreatedAt
	now := uc.now()
	if item.SourcePublishedAt.IsZero() {
		item.SourcePublishedAt = now
	}
	if err := uc.prepare(ctx, item, true); err != nil {
		return nil, err
	}
	item.UpdatedAt = now
	return uc.repo.Update(ctx, item)
}

func (uc *NewsUsecase) Publish(ctx context.Context, id int64) (*News, error) {
	item, err := uc.mustGet(ctx, id)
	if err != nil {
		return nil, err
	}
	item.Status = NewsStatusPublished
	if err := uc.prepare(ctx, item, true); err != nil {
		return nil, err
	}
	if item.PublishedAt.IsZero() {
		item.PublishedAt = uc.now()
	}
	item.UpdatedAt = uc.now()
	return uc.repo.Update(ctx, item)
}

func (uc *NewsUsecase) Archive(ctx context.Context, id int64) (*News, error) {
	item, err := uc.mustGet(ctx, id)
	if err != nil {
		return nil, err
	}
	item.Status, item.UpdatedAt = NewsStatusArchived, uc.now()
	return uc.repo.Update(ctx, item)
}

func (uc *NewsUsecase) Get(ctx context.Context, id int64) (*News, error) {
	return uc.mustGet(ctx, id)
}

func (uc *NewsUsecase) GetPublished(ctx context.Context, slug string) (*News, error) {
	slug = strings.TrimSpace(strings.ToLower(slug))
	if !newsSlugPattern.MatchString(slug) {
		return nil, apierr.New(apierr.ValidationFailed, "news slug is invalid")
	}
	item, err := uc.repo.GetBySlug(ctx, slug)
	if err != nil {
		return nil, err
	}
	if item == nil || item.Status != NewsStatusPublished {
		return nil, apierr.New(apierr.ResourceNotFound, "news post not found")
	}
	return item, nil
}

func (uc *NewsUsecase) List(ctx context.Context, filter NewsListFilter) ([]*News, int64, error) {
	return uc.repo.List(ctx, normalizeNewsListFilter(filter))
}

func (uc *NewsUsecase) mustGet(ctx context.Context, id int64) (*News, error) {
	if id <= 0 {
		return nil, apierr.New(apierr.ValidationFailed, "news id is required")
	}
	item, err := uc.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "news post not found")
	}
	return item, nil
}

func (uc *NewsUsecase) prepare(ctx context.Context, item *News, validateModels bool) error {
	item.Title = strings.TrimSpace(item.Title)
	item.Summary = strings.TrimSpace(item.Summary)
	item.ContentOrigin = strings.TrimSpace(item.ContentOrigin)
	item.ContentFormat = strings.TrimSpace(item.ContentFormat)
	item.BodyMarkdown = strings.TrimSpace(item.BodyMarkdown)
	item.SourceName = strings.TrimSpace(item.SourceName)
	item.SourceAuthor = strings.TrimSpace(item.SourceAuthor)
	item.SourceURL = strings.TrimSpace(item.SourceURL)
	if item.Title == "" || len([]rune(item.Title)) > 500 {
		return apierr.New(apierr.ValidationFailed, "news title must be 1 to 500 characters")
	}
	if item.Summary == "" || len([]rune(item.Summary)) > newsSummaryMaxRunes ||
		strings.ContainsRune(item.Summary, '\x00') || htmlTagPattern.MatchString(item.Summary) {
		return apierr.New(apierr.ValidationFailed, "news summary must be plain text")
	}
	if err := normalizeNewsContent(item); err != nil {
		return apierr.New(apierr.ValidationFailed, err.Error())
	}
	switch item.Status {
	case NewsStatusDraft, NewsStatusPublished, NewsStatusArchived:
	default:
		return apierr.New(apierr.ValidationFailed, "news status is invalid")
	}
	if item.Status == NewsStatusPublished && len(item.Models) == 0 {
		return apierr.New(apierr.ValidationFailed, "published news requires at least one live model")
	}
	if validateModels && len(item.Models) > 0 {
		if uc.catalog == nil {
			return apierr.New(apierr.InternalError, "model catalog is unavailable")
		}
		models := make([]NewsModel, 0, len(item.Models))
		seen := make(map[string]struct{}, len(item.Models))
		for _, modelRef := range item.Models {
			model, err := uc.catalog.Get(ctx, modelRef.Slug)
			if err != nil {
				return err
			}
			if model.Status != "live" {
				return apierr.New(apierr.ValidationFailed, "news model is not live")
			}
			if _, ok := seen[model.Slug]; ok {
				continue
			}
			seen[model.Slug] = struct{}{}
			models = append(models, NewsModel{Slug: model.Slug, Name: model.Name, Family: model.Family, Position: len(models) + 1})
		}
		item.Models = models
	}
	return nil
}

func normalizeNewsContent(item *News) error {
	switch item.ContentOrigin {
	case NewsContentOriginOfficial:
		item.SourceName = "ApiGo"
		item.SourceAuthor = ""
	case NewsContentOriginExternal:
		if item.SourceName == "" || len([]rune(item.SourceName)) > 200 ||
			strings.ContainsRune(item.SourceName, '\x00') || htmlTagPattern.MatchString(item.SourceName) {
			return errors.New("external news source_name must be plain text")
		}
	default:
		return errors.New("news content_origin is invalid")
	}
	if len([]rune(item.SourceAuthor)) > 200 || strings.ContainsRune(item.SourceAuthor, '\x00') || htmlTagPattern.MatchString(item.SourceAuthor) {
		return errors.New("news source_author must be plain text")
	}

	switch item.ContentFormat {
	case NewsContentFormatArticle:
		item.SourceKind, item.YouTubeVideoID = NewsSourceKindOther, ""
		if item.ContentOrigin == NewsContentOriginOfficial {
			if item.SourceURL != "" {
				return errors.New("official article must not have a source_url")
			}
			if item.BodyMarkdown == "" || len([]rune(item.BodyMarkdown)) > newsBodyMaxRunes ||
				strings.ContainsRune(item.BodyMarkdown, '\x00') || hasUnsafeNewsMarkdown(item.BodyMarkdown) {
				return errors.New("official article body_markdown must be text-only Markdown without images or HTML")
			}
			return nil
		}
		if item.BodyMarkdown != "" {
			return errors.New("external article must not have body_markdown")
		}
		if err := normalizeNewsSource(item); err != nil {
			return err
		}
		if item.SourceKind == NewsSourceKindYouTube {
			return errors.New("article source_url must not be a YouTube video")
		}
		return nil
	case NewsContentFormatVideo:
		if item.BodyMarkdown != "" {
			return errors.New("video news must not have body_markdown")
		}
		if err := normalizeNewsSource(item); err != nil {
			return err
		}
		if item.SourceKind != NewsSourceKindYouTube {
			return errors.New("video news requires a supported YouTube URL")
		}
		return nil
	default:
		return errors.New("news content_format is invalid")
	}
}

func hasUnsafeNewsMarkdown(markdown string) bool {
	document := goldmark.DefaultParser().Parse(text.NewReader([]byte(markdown)))
	unsafe := false
	_ = ast.Walk(document, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering && (node.Kind() == ast.KindImage || node.Kind() == ast.KindRawHTML || node.Kind() == ast.KindHTMLBlock) {
			unsafe = true
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	return unsafe
}

func normalizeNewsSource(item *News) error {
	u, err := url.Parse(item.SourceURL)
	if err != nil || u.Opaque != "" || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return errors.New("news source_url must be a valid https URL")
	}
	if len(item.SourceURL) > 2048 || strings.ContainsRune(item.SourceURL, '\x00') {
		return errors.New("news source_url is too long")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	item.SourceKind, item.YouTubeVideoID = NewsSourceKindOther, ""
	var videoID string
	switch host {
	case "youtube.com", "www.youtube.com", "m.youtube.com":
		switch {
		case u.Path == "/watch":
			videoID = u.Query().Get("v")
		case strings.HasPrefix(u.Path, "/shorts/"):
			videoID = youTubePathVideoID(u.Path, "/shorts/")
		case strings.HasPrefix(u.Path, "/live/"):
			videoID = youTubePathVideoID(u.Path, "/live/")
		case strings.HasPrefix(u.Path, "/embed/"):
			videoID = youTubePathVideoID(u.Path, "/embed/")
		default:
			return errors.New("unsupported YouTube URL")
		}
	case "youtu.be":
		videoID = youTubePathVideoID(u.Path, "/")
	}
	if videoID != "" || host == "youtube.com" || host == "www.youtube.com" || host == "m.youtube.com" || host == "youtu.be" {
		if !youTubeVideoIDPattern.MatchString(videoID) {
			return errors.New("YouTube video ID is invalid")
		}
		item.SourceKind, item.YouTubeVideoID = NewsSourceKindYouTube, videoID
	}
	return nil
}

func youTubePathVideoID(path, prefix string) string {
	videoID := strings.TrimSuffix(strings.TrimPrefix(path, prefix), "/")
	if strings.Contains(videoID, "/") {
		return ""
	}
	return videoID
}

func normalizeNewsListFilter(filter NewsListFilter) NewsListFilter {
	filter.Query = strings.TrimSpace(filter.Query)
	filter.Status = strings.TrimSpace(filter.Status)
	filter.ModelSlug = strings.TrimSpace(filter.ModelSlug)
	filter.ContentOrigin = strings.TrimSpace(filter.ContentOrigin)
	filter.ContentFormat = strings.TrimSpace(filter.ContentFormat)
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	if filter.Limit <= 0 || filter.Limit > 100 {
		filter.Limit = 20
	}
	return filter
}

func newsSlug(id int64) string {
	return hashedNewsSlug(id, newsSlugHashLength)
}

func newsSlugFallback(id int64) string {
	return hashedNewsSlug(id, newsSlugFallbackLength)
}

func hashedNewsSlug(id int64, hashLength int) string {
	sum := sha256.Sum256([]byte("apigo-news:" + strconv.FormatInt(id, 10)))
	digest := hex.EncodeToString(sum[:])
	return "n-" + digest[:hashLength]
}

func cloneNews(item *News) *News {
	if item == nil {
		return nil
	}
	out := *item
	out.Models = append([]NewsModel(nil), item.Models...)
	return &out
}
