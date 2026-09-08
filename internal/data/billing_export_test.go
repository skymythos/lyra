package data

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/xuri/excelize/v2"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestBillingExportXLSXRendererStableSheets(t *testing.T) {
	asOf := time.Date(2026, 7, 20, 1, 2, 3, 0, time.UTC)
	job := &biz.BillingExportJob{ID: 42, Period: "2026-06", Timezone: "Asia/Shanghai", RangeStart: time.Date(2026, 5, 31, 16, 0, 0, 0, time.UTC), RangeEnd: time.Date(2026, 6, 30, 16, 0, 0, 0, time.UTC), DataAsOf: &asOf}
	raw, err := NewBillingExportXLSXRenderer().Render(
		job,
		[]biz.BillingExportSummary{{Model: "=HYPERLINK(\"x\")", Vendor: "anthropic", Family: "claude", RequestCount: 2, OriginalAmountUSD: "1.000000000000000001", ActualAmountUSD: "0.750000000000000001"}},
		[]biz.BillingExportDetail{{Model: "=HYPERLINK(\"x\")", Vendor: "anthropic", Family: "claude", ItemID: "input", Unit: "tokens", PriceUnit: "1M_tokens", UnitPriceUSD: "10", RequestCount: 2, Quantity: "100000", OriginalAmountUSD: "1.000000000000000001", ActualAmountUSD: "0.750000000000000001"}},
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	book, err := excelize.OpenReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	want := []string{"Successful Billing", "Billing Item Details", "Failed Calls"}
	if got := len(book.GetSheetList()); got != len(want) {
		t.Fatalf("sheet count=%d, want %d: %v", got, len(want), book.GetSheetList())
	}
	for i, sheet := range want {
		if got := book.GetSheetList()[i]; got != sheet {
			t.Fatalf("sheet[%d]=%s", i, got)
		}
	}
	if got, _ := book.GetCellValue("Successful Billing", "A10"); got != "'=HYPERLINK(\"x\")" {
		t.Fatalf("formula=%q", got)
	}
	if got, _ := book.GetCellValue("Billing Item Details", "D2"); got != "input" {
		t.Fatalf("billing item=%q", got)
	}
	for cell, want := range map[string]string{
		"F10": "1.000000000000000001",
		"H10": "0.750000000000000001",
		"F11": "1.000000000000000001",
		"H11": "0.750000000000000001",
	} {
		if got, _ := book.GetCellValue("Successful Billing", cell); got != want {
			t.Fatalf("%s=%q, want exact %q", cell, got, want)
		}
	}
	if rows, err := book.GetRows("Successful Billing"); err != nil || len(rows) != 11 {
		t.Fatalf("success sheet rows=%d, err=%v; billing details must be on their own sheet", len(rows), err)
	}
	if got, _ := book.GetCellValue("Billing Item Details", "A2"); got != "'=HYPERLINK(\"x\")" {
		t.Fatalf("detail formula=%q", got)
	}
	for cell, want := range map[string]string{
		"J2": "1.000000000000000001",
		"L2": "0.750000000000000001",
		"J3": "1.000000000000000001",
		"L3": "0.750000000000000001",
	} {
		if got, _ := book.GetCellValue("Billing Item Details", cell); got != want {
			t.Fatalf("%s=%q, want exact %q", cell, got, want)
		}
	}
	assertWorkbookHasNoHan(t, book)
}

