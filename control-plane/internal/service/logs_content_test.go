package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type logContentServiceRepo struct {
	detail *biz.LogDetail
	scope  biz.UserScope
	keyID  *int64
}

func (r *logContentServiceRepo) List(context.Context, biz.UserScope, biz.LogFilter, int, int) ([]*biz.LogItem, int64, error) {
	return nil, 0, nil
}

func (r *logContentServiceRepo) Detail(_ context.Context, scope biz.UserScope, _ string, keyID *int64) (*biz.LogDetail, error) {
	r.scope = scope
	r.keyID = keyID
	return r.detail, nil
}

type logContentIdentityRepo struct{}

func (logContentIdentityRepo) ResolveUserIdentity(_ context.Context, userID int64) (*biz.UserIdentity, error) {
	return &biz.UserIdentity{UserID: userID, Role: biz.RoleMember}, nil
}

func TestLogsDetailReturnsContentWithoutEnvelopeAndPreservesNumbers(t *testing.T) {
	original := `{"large":9007199254740999}`
	candidates := []biz.LogLyraContentCandidate{{RequestID: "panel-1", Model: "model-b", Output: "candidate"}}
	repo := &logContentServiceRepo{detail: &biz.LogDetail{
		LogItem: biz.LogItem{RequestID: "request-1", UserID: 7, APIKeyID: 13, Model: "model-a", CostUSD: "0.00012"},
		LyraContent: &biz.LogLyraContent{
			Request: json.RawMessage(`{"large":9007199254740993}`), RequestJSON: `{"large":9007199254740993}`,
			Output: "answer", Redacted: false, ExpiresAt: "2026-12-23T05:00:00Z",
			OriginalRequest: json.RawMessage(original), OriginalRequestJSON: &original, Candidates: &candidates,
		},
	}}
	uc := biz.NewLogsUsecase(repo, biz.NewIdentityUsecase(logContentIdentityRepo{}), log.DefaultLogger)
	svc := NewLogsService(uc)
	server := transporthttp.NewServer()
	server.Route("/api/v1").GET("/logs/detail", svc.Detail)
	query := url.Values{"request_id": {"request-1"}, "key_id": {idcodec.Encode(idcodec.PrefixAPIKey, 13)}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/logs/detail?"+query.Encode(), nil)
	req = req.WithContext(context.WithValue(req.Context(), middleware.CtxUserID, idcodec.Encode(idcodec.PrefixUser, 7)))
	res := httptest.NewRecorder()
	server.ServeHTTP(res, req)
	if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("status=%d cache=%q body=%s", res.Code, res.Header().Get("Cache-Control"), res.Body.String())
	}
	if repo.scope.ActorUserID != 7 || repo.scope.AllUsers || repo.keyID == nil || *repo.keyID != 13 {
		t.Fatalf("wrong repository scope or key: %+v %v", repo.scope, repo.keyID)
	}
	var envelope struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	var content map[string]json.RawMessage
	if err := json.Unmarshal(envelope.Data["lyra_content"], &content); err != nil {
		t.Fatal(err)
	}
	if len(content) != 8 || string(content["request"]) != `{"large":9007199254740993}` ||
		string(content["original_request"]) != `{"large":9007199254740999}` ||
		string(content["output"]) != `"answer"` || string(content["redacted"]) != `false` ||
		string(content["expires_at"]) != `"2026-12-23T05:00:00Z"` {
		t.Fatalf("unexpected lyra_content=%s", envelope.Data["lyra_content"])
	}
	var requestJSON, originalJSON string
	if err := json.Unmarshal(content["request_json"], &requestJSON); err != nil || requestJSON != `{"large":9007199254740993}` {
		t.Fatalf("request_json=%s error=%v", content["request_json"], err)
	}
	if err := json.Unmarshal(content["original_request_json"], &originalJSON); err != nil || originalJSON != original {
		t.Fatalf("original_request_json=%s error=%v", content["original_request_json"], err)
	}
	if strings.Contains(string(envelope.Data["lyra_content"]), `"api_key_id"`) || strings.Contains(string(envelope.Data["lyra_content"]), `"execution_id"`) {
		t.Fatalf("snapshot envelope leaked: %s", envelope.Data["lyra_content"])
	}
	if string(envelope.Data["cost_usd_exact"]) != `"0.00012"` {
		t.Fatalf("billing changed: %s", envelope.Data["cost_usd_exact"])
	}

	repo.detail.LyraContent = nil
	res = httptest.NewRecorder()
	server.ServeHTTP(res, req)
	envelope.Data = nil
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if _, exists := envelope.Data["lyra_content"]; exists {
		t.Fatalf("missing content must be omitted: %s", res.Body.String())
	}
}

func TestLogsDetailErrorsAreNotCacheable(t *testing.T) {
	svc := NewLogsService(nil)
	server := transporthttp.NewServer()
	server.Route("/api/v1").GET("/logs/detail", svc.Detail)
	res := httptest.NewRecorder()
	server.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/v1/logs/detail", nil))
	if res.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("cache=%q", res.Header().Get("Cache-Control"))
	}
}
