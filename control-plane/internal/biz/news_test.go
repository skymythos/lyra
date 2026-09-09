package biz

import (
	"context"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type newsCatalogRepoStub struct{ models map[string]*CatalogModel }

func (r newsCatalogRepoStub) List(context.Context, ModelFilter) ([]*CatalogModel, error) {
	return nil, nil
}
func (r newsCatalogRepoStub) Get(_ context.Context, slug string) (*CatalogModel, error) {
	return r.models[slug], nil
}
func (r newsCatalogRepoStub) Top(context.Context, string, int) ([]*CatalogModel, error) {
	return nil, nil
}

type newsRepoStub struct {
	created *News
	items   map[int64]*News
}

type newsConflictRepoStub struct {
	newsRepoStub
	createCalls int
}

func (r *newsConflictRepoStub) Create(ctx context.Context, item *News) (*News, error) {
	r.createCalls++
	if r.createCalls == 1 {
		return nil, ErrNewsSlugConflict
	}
	return r.newsRepoStub.Create(ctx, item)
}

func (r *newsRepoStub) Create(_ context.Context, item *News) (*News, error) {
	r.created = item
	if r.items == nil {
		r.items = map[int64]*News{}
	}
	r.items[item.ID] = cloneNews(item)
	return item, nil
}
func (r *newsRepoStub) Update(_ context.Context, item *News) (*News, error) {
	r.items[item.ID] = cloneNews(item)
	return item, nil
}
func (r *newsRepoStub) GetByID(_ context.Context, id int64) (*News, error) {
	return cloneNews(r.items[id]), nil
}
func (r *newsRepoStub) GetBySlug(_ context.Context, slug string) (*News, error) {
	for _, item := range r.items {
		if item.Slug == slug {
			return cloneNews(item), nil
		}
	}
	return nil, nil
}
func (*newsRepoStub) List(context.Context, NewsListFilter) ([]*News, int64, error) {
	return nil, 0, nil
}

func externalArticle(title, sourceURL string) *News {
	return &News{
		Title: title, Summary: "Summary", ContentOrigin: NewsContentOriginExternal,
		ContentFormat: NewsContentFormatArticle, SourceName: "Example", SourceURL: sourceURL,
	}
}

func TestNewsCreateAcceptsTheFourContentCombinations(t *testing.T) {
	tests := []struct {
		name string
		item *News
	}{
		{name: "official article", item: &News{
			Title: "ApiGo release", Summary: "Summary", ContentOrigin: NewsContentOriginOfficial,
			ContentFormat: NewsContentFormatArticle, BodyMarkdown: "## What changed\n\nUse `kimi-k3`.",
		}},
		{name: "official video", item: &News{
			Title: "ApiGo video", Summary: "Summary", ContentOrigin: NewsContentOriginOfficial,
			ContentFormat: NewsContentFormatVideo, SourceURL: "https://youtu.be/dQw4w9WgXcQ",
		}},
		{name: "external article", item: externalArticle("External article", "https://example.com/article")},
		{name: "external video", item: &News{
			Title: "External video", Summary: "Summary", ContentOrigin: NewsContentOriginExternal,
			ContentFormat: NewsContentFormatVideo, SourceName: "AI Channel",
			SourceURL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			created, err := NewNewsUsecase(&newsRepoStub{}, nil).Create(context.Background(), test.item)
			if err != nil {
				t.Fatal(err)
			}
			if created.ContentOrigin != test.item.ContentOrigin || created.ContentFormat != test.item.ContentFormat {
				t.Fatalf("created = %#v", created)
			}
			if created.ContentOrigin == NewsContentOriginOfficial && created.SourceName != "ApiGo" {
				t.Fatalf("official source name = %q", created.SourceName)
			}
		})
	}
}

func TestNewsSourcePublishedAtDefaultsToAuthoritativeUsecaseTime(t *testing.T) {
	fixed := time.Date(2026, 8, 10, 3, 4, 5, 0, time.UTC)
	uc := NewNewsUsecase(&newsRepoStub{}, nil)
	uc.now = func() time.Time { return fixed }

	created, err := uc.Create(context.Background(), &News{
		Title: "ApiGo release", Summary: "Summary", ContentOrigin: NewsContentOriginOfficial,
		ContentFormat: NewsContentFormatArticle, BodyMarkdown: "Release notes",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !created.SourcePublishedAt.Equal(fixed) || !created.CreatedAt.Equal(fixed) {
		t.Fatalf("Create() times = source %v, created %v", created.SourcePublishedAt, created.CreatedAt)
	}

	explicit := fixed.Add(-24 * time.Hour)
	created, err = uc.Create(context.Background(), &News{
		Title: "Dated release", Summary: "Summary", ContentOrigin: NewsContentOriginOfficial,
		ContentFormat: NewsContentFormatArticle, BodyMarkdown: "Release notes", SourcePublishedAt: explicit,
	})
	if err != nil || !created.SourcePublishedAt.Equal(explicit) {
		t.Fatalf("Create() source time = %v, %v", created.SourcePublishedAt, err)
	}
}

func TestNewsUpdateDefaultsClearedSourcePublishedAtToUpdateTime(t *testing.T) {
	repo := &newsRepoStub{}
	uc := NewNewsUsecase(repo, nil)
	createdAt := time.Date(2026, 8, 9, 1, 2, 3, 0, time.UTC)
	updatedAt := createdAt.Add(6 * time.Hour)
	uc.now = func() time.Time { return createdAt }
	created, err := uc.Create(context.Background(), externalArticle("External article", "https://example.com/article"))
	if err != nil {
		t.Fatal(err)
	}
	created.SourcePublishedAt = time.Time{}
	uc.now = func() time.Time { return updatedAt }
	updated, err := uc.Update(context.Background(), created.ID, created)
	if err != nil || !updated.SourcePublishedAt.Equal(updatedAt) || !updated.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("Update() = %#v, %v", updated, err)
	}
}

func TestNewsOfficialArticleRejectsImagesAndRawHTML(t *testing.T) {
	for name, body := range map[string]string{
		"markdown image": "![diagram](https://example.com/image.png)",
		"shortcut image": "![diagram]\n\n[diagram]: https://example.com/image.png",
		"raw html":       "<img src=\"https://example.com/image.png\">",
		"closing html":   "</div>",
		"html comment":   "<!-- hidden -->",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewNewsUsecase(&newsRepoStub{}, nil).Create(context.Background(), &News{
				Title: "ApiGo article", Summary: "Summary", ContentOrigin: NewsContentOriginOfficial,
				ContentFormat: NewsContentFormatArticle, BodyMarkdown: body,
			})
			if err == nil {
				t.Fatal("expected body validation error")
			}
		})
	}
	if _, err := NewNewsUsecase(&newsRepoStub{}, nil).Create(context.Background(), &News{
		Title: "Code sample", Summary: "Summary", ContentOrigin: NewsContentOriginOfficial,
		ContentFormat: NewsContentFormatArticle, BodyMarkdown: "```html\n<div>example</div>\n```",
	}); err != nil {
		t.Fatalf("fenced HTML code should remain valid Markdown: %v", err)
	}
}

