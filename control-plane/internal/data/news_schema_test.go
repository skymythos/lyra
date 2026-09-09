package data

import (
	"os"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm/schema"
)

func TestNewsPostRowUsesCanonicalYouTubeVideoIDColumn(t *testing.T) {
	parsed, err := schema.Parse(&newsPostRow{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatal(err)
	}
	field := parsed.LookUpField("YouTubeVideoID")
	if field == nil {
		t.Fatal("YouTubeVideoID field is missing from GORM schema")
	}
	if got, want := field.DBName, "youtube_video_id"; got != want {
		t.Fatalf("YouTubeVideoID DBName = %q, want %q", got, want)
	}
	for fieldName, columnName := range map[string]string{
		"ContentOrigin": "content_origin", "ContentFormat": "content_format", "BodyMarkdown": "body_markdown",
		"SourceName": "source_name", "SourceAuthor": "source_author", "SourcePublishedAt": "source_published_at",
	} {
		field := parsed.LookUpField(fieldName)
		if field == nil || field.DBName != columnName {
			t.Fatalf("%s DBName = %#v, want %q", fieldName, field, columnName)
		}
	}
}

func TestNewsCanonicalSchemaUsesGuardedCreateStatements(t *testing.T) {
	raw, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	for _, fragment := range []string{
		"CREATE TABLE IF NOT EXISTS news_posts",
		"CREATE TABLE IF NOT EXISTS news_post_models",
		"youtube_video_id",
		"status IN ('draft','published','archived')",
		"idx_news_posts_published",
		"idx_news_post_models_slug",
	} {
		if !strings.Contains(sql, fragment) {
			t.Fatalf("canonical schema missing %q", fragment)
		}
	}
	marker := strings.Index(sql, "-- Public AI-news aggregation.")
	if marker < 0 {
		t.Fatal("canonical schema missing News DDL marker")
	}
	for _, line := range strings.Split(sql[marker:], "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "CREATE TABLE ") && !strings.HasPrefix(line, "CREATE TABLE IF NOT EXISTS "):
			t.Fatalf("canonical schema has unguarded News table DDL: %s", line)
		case strings.HasPrefix(line, "CREATE INDEX ") && !strings.HasPrefix(line, "CREATE INDEX IF NOT EXISTS "):
			t.Fatalf("canonical schema has unguarded News index DDL: %s", line)
		case strings.HasPrefix(line, "CREATE UNIQUE INDEX ") && !strings.HasPrefix(line, "CREATE UNIQUE INDEX IF NOT EXISTS "):
			t.Fatalf("canonical schema has unguarded News unique-index DDL: %s", line)
		}
	}
}
