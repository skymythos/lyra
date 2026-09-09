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
	mw "github.com/apigo-labs/gateway-control-plane/internal/middleware"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type legalCurrentRepo struct {
	snapshot     *biz.LegalDocumentSnapshot
	currentCalls int
	versionCalls int
}

var _ biz.LegalDocumentRepo = (*legalCurrentRepo)(nil)

func (r *legalCurrentRepo) WithinTx(_ context.Context, fn func(biz.LegalDocumentRepo) error) error {
	return fn(r)
}

func (r *legalCurrentRepo) EnsureNotificationIntent(context.Context, *biz.LegalDocumentSnapshot) error {
	return nil
}
func (r *legalCurrentRepo) GetDraft(context.Context) (*biz.LegalDocumentDraft, error) {
	return nil, nil
}
func (r *legalCurrentRepo) SaveDraft(context.Context, []biz.LegalDocument, int64, *int64) (*biz.LegalDocumentDraft, error) {
	return nil, nil
}
func (r *legalCurrentRepo) Current(context.Context) (*biz.LegalDocumentSnapshot, error) {
	r.currentCalls++
	return r.snapshot, nil
}
func (r *legalCurrentRepo) CurrentVersion(context.Context) (*biz.LegalDocumentVersion, error) {
	r.versionCalls++
	if r.snapshot == nil {
		return nil, nil
	}
	return &biz.LegalDocumentVersion{Revision: r.snapshot.Revision, PublishedAt: r.snapshot.PublishedAt}, nil
}
func (r *legalCurrentRepo) GetRevision(context.Context, int64) (*biz.LegalDocumentSnapshot, error) {
	return nil, nil
}
func (r *legalCurrentRepo) ListRevisions(context.Context, int, int) ([]biz.LegalDocumentSnapshot, int64, error) {
	return nil, 0, nil
}
func (r *legalCurrentRepo) InsertRevision(context.Context, *biz.LegalDocumentSnapshot) error {
	return nil
}

func TestLegalDocumentCurrentOverridesNoStoreAndReturnsEmpty304(t *testing.T) {
	publishedAt := time.Date(2026, 7, 20, 10, 30, 0, 0, time.UTC)
	repo := &legalCurrentRepo{snapshot: &biz.LegalDocumentSnapshot{
		SchemaVersion: 2,
		Revision:      7,
		PublishedAt:   publishedAt,
		Documents: []biz.LegalDocument{{
			Type:        biz.LegalDocumentPrivacyPolicy,
			Version:     2,
			ContentHash: "sha256:abc",
			Locales: map[string]biz.LegalLocaleContent{
				"zh": {Title: "title", BodyMarkdown: "body"},
				"en": {Title: "title", BodyMarkdown: "body"},
				"ja": {Title: "legacy", BodyMarkdown: "legacy"},
			},
		}},
	}}
	svc := NewLegalDocumentService(biz.NewLegalDocumentUsecase(repo))
	srv := transporthttp.NewServer(transporthttp.Filter(mw.HTTPSecurityFilter(mw.DefaultMaxRequestBodyBytes)))
	srv.Route("/api/v1").GET("/legal/documents/current", svc.Current)

	firstReq := httptest.NewRequest(http.MethodGet, "/api/v1/legal/documents/current", nil)
	firstRes := httptest.NewRecorder()
	srv.ServeHTTP(firstRes, firstReq)
	if firstRes.Code != http.StatusOK {
		t.Fatalf("first status = %d, body=%s", firstRes.Code, firstRes.Body.String())
	}
	if got := firstRes.Header().Get("Cache-Control"); got != legalDocumentCacheControl {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := firstRes.Header().Get("ETag"); got != `"legal-v2-7"` {
		t.Fatalf("ETag = %q", got)
	}
	if got := firstRes.Header().Get("Last-Modified"); got != publishedAt.Format(http.TimeFormat) {
		t.Fatalf("Last-Modified = %q", got)
	}
	if got := firstRes.Header().Get("Access-Control-Expose-Headers"); got != "ETag" {
		t.Fatalf("Access-Control-Expose-Headers = %q", got)
	}
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			SchemaVersion int                 `json:"schema_version"`
			Revision      int64               `json:"revision"`
			Documents     []biz.LegalDocument `json:"documents"`
		} `json:"data"`
	}
	if err := json.Unmarshal(firstRes.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Code != 0 || envelope.Data.SchemaVersion != 2 || envelope.Data.Revision != 7 || len(envelope.Data.Documents) != 1 {
		t.Fatalf("public envelope = %#v", envelope)
	}
	if strings.Contains(firstRes.Body.String(), "effective_at") || strings.Contains(firstRes.Body.String(), `"ja"`) {
		t.Fatalf("public v2 envelope leaked legacy fields: %s", firstRes.Body.String())
	}

	secondReq := httptest.NewRequest(http.MethodGet, "/api/v1/legal/documents/current", nil)
	secondReq.Header.Set("If-None-Match", firstRes.Header().Get("ETag"))
	secondRes := httptest.NewRecorder()
	srv.ServeHTTP(secondRes, secondReq)
	if secondRes.Code != http.StatusNotModified {
		t.Fatalf("second status = %d, body=%s", secondRes.Code, secondRes.Body.String())
	}
	if secondRes.Body.Len() != 0 {
		t.Fatalf("304 body = %q, want empty", secondRes.Body.String())
	}
	if got := secondRes.Header().Get("Cache-Control"); got != legalDocumentCacheControl {
		t.Fatalf("304 Cache-Control = %q", got)
	}
}

