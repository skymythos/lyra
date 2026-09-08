package data

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestLogsRepoListReadsUsageRecords(t *testing.T) {
	repo, mock := newMockLogsRepo(t)

	from := time.Date(2026, 7, 11, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 7, 19, 0, 0, 0, 0, time.UTC)
	expectPersonalUsageTable(mock, 7)
	mock.ExpectQuery(`SELECT count\(\*\) FROM personal_usage_records AS ur`).
		WithArgs(int64(7), from, to).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT .* FROM personal_usage_records AS ur`).
		WithArgs(int64(7), from, to, 20).
		WillReturnRows(sqlmock.NewRows([]string{
			"request_id", "ts", "client_ip", "is_stream", "request_path", "route_trace", "member_name", "member_id", "api_key_name", "api_key_id",
			"model", "response_model", "first_token_ms", "duration_ms", "original_cost_usd_cents", "cost_usd_cents",
			"ok", "error_code", "is_fallback", "input_tokens", "output_tokens",
			"cached_tokens", "reasoning_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens",
			"billing_breakdown", "upstream_request_id",
		}).AddRow(
			"0198f74e-1544-7d85-b972-ff90cfc8f941", from.Add(time.Hour), "203.0.113.9", true, "/v1/responses", `{"version":1,"policy_id":"route_16","policy_name":"Production","policy_version":3,"fallback_mode":"auto","requested_model":"gpt-5","final_model":"gpt-5","model_rewritten":false,"steps":[{"sequence":1,"kind":"policy_match","outcome":"matched"}]}`, "Alice", int64(11),
			"Production", int64(13), "gpt-5", "gpt-5-2026-07-01", 120, 800, int64(5), int64(3),
			true, nil, false, 100, 20, 5, 2, 3, 4, nil, "req_provider_1",
		))

	items, total, err := repo.List(context.Background(), 7, biz.LogFilter{From: from, To: to}, 0, 20)
	if err != nil {
		t.Fatalf("list logs: %v", err)
	}
	if total != 1 || len(items) != 1 {
		t.Fatalf("unexpected result: total=%d items=%d", total, len(items))
	}
	got := items[0]
	if got.MemberName != "Alice" || got.APIKeyName != "Production" {
		t.Fatalf("unexpected item: %+v", got)
	}
	if got.OriginalCostUsdCents == nil || *got.OriginalCostUsdCents != 5 || got.CostUsdCents != 3 {
		t.Fatalf("unexpected costs: original=%v discounted=%d", got.OriginalCostUsdCents, got.CostUsdCents)
	}
	if got.ClientIP == nil || *got.ClientIP != "203.0.113.9" || got.IsStream == nil || !*got.IsStream || got.RequestPath == nil || *got.RequestPath != "/v1/responses" {
		t.Fatalf("unexpected call metadata: %+v", got)
	}
	if got.RoutingTrace == nil || got.RoutingTrace.PolicyID != "route_16" || got.RoutingTrace.PolicyName != "Production" {
		t.Fatalf("unexpected route trace: %+v", got.RoutingTrace)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestLogsRepoListQueryMatchesCallMetadataAndPolicyName(t *testing.T) {
	repo, mock := newMockLogsRepo(t)
	from := time.Date(2026, 7, 11, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 7, 19, 0, 0, 0, 0, time.UTC)
	like := "%production%"
	filterPattern := `(?s)LOWER\(COALESCE\(ur\.client_ip::text, ''\)\) LIKE .*LOWER\(COALESCE\(ur\.request_path, ''\)\) LIKE .*LOWER\(COALESCE\(ur\.route_trace->>'policy_name', ''\)\) LIKE`
	expectPersonalUsageTable(mock, 7)
	mock.ExpectQuery(`SELECT count\(\*\) FROM personal_usage_records AS ur.*`+filterPattern).
		WithArgs(int64(7), from, to, like, like, like, like, like, like, like).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`SELECT .* FROM personal_usage_records AS ur.*`+filterPattern).
		WithArgs(int64(7), from, to, like, like, like, like, like, like, like, 20).
		WillReturnRows(sqlmock.NewRows([]string{
			"request_id", "ts", "client_ip", "is_stream", "request_path", "route_trace", "member_name", "member_id", "api_key_name", "api_key_id",
			"model", "response_model", "first_token_ms", "duration_ms", "original_cost_usd_cents", "cost_usd_cents",
			"ok", "error_code", "is_fallback", "input_tokens", "output_tokens",
			"cached_tokens", "reasoning_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens",
			"billing_breakdown", "upstream_request_id",
		}))

	if _, _, err := repo.List(context.Background(), 7, biz.LogFilter{From: from, To: to, Query: " Production "}, 0, 20); err != nil {
		t.Fatalf("list logs: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func TestLogsRepoDetailReadsUsageRecordsAndMapsUpstreamID(t *testing.T) {
	repo, mock := newMockLogsRepo(t)
	requestID := "0198f74e-1544-7d85-b972-ff90cfc8f941"
	ts := time.Date(2026, 7, 18, 8, 0, 0, 0, time.UTC)
	expectPersonalUsageTable(mock, 7)
	mock.ExpectQuery(`SELECT .* FROM personal_usage_records AS ur`).
		WithArgs(int64(7), requestID, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"request_id", "ts", "client_ip", "is_stream", "request_path", "route_trace", "member_name", "member_id", "api_key_name", "api_key_id",
			"model", "response_model", "first_token_ms", "duration_ms", "original_cost_usd_cents", "cost_usd_cents",
			"ok", "error_code", "is_fallback", "input_tokens", "output_tokens",
			"cached_tokens", "reasoning_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens",
			"billing_breakdown", "upstream_request_id", "family", "provider_usage", "tool_facts",
		}).AddRow(
			requestID, ts, nil, nil, nil, nil, "Alice", int64(11), "Production", int64(13), "gpt-5", nil,
			120, 800, int64(5), int64(3), false, "http_503", true, 100, 20, 5, 2, 3, 4,
			`{"currency":"USD","discount_off_percent":"0","charged_cost_usd":0.03,"items":[]}`, "req_provider_1", "openai",
			`{"input_tokens":100,"input_tokens_details":{"cached_tokens":5}}`,
			`{"version":1,"entries":[{"tool_type":"web_search","model_call_count":1}]}`,
		))

	detail, err := repo.Detail(context.Background(), 7, nil, requestID)
	if err != nil {
		t.Fatalf("detail log: %v", err)
	}
	if detail == nil || detail.RequestID != requestID || detail.UpstreamRequestID != "req_provider_1" {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	if detail.Family != "openai" {
		t.Fatalf("family=%q, want openai", detail.Family)
	}
	if detail.OK || detail.ErrorCode != "http_503" || !detail.IsFallback {
		t.Fatalf("unexpected status fields: %+v", detail.LogItem)
	}
	if detail.CacheWrite5mTokens != 3 || detail.CacheWrite1hTokens != 4 || detail.Billing == nil {
		t.Fatalf("missing billing projection: %+v", detail)
	}
	if detail.Billing.DiscountOffPercent != 0 {
		t.Fatalf("discount off percent=%v, want 0", detail.Billing.DiscountOffPercent)
	}
	var providerUsage map[string]any
	if err := json.Unmarshal(detail.ProviderUsage, &providerUsage); err != nil {
		t.Fatalf("provider usage is not valid json: %s err=%v", detail.ProviderUsage, err)
	}
	if providerUsage["input_tokens"] != float64(100) {
		t.Fatalf("unexpected provider usage: %+v", providerUsage)
	}
	if !strings.Contains(string(detail.ToolFacts), `"tool_type":"web_search"`) {
		t.Fatalf("unexpected tool facts: %s", detail.ToolFacts)
	}
	if detail.ClientIP != nil || detail.IsStream != nil || detail.RequestPath != nil || detail.RoutingTrace != nil {
		t.Fatalf("legacy call metadata must remain nil: %+v", detail.LogItem)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

func expectPersonalUsageTable(mock sqlmock.Sqlmock, workspaceID int64) {
	mock.ExpectQuery(`SELECT "type" FROM "workspaces" WHERE id = \$1 LIMIT \$2`).
		WithArgs(workspaceID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"type"}).AddRow(biz.WorkspaceTypePersonal))
}

func newMockLogsRepo(t *testing.T) (biz.LogsRepo, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("create sql mock: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{
		Conn:                 sqlDB,
		PreferSimpleProtocol: true,
	}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("open gorm: %v", err)
	}
	return NewLogsRepo(&Data{primary: db, analytics: db}, log.NewStdLogger(io.Discard)), mock
}