func TestNewsUpdateLocksContentDimensionsAfterPublish(t *testing.T) {
	repo := &newsRepoStub{}
	catalog := NewCatalogUsecase(newsCatalogRepoStub{models: map[string]*CatalogModel{
		"kimi-k3": {Slug: "kimi-k3", Name: "Kimi K3", Family: "Moonshot", Status: "live"},
	}}, nil, log.NewStdLogger(io.Discard))
	uc := NewNewsUsecase(repo, catalog)
	draft := externalArticle("External article", "https://example.com/article")
	draft.Models = []NewsModel{{Slug: "kimi-k3"}}
	created, err := uc.Create(context.Background(), draft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := uc.Publish(context.Background(), created.ID); err != nil {
		t.Fatal(err)
	}
	created.ContentOrigin = NewsContentOriginOfficial
	created.ContentFormat = NewsContentFormatArticle
	created.SourceURL = ""
	created.SourceName = ""
	created.BodyMarkdown = "Official body"
	if _, err := uc.Update(context.Background(), created.ID, created); err == nil {
		t.Fatal("expected published content dimensions to be immutable")
	}
}

func TestNewsCreateBuildsYouTubeModelSnapshotsThenPublishMakesItPublic(t *testing.T) {
	repo := &newsRepoStub{}
	catalog := NewCatalogUsecase(newsCatalogRepoStub{models: map[string]*CatalogModel{
		"kimi-k3": {Slug: "kimi-k3", Name: "Kimi K3", Family: "Moonshot", Status: "live"},
	}}, nil, log.NewStdLogger(io.Discard))
	uc := NewNewsUsecase(repo, catalog)

	created, err := uc.Create(context.Background(), &News{
		Title: "Kimi K3 agentic coding review", Summary: "A hands-on analysis from an independent developer.",
		ContentOrigin: NewsContentOriginExternal, ContentFormat: NewsContentFormatVideo, SourceName: "AI Channel",
		SourceURL: "https://www.youtube.com/watch?v=dQw4w9WgXcQ", Status: NewsStatusPublished,
		Models: []NewsModel{{Slug: "kimi-k3"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Slug != newsSlug(created.ID) || !regexp.MustCompile(`^n-[0-9a-f]{12}$`).MatchString(created.Slug) {
		t.Fatalf("slug = %q", created.Slug)
	}
	if created.SourceKind != NewsSourceKindYouTube || created.YouTubeVideoID != "dQw4w9WgXcQ" {
		t.Fatalf("source = %#v", created)
	}
	if created.Status != NewsStatusDraft || !created.PublishedAt.IsZero() || len(created.Models) != 1 || created.Models[0].Name != "Kimi K3" || created.Models[0].Position != 1 {
		t.Fatalf("created = %#v", created)
	}
	published, err := uc.Publish(context.Background(), created.ID)
	if err != nil || published.Status != NewsStatusPublished || published.PublishedAt.IsZero() {
		t.Fatalf("Publish() = %#v, %v", published, err)
	}
}

func TestNewsSlugIsShortStableAndLanguageIndependent(t *testing.T) {
	if got, want := newsSlug(12345), "n-18a5925f69d5"; got != want {
		t.Fatalf("newsSlug() = %q, want %q", got, want)
	}
	if got, want := newsSlugFallback(12345), "n-18a5925f69d59c5b6cb52033"; got != want {
		t.Fatalf("newsSlugFallback() = %q, want %q", got, want)
	}
	if newsSlug(12345) == newsSlug(12346) {
		t.Fatal("different news IDs must not produce the same primary slug")
	}
}

func TestNewsCreateExpandsSlugAfterUniqueConflict(t *testing.T) {
	repo := &newsConflictRepoStub{}
	created, err := NewNewsUsecase(repo, nil).Create(context.Background(), externalArticle("中文标题", "https://example.com/news"))
	if err != nil {
		t.Fatal(err)
	}
	if repo.createCalls != 2 || created.Slug != newsSlugFallback(created.ID) {
		t.Fatalf("created = %#v, create calls = %d", created, repo.createCalls)
	}
}

func TestNewsCreateRejectsPublishedPostWithoutLiveModel(t *testing.T) {
	repo := &newsRepoStub{}
	catalog := NewCatalogUsecase(newsCatalogRepoStub{models: map[string]*CatalogModel{
		"retired": {Slug: "retired", Name: "Retired", Family: "Example", Status: "retired"},
	}}, nil, log.NewStdLogger(io.Discard))
	uc := NewNewsUsecase(repo, catalog)

	_, err := uc.Create(context.Background(), &News{
		Title: "External AI news", Summary: "Summary", ContentOrigin: NewsContentOriginExternal,
		ContentFormat: NewsContentFormatArticle, SourceName: "Example", SourceURL: "https://example.com/news",
		Status: NewsStatusPublished, Models: []NewsModel{{Slug: "retired"}},
	})
	if err == nil || repo.created != nil {
		t.Fatalf("err = %v, created = %#v", err, repo.created)
	}
}

func TestNewsDraftCanHaveNoModelThenPublishAndArchiveKeepsItsSlug(t *testing.T) {
	repo := &newsRepoStub{}
	catalog := NewCatalogUsecase(newsCatalogRepoStub{models: map[string]*CatalogModel{
		"kimi-k3": {Slug: "kimi-k3", Name: "Kimi K3", Family: "Moonshot", Status: "live"},
	}}, nil, log.NewStdLogger(io.Discard))
	uc := NewNewsUsecase(repo, catalog)

	draft, err := uc.Create(context.Background(), externalArticle("A model review", "https://example.com/review"))
	if err != nil || draft.Status != NewsStatusDraft || !draft.PublishedAt.IsZero() {
		t.Fatalf("Create() = %#v, %v", draft, err)
	}
	draft.Models = []NewsModel{{Slug: "kimi-k3"}}
	updated, err := uc.Update(context.Background(), draft.ID, draft)
	if err != nil || updated.Slug != draft.Slug {
		t.Fatalf("Update() = %#v, %v", updated, err)
	}
	published, err := uc.Publish(context.Background(), draft.ID)
	if err != nil || published.Status != NewsStatusPublished || published.PublishedAt.IsZero() {
		t.Fatalf("Publish() = %#v, %v", published, err)
	}
	archived, err := uc.Archive(context.Background(), draft.ID)
	if err != nil || archived.Status != NewsStatusArchived || archived.Slug != draft.Slug {
		t.Fatalf("Archive() = %#v, %v", archived, err)
	}
}

func TestNewsCreateRejectsInvalidYouTubeURL(t *testing.T) {
	uc := NewNewsUsecase(&newsRepoStub{}, nil)
	_, err := uc.Create(context.Background(), &News{
		Title: "Video", Summary: "Summary", ContentOrigin: NewsContentOriginExternal,
		ContentFormat: NewsContentFormatVideo, SourceName: "AI Channel",
		SourceURL: "https://youtube.com/watch?v=short", Status: NewsStatusDraft,
	})
	if err == nil {
		t.Fatal("expected invalid YouTube URL error")
	}
}

func TestNewsCreateRecognizesSupportedYouTubeURLForms(t *testing.T) {
	for name, sourceURL := range map[string]string{
		"mobile watch": "https://m.youtube.com/watch?v=dQw4w9WgXcQ",
		"live":         "https://youtube.com/live/dQw4w9WgXcQ",
		"embed":        "https://www.youtube.com/embed/dQw4w9WgXcQ",
	} {
		t.Run(name, func(t *testing.T) {
			uc := NewNewsUsecase(&newsRepoStub{}, nil)
			created, err := uc.Create(context.Background(), &News{
				Title: "Video", Summary: "Summary", ContentOrigin: NewsContentOriginExternal,
				ContentFormat: NewsContentFormatVideo, SourceName: "AI Channel", SourceURL: sourceURL,
			})
			if err != nil || created.SourceKind != NewsSourceKindYouTube || created.YouTubeVideoID != "dQw4w9WgXcQ" {
				t.Fatalf("Create() = %#v, %v", created, err)
			}
		})
	}
}

func TestNewsCreateDoesNotTrustLookalikeYouTubeHost(t *testing.T) {
	uc := NewNewsUsecase(&newsRepoStub{}, nil)
	created, err := uc.Create(context.Background(), externalArticle("Video", "https://youtube.com.example.test/watch?v=dQw4w9WgXcQ"))
	if err != nil || created.SourceKind != NewsSourceKindOther || created.YouTubeVideoID != "" {
		t.Fatalf("Create() = %#v, %v", created, err)
	}
}

func TestNewsCreateRejectsHTMLSummary(t *testing.T) {
	uc := NewNewsUsecase(&newsRepoStub{}, nil)
	_, err := uc.Create(context.Background(), &News{
		Title: "Article", Summary: "<strong>Summary</strong>", ContentOrigin: NewsContentOriginExternal,
		ContentFormat: NewsContentFormatArticle, SourceName: "Example", SourceURL: "https://example.com/article", Status: NewsStatusDraft,
	})
	if err == nil {
		t.Fatal("expected HTML summary validation error")
	}
}

func TestNewsCreateAlwaysCreatesDraftEvenWhenPublishedStatusIsSupplied(t *testing.T) {
	repo := &newsRepoStub{}
	catalog := NewCatalogUsecase(newsCatalogRepoStub{models: map[string]*CatalogModel{
		"kimi-k3": {Slug: "kimi-k3", Name: "Kimi K3", Family: "Moonshot", Status: "live"},
	}}, nil, log.NewStdLogger(io.Discard))
	uc := NewNewsUsecase(repo, catalog)

	created, err := uc.Create(context.Background(), &News{
		Title: "Queued review", Summary: "Summary", ContentOrigin: NewsContentOriginExternal,
		ContentFormat: NewsContentFormatArticle, SourceName: "Example", SourceURL: "https://example.com/review",
		Status: NewsStatusPublished, Models: []NewsModel{{Slug: "kimi-k3"}},
	})
	if err != nil || created.Status != NewsStatusDraft || !created.PublishedAt.IsZero() {
		t.Fatalf("Create() = %#v, %v", created, err)
	}
}

func TestNewsCreateRejectsSummaryLongerThanTwoThousandRunes(t *testing.T) {
	uc := NewNewsUsecase(&newsRepoStub{}, nil)
	_, err := uc.Create(context.Background(), &News{
		Title: "Article", Summary: strings.Repeat("测", 2001), ContentOrigin: NewsContentOriginExternal,
		ContentFormat: NewsContentFormatArticle, SourceName: "Example", SourceURL: "https://example.com/article", Status: NewsStatusDraft,
	})
	if err == nil {
		t.Fatal("expected summary length validation error")
	}
}

func TestNewsCreateAllowsExactlyTwoThousandSummaryRunes(t *testing.T) {
	uc := NewNewsUsecase(&newsRepoStub{}, nil)
	created, err := uc.Create(context.Background(), &News{
		Title: "Article", Summary: strings.Repeat("测", 2000), ContentOrigin: NewsContentOriginExternal,
		ContentFormat: NewsContentFormatArticle, SourceName: "Example", SourceURL: "https://example.com/article", Status: NewsStatusDraft,
	})
	if err != nil || created.Status != NewsStatusDraft {
		t.Fatalf("Create() = %#v, %v", created, err)
	}
}
