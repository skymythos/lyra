//go:build integration

package data

import (
	"context"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestNewsRepoPersistsModelSnapshotsAndFiltersPublishedPosts(t *testing.T) {
	db := newLegalBroadcastIntegrationDB(t)
	mustExecLegalBroadcast(t, db, `
CREATE TABLE news_posts (
  id bigint PRIMARY KEY,
  slug varchar(128) NOT NULL UNIQUE,
  title varchar(500) NOT NULL,
  summary text NOT NULL,
  content_origin varchar(16) NOT NULL,
  content_format varchar(16) NOT NULL,
  body_markdown text NOT NULL DEFAULT '',
  source_name varchar(200) NOT NULL,
  source_author varchar(200) NOT NULL DEFAULT '',
  source_url varchar(2048) NOT NULL,
  source_kind varchar(16) NOT NULL,
  youtube_video_id varchar(11) NOT NULL DEFAULT '',
  source_published_at timestamptz NOT NULL DEFAULT now(),
  status varchar(16) NOT NULL,
  published_at timestamptz,
  created_at timestamptz NOT NULL,
  updated_at timestamptz NOT NULL
);
CREATE TABLE news_post_models (
  post_id bigint NOT NULL,
  model_slug varchar(128) NOT NULL,
  model_name varchar(256) NOT NULL,
  family varchar(128) NOT NULL,
  position smallint NOT NULL,
  PRIMARY KEY (post_id, model_slug)
);`)

	repo := &newsRepo{data: &Data{primary: db}}
	now := time.Now().UTC().Truncate(time.Microsecond)
	created, err := repo.Create(context.Background(), &biz.News{
		ID: 1, Slug: "kimi-k3-review", Title: "Kimi K3 review", Summary: "Summary",
		ContentOrigin: biz.NewsContentOriginExternal, ContentFormat: biz.NewsContentFormatVideo, SourceName: "YouTube",
		SourceURL: "https://youtu.be/dQw4w9WgXcQ", SourceKind: biz.NewsSourceKindYouTube,
		YouTubeVideoID: "dQw4w9WgXcQ", Status: biz.NewsStatusPublished,
		PublishedAt: now, SourcePublishedAt: now.Add(-time.Hour), CreatedAt: now, UpdatedAt: now,
		Models: []biz.NewsModel{{Slug: "kimi-k3", Name: "Kimi K3", Family: "Moonshot", Position: 1}},
	})
	if err != nil || len(created.Models) != 1 || created.Models[0].Name != "Kimi K3" {
		t.Fatalf("Create() = %#v, %v", created, err)
	}
	if _, err := repo.Create(context.Background(), &biz.News{
		ID: 3, Slug: "newer-source", Title: "Newer source", Summary: "Summary",
		ContentOrigin: biz.NewsContentOriginExternal, ContentFormat: biz.NewsContentFormatVideo, SourceName: "YouTube",
		SourceURL: "https://youtu.be/dQw4w9WgXcQ", SourceKind: biz.NewsSourceKindYouTube,
		YouTubeVideoID: "dQw4w9WgXcQ", Status: biz.NewsStatusPublished,
		PublishedAt: now.Add(-24 * time.Hour), SourcePublishedAt: now, CreatedAt: now, UpdatedAt: now,
		Models: []biz.NewsModel{{Slug: "kimi-k3", Name: "Kimi K3", Family: "Moonshot", Position: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Create(context.Background(), &biz.News{
		ID: 2, Slug: "draft", Title: "Draft", Summary: "Summary", SourceURL: "https://example.com/draft",
		ContentOrigin: biz.NewsContentOriginExternal, ContentFormat: biz.NewsContentFormatArticle, SourceName: "Example",
		SourceKind: biz.NewsSourceKindOther, Status: biz.NewsStatusDraft, SourcePublishedAt: now,
		CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}

	items, total, err := repo.List(context.Background(), biz.NewsListFilter{
		Status: biz.NewsStatusPublished, ContentOrigin: biz.NewsContentOriginExternal,
		ContentFormat: biz.NewsContentFormatVideo, ModelSlug: "kimi-k3", Limit: 20,
	})
	if err != nil || total != 2 || len(items) != 2 || items[0].Slug != "newer-source" || items[1].Slug != "kimi-k3-review" {
		t.Fatalf("List() = %#v, total=%d, err=%v", items, total, err)
	}
}
