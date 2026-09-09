package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/middleware"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type newsServiceRepo struct {
	items      map[int64]*biz.News
	lastFilter biz.NewsListFilter
}

func (r *newsServiceRepo) Create(_ context.Context, item *biz.News) (*biz.News, error) {
	if r.items == nil {
		r.items = map[int64]*biz.News{}
	}
	r.items[item.ID] = item
	return item, nil
}
func (r *newsServiceRepo) Update(_ context.Context, item *biz.News) (*biz.News, error) {
	r.items[item.ID] = item
	return item, nil
}
func (r *newsServiceRepo) GetByID(_ context.Context, id int64) (*biz.News, error) {
	return r.items[id], nil
}
func (r *newsServiceRepo) GetBySlug(_ context.Context, slug string) (*biz.News, error) {
	for _, item := range r.items {
		if item.Slug == slug {
			return item, nil
		}
	}
	return nil, nil
}
func (r *newsServiceRepo) List(_ context.Context, filter biz.NewsListFilter) ([]*biz.News, int64, error) {
	r.lastFilter = filter
	items := make([]*biz.News, 0, len(r.items))
	for _, item := range r.items {
		if filter.Status == "" || item.Status == filter.Status {
			items = append(items, item)
		}
	}
	return items, int64(len(items)), nil
}

func newNewsServiceForTest() *NewsService {
	now := time.Date(2026, 8, 9, 12, 0, 0, 0, time.UTC)
	repo := &newsServiceRepo{items: map[int64]*biz.News{
		1: {
			ID: 1, Slug: "published-post", Title: "Published post", Summary: "Summary", SourceURL: "https://example.com/news",
			ContentOrigin: biz.NewsContentOriginExternal, ContentFormat: biz.NewsContentFormatArticle, SourceName: "Example",
			SourceKind: biz.NewsSourceKindOther, Status: biz.NewsStatusPublished, PublishedAt: now,
			SourcePublishedAt: now.Add(-24 * time.Hour), CreatedAt: now, UpdatedAt: now,
			Models: []biz.NewsModel{{Slug: "kimi-k3", Name: "Kimi K3", Family: "Moonshot", Position: 1}},
		},
		2: {ID: 2, Slug: "draft-post", Title: "Draft", Summary: "Summary", SourceURL: "https://example.com/draft", ContentOrigin: biz.NewsContentOriginExternal, ContentFormat: biz.NewsContentFormatArticle, SourceName: "Example", SourceKind: biz.NewsSourceKindOther, Status: biz.NewsStatusDraft, CreatedAt: now, UpdatedAt: now},
	}}
	return NewNewsService(biz.NewNewsUsecase(repo, nil))
}

func TestNewsPublicRoutesExposePublishedPostsWithDirectGetShape(t *testing.T) {
	svc := newNewsServiceForTest()
	srv := transporthttp.NewServer()
	route := srv.Route("/api/v1")
	route.GET("/news/list", svc.List)
	route.GET("/news/get", svc.Get)

	list := httptest.NewRecorder()
	srv.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/api/v1/news/list?page=1&page_size=20", nil))
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"published-post"`) || strings.Contains(list.Body.String(), `"draft-post"`) {
		t.Fatalf("public list = %d %s", list.Code, list.Body.String())
	}
	get := httptest.NewRecorder()
	srv.ServeHTTP(get, httptest.NewRequest(http.MethodGet, "/api/v1/news/get?slug=published-post", nil))
	var body struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if get.Code != http.StatusOK || body.Data["slug"] != "published-post" || body.Data["item"] != nil ||
		body.Data["content_origin"] != "external" || body.Data["content_format"] != "article" || body.Data["source_name"] != "Example" ||
		body.Data["source_published_at"] != "2026-08-08T12:00:00Z" {
		t.Fatalf("public get = %d %#v", get.Code, body.Data)
	}
}

func TestNewsAdminRoutesRequireInternalTokenAndUseItemEnvelope(t *testing.T) {
	svc := newNewsServiceForTest()
	srv := transporthttp.NewServer()
	admin := srv.Route("/inner/api/v1/admin", middleware.InternalAPITokenFilter("token"))
	admin.POST("/news/get", svc.AdminGet)

	unauthorized := httptest.NewRecorder()
	srv.ServeHTTP(unauthorized, httptest.NewRequest(http.MethodPost, "/inner/api/v1/admin/news/get", strings.NewReader(`{"id":"news_1"}`)))
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status = %d", unauthorized.Code)
	}

	authorized := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/admin/news/get", strings.NewReader(`{"id":"news_1"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Platform-Authorization", "Bearer token")
	srv.ServeHTTP(authorized, req)
	if authorized.Code != http.StatusOK || !strings.Contains(authorized.Body.String(), `"item"`) || !strings.Contains(authorized.Body.String(), `"status":"published"`) || !strings.Contains(authorized.Body.String(), `"published_at":"2026-08-09T12:00:00Z"`) {
		t.Fatalf("admin get = %d %s", authorized.Code, authorized.Body.String())
	}
}

func TestNewsAdminCreateIgnoresPublishedStatusAndCreatesDraft(t *testing.T) {
	svc := newNewsServiceForTest()
	srv := transporthttp.NewServer()
	admin := srv.Route("/inner/api/v1/admin", middleware.InternalAPITokenFilter("token"))
	admin.POST("/news/create", svc.AdminCreate)

	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/admin/news/create", strings.NewReader(`{
  "title":"New item", "summary":"Summary", "content_origin":"external", "content_format":"article",
  "source_name":"Example", "source_url":"https://example.com/item", "status":"published"
}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Platform-Authorization", "Bearer token")
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"status":"draft"`) ||
		!strings.Contains(res.Body.String(), `"source_published_at":"`) || strings.Contains(res.Body.String(), `"published_at"`) {
		t.Fatalf("admin create = %d %s", res.Code, res.Body.String())
	}
}

func TestNewsAdminListForwardsContentDimensionFilters(t *testing.T) {
	repo := &newsServiceRepo{items: map[int64]*biz.News{}}
	svc := NewNewsService(biz.NewNewsUsecase(repo, nil))
	srv := transporthttp.NewServer()
	srv.Route("/inner/api/v1/admin").POST("/news/list", svc.AdminList)
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/admin/news/list", strings.NewReader(`{
  "content_origin":"external", "content_format":"video", "page":1, "page_size":20
}`))
	req.Header.Set("Content-Type", "application/json")
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("admin list = %d %s", res.Code, res.Body.String())
	}
	if repo.lastFilter.ContentOrigin != biz.NewsContentOriginExternal || repo.lastFilter.ContentFormat != biz.NewsContentFormatVideo {
		t.Fatalf("filter = %#v", repo.lastFilter)
	}
}

var _ biz.NewsRepo = (*newsServiceRepo)(nil)