func TestBillingExportXLSXRendererAllowsEmptyResult(t *testing.T) {
	asOf := time.Date(2026, 7, 25, 5, 0, 0, 0, time.UTC)
	job := &biz.BillingExportJob{
		ID:         43,
		Period:     "2025-04",
		Timezone:   "Asia/Shanghai",
		RangeStart: time.Date(2025, 3, 31, 16, 0, 0, 0, time.UTC),
		RangeEnd:   time.Date(2025, 4, 30, 16, 0, 0, 0, time.UTC),
		DataAsOf:   &asOf,
	}
	raw, err := NewBillingExportXLSXRenderer().Render(job, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	book, err := excelize.OpenReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	if got, _ := book.GetCellValue("Successful Billing", "D10"); got != "0" {
		t.Fatalf("empty export request total=%q, want 0", got)
	}
	if got, _ := book.GetCellValue("Billing Item Details", "A2"); got != "Subtotal" {
		t.Fatalf("empty detail subtotal=%q, want Subtotal", got)
	}
	if rows, err := book.GetRows("Failed Calls"); err != nil || len(rows) != 1 {
		t.Fatalf("failed calls rows=%d, err=%v; want header only", len(rows), err)
	}
}

func TestBillingExportXLSXRendererListsFailedCallsSeparately(t *testing.T) {
	job := &biz.BillingExportJob{
		ID:         43,
		Period:     "2026-07",
		Timezone:   "Asia/Shanghai",
		RangeStart: time.Date(2026, 6, 30, 16, 0, 0, 0, time.UTC),
		RangeEnd:   time.Date(2026, 7, 31, 16, 0, 0, 0, time.UTC),
	}
	failureTime := time.Date(2026, 7, 18, 1, 10, 11, 0, time.UTC)
	raw, err := NewBillingExportXLSXRenderer().Render(job, nil, nil, []biz.BillingExportFailure{{
		Time:          failureTime,
		RequestID:     "=unsafe-request-id",
		MemberName:    "Member A",
		APIKeyName:    "default",
		Model:         "claude-opus-4-8",
		ResponseModel: "claude-opus-4-8-202607",
		DurationMs:    783,
		ErrorCode:     "=" + strings.Repeat("x", 300),
	}})
	if err != nil {
		t.Fatal(err)
	}
	book, err := excelize.OpenReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	if got, _ := book.GetCellValue("Failed Calls", "A2"); got != "2026-07-18 09:10:11" {
		t.Fatalf("failure time=%q", got)
	}
	if got, _ := book.GetCellValue("Failed Calls", "B2"); got != "'=unsafe-request-id" {
		t.Fatalf("request id=%q", got)
	}
	if got, _ := book.GetCellValue("Failed Calls", "H2"); !strings.HasPrefix(got, "'=") || len([]rune(got)) != 257 {
		t.Fatalf("bounded safe error code=%q (runes=%d)", got, len([]rune(got)))
	}
}

func containsHan(value string) bool {
	return strings.IndexFunc(value, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
}

func assertWorkbookHasNoHan(t *testing.T, book *excelize.File) {
	t.Helper()
	for _, sheet := range book.GetSheetList() {
		if containsHan(sheet) {
			t.Fatalf("sheet name is not English: %q", sheet)
		}
		rows, err := book.GetRows(sheet)
		if err != nil {
			t.Fatalf("read sheet %q: %v", sheet, err)
		}
		for rowIndex, row := range rows {
			for columnIndex, value := range row {
				if containsHan(value) {
					t.Fatalf("non-English text at %s row=%d column=%d: %q", sheet, rowIndex+1, columnIndex+1, value)
				}
			}
		}
	}
}

func TestBillingExportXLSXRendererRejectsTooManyFailedCalls(t *testing.T) {
	job := &biz.BillingExportJob{Timezone: "UTC"}
	failures := make([]biz.BillingExportFailure, biz.BillingExportFailureRowLimit+1)
	if _, err := NewBillingExportXLSXRenderer().Render(job, nil, nil, failures); err == nil {
		t.Fatal("oversized failed-call sheet was accepted")
	}
}

func TestValidateBillingExportMaterialization(t *testing.T) {
	summaries := []biz.BillingExportSummary{{Model: "model-a", OriginalAmountUSD: "1.000000000000000001", ActualAmountUSD: "0.750000000000000001"}}
	details := []biz.BillingExportDetail{
		{Model: "model-a", OriginalAmountUSD: "0.900000000000000001", ActualAmountUSD: "0.700000000000000001"},
		{Model: "model-a", ItemID: "rounding_adjustment", OriginalAmountUSD: "0.100000000000000000", ActualAmountUSD: "0.050000000000000000"},
	}
	if err := validateBillingExportMaterialization(summaries, details); err != nil {
		t.Fatal(err)
	}
	details[1].ActualAmountUSD = "0.04"
	if err := validateBillingExportMaterialization(summaries, details); err == nil {
		t.Fatal("unreconciled materialization accepted")
	}
}

func TestBillingExportRetryInPlaceAndAttemptFencingPostgres(t *testing.T) {
	dsn := os.Getenv("PLATFORM_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required for PostgreSQL integration")
	}
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewBillingExportRepo(&Data{primary: db}, log.NewStdLogger(io.Discard))
	now := time.Now().UTC()
	failedID := int64(990000000000000401)
	runningID := int64(990000000000000402)
	for _, id := range []int64{failedID, runningID} {
		_ = db.Where("id = ?", id).Delete(&BillingExportJob{}).Error
	}
	t.Cleanup(func() {
		for _, id := range []int64{failedID, runningID} {
			_ = db.Where("id = ?", id).Delete(&BillingExportJob{}).Error
		}
	})
	failed := &BillingExportJob{
		ID: failedID, WorkspaceID: 2001, RequestedByUserID: 1001,
		PeriodType: "month", Period: "2026-07", Timezone: "UTC",
		RangeStart: now.Add(-24 * time.Hour), RangeEnd: now, Status: biz.BillingExportFailed,
		ObjectKey: stringPtr("old/attempt-3.xlsx"), FileName: "bill.xlsx", SHA256: stringPtr(strings.Repeat("a", 64)),
		SizeBytes: 42, RequestCount: 7, ErrorReason: stringPtr("failed"), Attempt: 3,
		RequestedAt: now.Add(-time.Hour), QueuedAt: now.Add(-time.Hour), UpdatedAt: now,
	}
	if err := db.Create(failed).Error; err != nil {
		t.Fatal(err)
	}
	locator := &biz.BillingExportStorageLocator{Bucket: "exports", Region: "us-east-1"}
	sameHash := strings.Repeat("d", 64)
	retried, err := repo.Retry(context.Background(), 2001, 1001, failedID, sameHash, locator)
	if err != nil {
		t.Fatal(err)
	}
	if retried == nil || retried.ID != failedID || retried.Status != biz.BillingExportQueued || retried.Attempt != 3 {
		t.Fatalf("retried = %#v", retried)
	}
	if retried.ObjectKey != "" || retried.SHA256 != "" || retried.SizeBytes != 0 || retried.RequestCount != 0 || retried.ErrorReason != "" {
		t.Fatalf("terminal fields were not reset: %#v", retried)
	}
	var count int64
	if err := db.Model(&BillingExportJob{}).Where("id = ?", failedID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("row count = %d, err = %v", count, err)
	}
	if replay, err := repo.Retry(context.Background(), 2001, 1001, failedID, sameHash, locator); err != nil || replay == nil || replay.ID != failedID {
		t.Fatalf("same request replay = %#v, %v", replay, err)
	}
	if separate, err := repo.Retry(context.Background(), 2001, 1001, failedID, strings.Repeat("e", 64), locator); err != nil || separate != nil {
		t.Fatalf("queued task accepted a separate retry = %#v, %v", separate, err)
	}

	running := &BillingExportJob{
		ID: runningID, WorkspaceID: 2001, RequestedByUserID: 1001,
		PeriodType: "month", Period: "2026-07", Timezone: "UTC",
		RangeStart: now.Add(-24 * time.Hour), RangeEnd: now, Status: biz.BillingExportRunning,
		FileName: "bill.xlsx", Attempt: 2, RequestedAt: now, QueuedAt: now, UpdatedAt: now,
	}
	if err := db.Create(running).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.SetStorageLocator(context.Background(), runningID, 1, locator); err == nil {
		t.Fatal("stale attempt persisted a storage locator")
	}
	if err := repo.SetStorageLocator(context.Background(), runningID, 2, locator); err != nil {
		t.Fatal(err)
	}
	var persisted BillingExportJob
	if err := db.Where("id = ?", runningID).First(&persisted).Error; err != nil {
		t.Fatal(err)
	}
	var persistedLocator biz.BillingExportStorageLocator
	if len(persisted.StorageLocator) == 0 || json.Unmarshal(persisted.StorageLocator, &persistedLocator) != nil || persistedLocator.Bucket != "exports" {
		t.Fatalf("storage locator was not persisted: %s", persisted.StorageLocator)
	}
	if err := repo.MarkReady(context.Background(), runningID, 1, "old.xlsx", strings.Repeat("b", 64), 1, 1); err == nil {
		t.Fatal("stale attempt marked the task ready")
	}
	if err := repo.MarkReady(context.Background(), runningID, 2, "attempt-2.xlsx", strings.Repeat("c", 64), 2, 2); err != nil {
		t.Fatal(err)
	}
}

func stringPtr(value string) *string { return &value }

func TestBillingExportMaterializeSeparatesFailedCallsPostgres(t *testing.T) {
	dsn := os.Getenv("PLATFORM_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required for PostgreSQL integration")
	}
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	schema := fmt.Sprintf("billing_export_test_%d", time.Now().UnixNano())
	if err := db.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("SET search_path TO " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.Exec("SET search_path TO public").Error
		_ = db.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE").Error
	})
	if err := db.Exec(`
		CREATE TABLE billing_export_jobs (
			id bigint PRIMARY KEY, status text NOT NULL, attempt integer NOT NULL DEFAULT 0,
			data_as_of timestamptz, updated_at timestamptz
		);
		CREATE TABLE api_keys (id bigint PRIMARY KEY, name text);
		CREATE TABLE workspace_members (id bigint PRIMARY KEY, name text);
		CREATE TABLE users (id bigint PRIMARY KEY, name text);
		CREATE TABLE workspaces (id bigint PRIMARY KEY, type text NOT NULL, created_at timestamptz NOT NULL);
		CREATE TABLE personal_usage_records (
			request_id uuid NOT NULL, ts timestamptz NOT NULL, workspace_id bigint NOT NULL,
			api_key_id bigint, member_id bigint, user_id bigint, settled boolean NOT NULL,
			ok boolean NOT NULL, vendor text, family text, model text, response_model text,
			duration_ms integer, error_code text, cost_usd numeric(38,18) NOT NULL,
			original_cost_usd numeric(38,18), cost_usd_cents bigint NOT NULL DEFAULT 0,
			credits_charged integer NOT NULL DEFAULT 0, billing_breakdown jsonb
		)`).Error; err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	if err := db.Exec(`
		INSERT INTO billing_export_jobs (id, status, updated_at) VALUES (1, 'running', now());
		INSERT INTO api_keys (id, name) VALUES (11, 'default');
		INSERT INTO workspace_members (id, name) VALUES (12, 'Member A');
		INSERT INTO users (id, name) VALUES (13, 'User A');
		INSERT INTO workspaces (id, type, created_at) VALUES (7, 'personal', '2026-06-01T00:00:00Z');
		INSERT INTO personal_usage_records
			(request_id, ts, workspace_id, api_key_id, member_id, user_id, settled, ok,
			 vendor, family, model, response_model, duration_ms, error_code, cost_usd,
			 original_cost_usd, billing_breakdown)
		VALUES
			('11111111-1111-1111-1111-111111111111', ?, 7, 11, 12, 13, true, true,
			 'openai', 'gpt', 'gpt-test', 'gpt-test-202607', 120, NULL,
			 0.005000000000000000, 0.010000000000000000,
			 '{"currency":"USD","original_cost_usd_exact":"0.010000000000000000","subtotal_usd_exact":"0.005000000000000000","charged_cost_usd_exact":"0.005000000000000000","items":[{"item_id":"input","unit":"tokens","unit_price_usd_per_1m":10,"quantity":1000,"original_cost_usd_exact":"0.010000000000000000","cost_usd_exact":"0.005000000000000000"}]}'::jsonb),
			('22222222-2222-2222-2222-222222222222', ?, 7, 11, 12, 13, true, false,
			 'anthropic', 'claude', 'claude-test', '', 783, 'upstream_timeout',
			 0, NULL, NULL),
			('33333333-3333-3333-3333-333333333333', ?, 7, 11, 12, 13, true, true,
			 'google', 'gemini', 'free-test', 'free-test', 80, NULL,
			 0, 0, '{"legacy":true}'::jsonb),
			('44444444-4444-4444-4444-444444444444', ?, 7, 11, 12, 13, true, true,
			 'openai', 'gpt', 'gpt-test', 'gpt-test-202607', 220, NULL,
			 0.010000000000000000, 0.010000000000000000,
			 '{"currency":"USD","original_cost_usd_exact":"0.010000000000000000","subtotal_usd_exact":"0.010000000000000000","charged_cost_usd_exact":"0.010000000000000000","items":[{"item_id":"web_search","unit":"calls","price_unit":"1K_calls","unit_price_usd":10,"quantity":1,"original_cost_usd_exact":"0.010000000000000000","cost_usd_exact":"0.010000000000000000"}]}'::jsonb)`, start.Add(time.Hour), start.Add(2*time.Hour), start.Add(3*time.Hour), start.Add(4*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	repo := NewBillingExportRepo(&Data{primary: db}, log.NewStdLogger(io.Discard))
	summaries, details, failures, _, err := repo.Materialize(context.Background(), 1, 7, 0, start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(summaries) != 1 || summaries[0].RequestCount != 2 || summaries[0].Model != "gpt-test" {
		t.Fatalf("summaries = %#v", summaries)
	}
	if len(details) != 2 {
		t.Fatalf("details = %#v", details)
	}
	var sawSearch bool
	for _, detail := range details {
		if detail.ItemID == "web_search" && detail.Unit == "calls" && detail.PriceUnit == "1K_calls" && detail.UnitPriceUSD == "10" && detail.Quantity == "1" {
			sawSearch = true
		}
	}
	if !sawSearch {
		t.Fatalf("details do not contain generic WebSearch call pricing: %#v", details)
	}
	if len(failures) != 1 || failures[0].RequestID != "22222222-2222-2222-2222-222222222222" || failures[0].ErrorCode != "upstream_timeout" {
		t.Fatalf("failures = %#v", failures)
	}

	if err := db.Exec("INSERT INTO billing_export_jobs (id, status, updated_at) VALUES (2, 'running', now())").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE personal_usage_records SET cost_usd_cents = 1 WHERE ok = false").Error; err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := repo.Materialize(context.Background(), 2, 7, 0, start, end); err == nil || !strings.Contains(err.Error(), "failed usage records unexpectedly contain charges") {
		t.Fatalf("charged failure error = %v", err)
	}
}

func TestToBillingExportJobRejectsCorruptStorageLocator(t *testing.T) {
	if _, err := toBillingExportJob(&BillingExportJob{ID: 42, StorageLocator: []byte(`{"bucket":`)}); err == nil {
		t.Fatal("corrupt non-empty storage locator was treated as a legacy row")
	}
}
