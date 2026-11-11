package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/middleware"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type batchGatewayRepo struct {
	reports     []*biz.GatewayReportInput
	err         error
	itemErrs    []error
	singleCalls int
	batchCalls  int
}

func (r *batchGatewayRepo) ReportUsage(_ context.Context, report *biz.GatewayReportInput) error {
	r.singleCalls++
	if r.err != nil {
		return r.err
	}
	r.reports = append(r.reports, report)
	return nil
}

func (r *batchGatewayRepo) RecordUnpriceableSupplyUsage(_ context.Context, _ *biz.GatewayUnpriceableSupplyUsage) error {
	return r.err
}

func (r *batchGatewayRepo) ReportUsageBatch(_ context.Context, reports []*biz.GatewayReportInput) []error {
	r.batchCalls++
	if r.err != nil {
		errs := make([]error, len(reports))
		for i := range errs {
			errs[i] = r.err
		}
		return errs
	}
	r.reports = append(r.reports, reports...)
	if r.itemErrs != nil {
		return append([]error(nil), r.itemErrs...)
	}
	return make([]error, len(reports))
}

type batchGatewayKeyLookup struct{}

func (batchGatewayKeyLookup) LookupByID(context.Context, int64) (*biz.APIKey, error) {
	return &biz.APIKey{ID: 7}, nil
}

func TestBatchReportUsageKeepsPerItemResults(t *testing.T) {
	repo := &batchGatewayRepo{}
	srv := newBatchReportServer(repo)
	body := `{"reports":[
		{"apikey_id":7,"request_id":"11111111-1111-1111-1111-111111111111","status":"http_400","token_detail":{"family":"openai","usage":{}}},
		{"apikey_id":7,"request_id":"","status":"http_400","token_detail":{"family":"openai","usage":{}}}
	]}`
	res := serveBatchReport(t, srv, body)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
	var response struct {
		Results []struct {
			Index     int    `json:"index"`
			RequestID string `json:"request_id"`
			Recorded  bool   `json:"recorded"`
			Retryable bool   `json:"retryable"`
			Code      string `json:"code"`
		} `json:"results"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Results) != 2 {
		t.Fatalf("results = %#v", response.Results)
	}
	if first := response.Results[0]; first.Index != 0 || first.RequestID == "" || !first.Recorded || first.Retryable || first.Code != "" {
		t.Fatalf("first result = %#v", first)
	}
	if second := response.Results[1]; second.Index != 1 || second.Recorded || second.Retryable || second.Code != "invalid_request" {
		t.Fatalf("second result = %#v", second)
	}
	if len(repo.reports) != 1 || repo.reports[0].RequestID != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("events = %#v", repo.reports)
	}
	if repo.batchCalls != 1 || repo.singleCalls != 0 {
		t.Fatalf("repo calls = batch %d single %d; want batch 1 single 0", repo.batchCalls, repo.singleCalls)
	}
}

func TestBatchReportUsageAcceptsSchemaV3(t *testing.T) {
	repo := &batchGatewayRepo{}
	srv := newBatchReportServer(repo)
	body := `{"reports":[{"schema_version":3,"apikey_id":7,"request_id":"99999999-9999-4999-8999-999999999999","model":"deepseek-v4-flash","is_stream":true,"request_path":"/v1/chat/completions","status":"http_400","delivery_status":"interrupted","token_detail":{"family":"openai","usage":{}}}]}`
	res := serveBatchReport(t, srv, body)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), `"request_id":"99999999-9999-4999-8999-999999999999","recorded":true`) {
		t.Fatalf("schema v3 report was not recorded: %s", res.Body.String())
	}
	if len(repo.reports) != 1 {
		t.Fatalf("events = %d, want 1", len(repo.reports))
	}
	payload := *repo.reports[0]
	if payload.ReportSchemaVersion != 3 || payload.DeliveryStatus != "interrupted" {
		t.Fatalf("schema v3 payload changed: %+v", payload)
	}
}

func TestBatchReportUsageRejectsInvalidTimestampPerItem(t *testing.T) {
	repo := &batchGatewayRepo{}
	srv := newBatchReportServer(repo)
	res := serveBatchReport(t, srv, `{"reports":[
		{"apikey_id":7,"request_id":"55555555-5555-5555-5555-555555555555","status":"http_400","ts":"invalid","token_detail":{"usage":{}}},
		{"apikey_id":7,"request_id":"66666666-6666-6666-6666-666666666666","status":"http_400","token_detail":{"usage":{}}}
	]}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), `"request_id":"55555555-5555-5555-5555-555555555555","recorded":false,"retryable":false,"code":"invalid_usage_timestamp"`) ||
		!strings.Contains(res.Body.String(), `"request_id":"66666666-6666-6666-6666-666666666666","recorded":true`) {
		t.Fatalf("body = %s", res.Body.String())
	}
	if len(repo.reports) != 1 || repo.reports[0].RequestID != "66666666-6666-6666-6666-666666666666" {
		t.Fatalf("events = %#v", repo.reports)
	}
}

