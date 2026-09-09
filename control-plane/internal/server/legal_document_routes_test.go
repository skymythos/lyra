package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	mw "github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type legalDocumentRouteRepo struct {
	snapshot *biz.LegalDocumentSnapshot
}

func (r *legalDocumentRouteRepo) WithinTx(_ context.Context, fn func(biz.LegalDocumentRepo) error) error {
	return fn(r)
}
func (r *legalDocumentRouteRepo) GetDraft(context.Context) (*biz.LegalDocumentDraft, error) {
	return nil, nil
}
func (r *legalDocumentRouteRepo) SaveDraft(context.Context, []biz.LegalDocument, int64, *int64) (*biz.LegalDocumentDraft, error) {
	return nil, nil
}
func (r *legalDocumentRouteRepo) Current(context.Context) (*biz.LegalDocumentSnapshot, error) {
	return r.snapshot, nil
}
func (r *legalDocumentRouteRepo) CurrentVersion(context.Context) (*biz.LegalDocumentVersion, error) {
	if r.snapshot == nil {
		return nil, nil
	}
	return &biz.LegalDocumentVersion{Revision: r.snapshot.Revision, PublishedAt: r.snapshot.PublishedAt}, nil
}
func (r *legalDocumentRouteRepo) GetRevision(context.Context, int64) (*biz.LegalDocumentSnapshot, error) {
	return nil, nil
}
func (r *legalDocumentRouteRepo) ListRevisions(context.Context, int, int) ([]biz.LegalDocumentSnapshot, int64, error) {
	return nil, 0, nil
}
func (r *legalDocumentRouteRepo) InsertRevision(context.Context, *biz.LegalDocumentSnapshot) error {
	return nil
}
func (r *legalDocumentRouteRepo) EnsureNotificationIntent(context.Context, *biz.LegalDocumentSnapshot) error {
	return nil
}

func TestRegisterPublicLegalDocumentRoutesExposesVersion(t *testing.T) {
	repo := &legalDocumentRouteRepo{snapshot: &biz.LegalDocumentSnapshot{
		SchemaVersion: 1,
		Revision:      12,
		PublishedAt:   time.Date(2026, 7, 21, 12, 0, 0, 0, time.UTC),
	}}
	svc := service.NewLegalDocumentService(biz.NewLegalDocumentUsecase(repo))
	srv := transporthttp.NewServer(transporthttp.Filter(mw.CORSFilter("https://www.apigo.dev")))
	registerPublicLegalDocumentRoutes(srv.Route("/api/v1"), svc)

	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/legal/documents/version", nil)
	req.Header.Set("Origin", "https://www.apigo.dev")
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", res.Code, res.Body.String())
	}
	var envelope struct {
		Code int `json:"code"`
		Data struct {
			Revision int64 `json:"revision"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Code != 0 || envelope.Data.Revision != 12 {
		t.Fatalf("envelope = %#v", envelope)
	}
	if got := res.Header().Get("Access-Control-Allow-Origin"); got != "https://www.apigo.dev" {
		t.Fatalf("Access-Control-Allow-Origin = %q", got)
	}
}
