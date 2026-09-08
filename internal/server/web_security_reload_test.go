package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/service"
)

type webSecurityConfigRepo struct {
	row *biz.SystemConfig
}

func (r *webSecurityConfigRepo) Get(_ context.Context, key string) (*biz.SystemConfig, error) {
	if r.row == nil || r.row.Key != key {
		return nil, nil
	}
	return r.row, nil
}

func (r *webSecurityConfigRepo) List(context.Context) ([]biz.SystemConfig, error) {
	if r.row == nil {
		return nil, nil
	}
	return []biz.SystemConfig{*r.row}, nil
}

func (r *webSecurityConfigRepo) Upsert(_ context.Context, key string, value json.RawMessage, _ *int64) error {
	r.row = &biz.SystemConfig{Key: key, Value: append(json.RawMessage(nil), value...), Version: 1}
	return nil
}

func TestPublicServerUsesReloadedWebSecurityForSendCodePreflight(t *testing.T) {
	bootstrap := &conf.Bootstrap{Server: &conf.Server{PublicHTTP: &conf.HTTP{
		CORSAllowedOrigins: "https://old.example",
	}}}
	runtime := live.New(live.SnapshotFromBootstrap(bootstrap))
	idem := service.NewIdempotencyGate(nil)
	srv := NewPublicHTTPServer(
		bootstrap.Server,
		runtime,
		&conf.Auth{},
		nil, // authSvc
		nil, // enterpriseSvc
		nil, // workspaceSvc
		nil, // apiKeySvc
		nil, // catalogSvc
		nil, // billingSvc
		nil, // billingExportSvc
		nil, // topupStatementSvc
		nil, // usageSvc
		nil, // llmHealthSvc
		nil, // logsSvc
		nil, // chatSvc
		nil, // privacySvc
		nil, // routingSvc
		nil, // notificationSvc
		nil, // announcementSvc
		nil, // newsSvc
		nil, // auditSvc
		nil, // legalDocumentSvc
		nil, // auditUC
		idem,
		log.DefaultLogger,
	)

	preflight := func(origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/register/send_code", nil)
		req.Header.Set("Origin", origin)
		res := httptest.NewRecorder()
		srv.ServeHTTP(res, req)
		return res
	}
	if got := preflight("https://new.example").Code; got != http.StatusForbidden {
		t.Fatalf("new origin before reload = %d, want %d", got, http.StatusForbidden)
	}

	repo := &webSecurityConfigRepo{}
	uc := biz.NewSystemConfigUsecase(
		repo,
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		runtime, nil, nil, log.DefaultLogger,
	)
	if err := uc.Set(context.Background(), biz.SystemConfigKeyWebSecurity,
		json.RawMessage(`{"allowed_origins":["https://new.example"]}`), nil); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if _, err := uc.Reload(context.Background(), bootstrap); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}

	res := preflight("https://new.example")
	if res.Code != http.StatusNoContent {
		t.Fatalf("new origin after reload = %d, want %d", res.Code, http.StatusNoContent)
	}
	if got := res.Header().Get("Access-Control-Allow-Origin"); got != "https://new.example" {
		t.Fatalf("Access-Control-Allow-Origin = %q", got)
	}
	if got := preflight("https://old.example").Code; got != http.StatusForbidden {
		t.Fatalf("old origin after reload = %d, want %d", got, http.StatusForbidden)
	}
}