func TestBatchReportUsageMarksInfrastructureFailureRetryable(t *testing.T) {
	repo := &batchGatewayRepo{err: errors.New("postgres unavailable")}
	srv := newBatchReportServer(repo)
	res := serveBatchReport(t, srv, `{"reports":[{"apikey_id":7,"request_id":"22222222-2222-2222-2222-222222222222","status":"http_400","token_detail":{"usage":{}}}]}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), `"retryable":true`) || !strings.Contains(res.Body.String(), `"code":"INTERNAL_ERROR"`) {
		t.Fatalf("body = %s", res.Body.String())
	}
}

func TestBatchReportUsageKeepsRepositoryItemErrorsIndependent(t *testing.T) {
	repo := &batchGatewayRepo{itemErrs: []error{biz.ErrUsageReportTooOld, nil}}
	srv := newBatchReportServer(repo)
	res := serveBatchReport(t, srv, `{"reports":[
		{"apikey_id":7,"request_id":"33333333-3333-3333-3333-333333333333","status":"http_400","token_detail":{"usage":{}}},
		{"apikey_id":7,"request_id":"44444444-4444-4444-4444-444444444444","status":"http_400","token_detail":{"usage":{}}}
	]}`)
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), `"code":"usage_report_too_old"`) ||
		!strings.Contains(res.Body.String(), `"request_id":"44444444-4444-4444-4444-444444444444","recorded":true`) {
		t.Fatalf("body = %s", res.Body.String())
	}
	if repo.batchCalls != 1 || repo.singleCalls != 0 {
		t.Fatalf("repo calls = batch %d single %d", repo.batchCalls, repo.singleCalls)
	}
}

func TestBatchReportUsageRejectsEmptyAndOversizedEnvelope(t *testing.T) {
	srv := newBatchReportServer(&batchGatewayRepo{})
	for name, body := range map[string]string{
		"empty":     `{"reports":[]}`,
		"oversized": `{"reports":[` + strings.Repeat(`{"apikey_id":7},`, 64) + `{"apikey_id":7}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			res := serveBatchReport(t, srv, body)
			if res.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
			}
		})
	}
}

func TestBatchReportUsageRequiresGatewayToken(t *testing.T) {
	srv := newBatchReportServer(&batchGatewayRepo{})
	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/gateway/usage/batchreport", strings.NewReader(`{"reports":[{"apikey_id":7}]}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
}

func TestBatchReportUsageProbeIsAuthenticatedAndHasNoSideEffects(t *testing.T) {
	repo := &batchGatewayRepo{}
	srv := newBatchReportServer(repo)
	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/gateway/usage/batchreport", strings.NewReader(`{"reports":[]}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer gateway-token")
	req.Header.Set("X-Usage-Batch-Probe", "1")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
	}
	if repo.batchCalls != 0 || repo.singleCalls != 0 || len(repo.reports) != 0 {
		t.Fatalf("probe caused side effects: %+v", repo)
	}
}

func newBatchReportServer(repo biz.GatewayRepo) *transporthttp.Server {
	uc := biz.NewGatewayUsecase(repo, batchGatewayKeyLookup{}, nil, log.NewStdLogger(io.Discard))
	svc := NewGatewayService(uc)
	srv := transporthttp.NewServer()
	route := srv.Route("/inner/api/v1/gateway", middleware.GatewayMeteringTokenFilterFunc(func() string { return "gateway-token" }))
	route.POST("/usage/batchreport", svc.BatchReportUsage)
	return srv
}

func serveBatchReport(t *testing.T, srv *transporthttp.Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/gateway/usage/batchreport", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer gateway-token")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)
	return res
}