func TestLegalDocumentVersionReturnsOnlyLightweightMetadata(t *testing.T) {
	publishedAt := time.Date(2026, 7, 21, 9, 15, 0, 0, time.UTC)
	repo := &legalCurrentRepo{snapshot: &biz.LegalDocumentSnapshot{
		SchemaVersion: 2,
		Revision:      9,
		PublishedAt:   publishedAt,
		Documents: []biz.LegalDocument{{
			Type:        biz.LegalDocumentPrivacyPolicy,
			Version:     3,
			ContentHash: "sha256:must-not-leak",
			Locales: map[string]biz.LegalLocaleContent{
				"zh": {Title: "隐私政策", BodyMarkdown: "private body"},
			},
		}},
	}}
	svc := NewLegalDocumentService(biz.NewLegalDocumentUsecase(repo))
	srv := transporthttp.NewServer(transporthttp.Filter(mw.HTTPSecurityFilter(mw.DefaultMaxRequestBodyBytes)))
	srv.Route("/api/v1").GET("/legal/documents/version", svc.Version)

	res := httptest.NewRecorder()
	srv.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/legal/documents/version", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", res.Code, res.Body.String())
	}
	if got := res.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if strings.Contains(res.Body.String(), "documents") || strings.Contains(res.Body.String(), "private body") {
		t.Fatalf("version response leaked document content: %s", res.Body.String())
	}
	var exactEnvelope struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &exactEnvelope); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"schema_version", "revision", "published_at", "etag"} {
		if _, ok := exactEnvelope.Data[field]; !ok {
			t.Fatalf("version data is missing %q: %s", field, res.Body.String())
		}
	}
	if len(exactEnvelope.Data) != 4 {
		t.Fatalf("version data must contain exactly four fields, got %v", exactEnvelope.Data)
	}
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			SchemaVersion int    `json:"schema_version"`
			Revision      int64  `json:"revision"`
			PublishedAt   string `json:"published_at"`
			ETag          string `json:"etag"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Code != 0 || envelope.Data.SchemaVersion != 2 || envelope.Data.Revision != 9 ||
		envelope.Data.PublishedAt != publishedAt.Format(time.RFC3339) || envelope.Data.ETag != `"legal-v2-9"` {
		t.Fatalf("version envelope = %#v", envelope)
	}
	if repo.versionCalls != 1 || repo.currentCalls != 0 {
		t.Fatalf("version endpoint used full snapshot path: version calls=%d current calls=%d", repo.versionCalls, repo.currentCalls)
	}
}

func TestLegalDocumentVersionBeforeFirstPublishMatchesCurrentError(t *testing.T) {
	svc := NewLegalDocumentService(biz.NewLegalDocumentUsecase(&legalCurrentRepo{}))
	srv := transporthttp.NewServer()
	route := srv.Route("/api/v1")
	route.GET("/legal/documents/current", svc.Current)
	route.GET("/legal/documents/version", svc.Version)

	request := func(path string) map[string]any {
		t.Helper()
		res := httptest.NewRecorder()
		srv.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		if res.Code != http.StatusOK {
			t.Fatalf("%s status = %d, body=%s", path, res.Code, res.Body.String())
		}
		var envelope map[string]any
		if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope
	}

	current := request("/api/v1/legal/documents/current")
	version := request("/api/v1/legal/documents/version")
	if current["code"] != version["code"] || current["message"] != version["message"] || current["data"] != version["data"] {
		t.Fatalf("error envelopes differ: current=%#v version=%#v", current, version)
	}
}

func TestLegalDocumentGetReturnsEditableTemplateBeforeFirstDraft(t *testing.T) {
	svc := NewLegalDocumentService(biz.NewLegalDocumentUsecase(&legalCurrentRepo{}))
	srv := transporthttp.NewServer()
	srv.Route("/inner/api/v1/admin").POST("/legal/get", svc.Get)
	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/admin/legal/get", strings.NewReader(`{"type":"privacy_policy"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", res.Code, res.Body.String())
	}
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			Type         string                            `json:"type"`
			DraftVersion int64                             `json:"draft_version"`
			Locales      map[string]biz.LegalLocaleContent `json:"locales"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Code != 0 || envelope.Data.Type != biz.LegalDocumentPrivacyPolicy || envelope.Data.DraftVersion != 0 || len(envelope.Data.Locales) != 2 {
		t.Fatalf("empty get envelope = %#v", envelope)
	}
	if strings.Contains(res.Body.String(), "effective_at") {
		t.Fatalf("empty get envelope contains removed field: %s", res.Body.String())
	}
}
