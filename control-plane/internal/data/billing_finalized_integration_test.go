//go:build integration

package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/shopspring/decimal"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func TestBillingUnavailablePostgresEndToEnd(t *testing.T) {
	pgDSN := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if pgDSN == "" {
		t.Fatal("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	silentGORM := gormlogger.Default.LogMode(gormlogger.Silent)
	admin, err := gorm.Open(postgres.Open(pgDSN), &gorm.Config{Logger: silentGORM})
	if err != nil {
		t.Fatal(err)
	}
	schema := "billing_unavailable_" + time.Now().UTC().Format("20060102150405_000000000")
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })
	db, err := gorm.Open(postgres.Open(withSearchPath(t, pgDSN, schema)), &gorm.Config{Logger: silentGORM})
	if err != nil {
		t.Fatal(err)
	}
	schemaSQL, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(schemaSQL)).Error; err != nil {
		t.Fatalf("apply canonical schema: %v", err)
	}

	usageTS := time.Date(2026, 7, 22, 8, 32, 12, 0, time.UTC)
	ensureBillingUsageTestPartition(t, db, usageTS)
	upstreamID := "2049987654321098767"
	record := &UsageRecord{
		RequestID: "33333333-3333-3333-3333-333333333333", UpstreamRequestID: &upstreamID,
		WorkspaceID: 27, APIKeyID: 28, MemberID: 29, UserID: 30,
		Model: "gpt-5", Family: "openai", Vendor: "openai", BillingType: "credit_balance",
		InputTokens: 7, OutputTokens: 9, CostUsdCents: 0, CostUSD: "0",
		DiscountSnapshot: json.RawMessage(`[]`), BillingStatus: "waiting_bill", OK: true, Ts: usageTS,
		ProviderUsage: json.RawMessage(`{"input_tokens":7,"output_tokens":9}`),
	}
	if err := insertTokenIntegrationUsage(db, record); err != nil {
		t.Fatalf("insert waiting usage: %v", err)
	}
	body := []byte(`{
		"eventId":"2051123456789012347","eventType":"billing.finalized","schemaVersion":2,
		"publishedAt":"2026-07-22T08:32:15.123Z",
		"billing":{"requestId":"2049987654321098767","apiType":"chat","modelCode":"gpt-5",
		"requestTime":"2026-07-22T08:32:12.000Z","billedAt":"2026-07-22T08:32:15.000Z",
		"settlementOutcome":"UNAVAILABLE","totalTokens":null,"currency":"USD","items":[],"totalAmount":null}}
	`)
	logger := log.NewStdLogger(io.Discard)
	uc := biz.NewBillingFinalizedUsecase(&billingFinalizationRepo{data: &Data{primary: db}, log: log.NewHelper(logger)}, nil, logger)
	result, err := uc.HandleBillingFinalized(context.Background(), body)
	if err != nil || result.Outcome != biz.BillingFinalizedOutcomeUnavailable {
		t.Fatalf("first HandleBillingFinalized = (%+v, %v)", result, err)
	}
	assertUnavailableUsageRow(t, db, record.RequestID, 7, 9)

	result, err = uc.HandleBillingFinalized(context.Background(), body)
	if err != nil || result.Outcome != biz.BillingFinalizedOutcomeDuplicate {
		t.Fatalf("duplicate HandleBillingFinalized = (%+v, %v)", result, err)
	}

	settledBody := bytes.Replace(body, []byte(`"eventId":"2051123456789012347"`), []byte(`"eventId":"2051123456789012348"`), 1)
	settledBody = bytes.Replace(settledBody, []byte(`"settlementOutcome":"UNAVAILABLE","totalTokens":null,"currency":"USD","items":[],"totalAmount":null`), []byte(`"settlementOutcome":"SETTLED","totalTokens":1,"currency":"USD","items":[{"type":"input_tokens","tokenCount":1,"unitPrice":"1","priceUnit":"1M_tokens","amount":"1","pricingType":"standard"}],"totalAmount":"1"`), 1)
	if _, err := uc.HandleBillingFinalized(context.Background(), settledBody); !errors.Is(err, biz.ErrBillingFinalizedPermanent) {
		t.Fatalf("conflicting SETTLED err=%v, want permanent conflict", err)
	}
	assertUnavailableUsageRow(t, db, record.RequestID, 7, 9)
}

func assertUnavailableUsageRow(t *testing.T, db *gorm.DB, requestID string, inputTokens, outputTokens int) {
	t.Helper()
	var got struct {
		Settled              bool
		BillingStatus        string
		BillingSource        *string
		BillingEventID       *string
		BillingSchemaVersion *int
		BillingSettledAt     *time.Time
		OriginalCostUSD      *string `gorm:"column:original_cost_usd"`
		CostUSD              string  `gorm:"column:cost_usd"`
		InputTokens          int
		OutputTokens         int
	}
	if err := db.Table("personal_usage_records").Where("request_id = ?", requestID).Take(&got).Error; err != nil {
		t.Fatal(err)
	}
	cost, costErr := decimal.NewFromString(got.CostUSD)
	if got.Settled || got.BillingStatus != "unavailable" || got.BillingSource == nil || *got.BillingSource != "mq" ||
		got.BillingEventID == nil || *got.BillingEventID != "2051123456789012347" || got.BillingSchemaVersion == nil || *got.BillingSchemaVersion != 2 ||
		got.BillingSettledAt != nil || got.OriginalCostUSD != nil || costErr != nil || !cost.IsZero() || got.InputTokens != inputTokens || got.OutputTokens != outputTokens {
		t.Fatalf("unavailable row=%+v", got)
	}
	var outboxCount int64
	if err := db.Table("event_outbox").Count(&outboxCount).Error; err != nil {
		t.Fatal(err)
	}
	if outboxCount != 0 {
		t.Fatalf("UNAVAILABLE created %d outbox rows", outboxCount)
	}
}

func TestBillingFinalizedTokenProjectionPostgresEndToEnd(t *testing.T) {
	pgDSN := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if pgDSN == "" {
		t.Fatal("PLATFORM_TEST_POSTGRES_DSN is required")
	}

	silentGORM := gormlogger.Default.LogMode(gormlogger.Silent)
	admin, err := gorm.Open(postgres.Open(pgDSN), &gorm.Config{Logger: silentGORM})
	if err != nil {
		t.Fatal(err)
	}
	schema := "billing_tokens_" + time.Now().UTC().Format("20060102150405_000000000")
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })

	db, err := gorm.Open(postgres.Open(withSearchPath(t, pgDSN, schema)), &gorm.Config{Logger: silentGORM})
	if err != nil {
		t.Fatal(err)
	}
	schemaSQL, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(schemaSQL)).Error; err != nil {
		t.Fatalf("apply canonical schema: %v", err)
	}

	ctx := context.Background()
	usageTS := time.Date(2026, 8, 2, 20, 0, 0, 0, time.UTC)
	ensureBillingUsageTestPartition(t, db, usageTS)
	upstreamID := "2083996978198024193"
	providerUsage := json.RawMessage(`{"input_tokens":999,"output_tokens":888}`)
	record := &UsageRecord{
		RequestID: "11111111-1111-1111-1111-111111111111", UpstreamRequestID: &upstreamID,
		WorkspaceID: 7, APIKeyID: 8, MemberID: 9, UserID: 10,
		Model: "claude-sonnet-4", Family: "anthropic", Vendor: "anthropic", BillingType: "credit_balance",
		DiscountSnapshot: json.RawMessage(`[]`), CostUsdCents: 0, CostUSD: "0",
		BillingStatus: "waiting_bill", OK: true, Ts: usageTS, ProviderUsage: providerUsage,
	}
	if err := insertTokenIntegrationUsage(db, record); err != nil {
		t.Fatalf("insert waiting usage: %v", err)
	}

	event := biz.BillingFinalizedEvent{
		EventID: "2083997025870446593", EventType: "billing.finalized", SchemaVersion: 1,
		PublishedAt: usageTS.Add(time.Minute),
		Billing: biz.BillingFinalizedPayload{
			RequestID: upstreamID, APIType: "messages", ModelCode: record.Model,
			RequestTime: usageTS, BilledAt: usageTS.Add(time.Minute), TotalTokens: 81, Currency: "USD",
			Items: []biz.BillingFinalizedLineItem{
				{Type: "input_tokens", TokenCount: 11, UnitPrice: "0", PriceUnit: "1M_tokens", Amount: "0", PricingType: "standard"},
				{Type: "output_tokens", TokenCount: 12, UnitPrice: "0", PriceUnit: "1M_tokens", Amount: "0", PricingType: "standard"},
				{Type: "cache_read_tokens", TokenCount: 13, UnitPrice: "0", PriceUnit: "1M_tokens", Amount: "0", PricingType: "standard"},
				{Type: "reasoning_tokens", TokenCount: 14, UnitPrice: "0", PriceUnit: "1M_tokens", Amount: "0", PricingType: "standard"},
				{Type: "cache_write_tokens", TokenCount: 15, UnitPrice: "0", PriceUnit: "1M_tokens", Amount: "0", PricingType: "standard"},
				{Type: "cache_creation_1h_tokens", TokenCount: 16, UnitPrice: "0", PriceUnit: "1M_tokens", Amount: "0", PricingType: "standard"},
			},
			TotalAmount: "0",
		},
	}
	body, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	logger := log.NewStdLogger(io.Discard)
	uc := biz.NewBillingFinalizedUsecase(&billingFinalizationRepo{data: &Data{primary: db}, log: log.NewHelper(logger)}, nil, logger)
	result, err := uc.HandleBillingFinalized(ctx, body)
	if err != nil || result.Outcome != biz.BillingFinalizedOutcomeSettled {
		t.Fatalf("first HandleBillingFinalized = (%+v, %v)", result, err)
	}
	assertOfficialTokenRow(t, db, record.RequestID, [6]int{11, 12, 13, 14, 15, 16}, providerUsage, "0")

	result, err = uc.HandleBillingFinalized(ctx, body)
	if err != nil || result.Outcome != biz.BillingFinalizedOutcomeDuplicate {
		t.Fatalf("duplicate HandleBillingFinalized = (%+v, %v)", result, err)
	}
	assertOfficialTokenRow(t, db, record.RequestID, [6]int{11, 12, 13, 14, 15, 16}, providerUsage, "0")

	if err := db.Table("personal_usage_records").Where("request_id = ?", record.RequestID).Updates(map[string]any{
		"input_tokens": 99, "output_tokens": 99, "cached_tokens": 99, "reasoning_tokens": 99,
		"cache_write_5m_tokens": 99, "cache_write_1h_tokens": 99,
	}).Error; err != nil {
		t.Fatal(err)
	}
}

func ensureBillingUsageTestPartition(t *testing.T, db *gorm.DB, ts time.Time) {
	t.Helper()
	day := ts.UTC().Truncate(24 * time.Hour)
	child := "personal_usage_records_" + day.Format("20060102")
	statement := fmt.Sprintf(
		`CREATE TABLE IF NOT EXISTS %s PARTITION OF personal_usage_records FOR VALUES FROM ('%s') TO ('%s')`,
		child, day.Format(time.RFC3339), day.Add(24*time.Hour).Format(time.RFC3339),
	)
	if err := db.Exec(statement).Error; err != nil {
		t.Fatalf("create billing test partition: %v", err)
	}
}

func insertTokenIntegrationUsage(db *gorm.DB, record *UsageRecord) error {
	record.ToolCostUSD = "0"
	record.ToolBillingStatus = "not_applicable"
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`INSERT INTO usage_settlement_keys (workspace_id, request_id, usage_ts) VALUES (?, ?, ?)`,
			record.WorkspaceID, record.RequestID, record.Ts).Error; err != nil {
			return err
		}
		if err := tx.Exec(`SELECT set_config('app.billing_settlement_version', '2', true)`).Error; err != nil {
			return err
		}
		return tx.Table("personal_usage_records").Create(record).Error
	})
}

func assertOfficialTokenRow(t *testing.T, db *gorm.DB, requestID string, want [6]int, wantProvider json.RawMessage, wantCost string) {
	t.Helper()
	var got struct {
		InputTokens        int
		OutputTokens       int
		CachedTokens       int
		ReasoningTokens    int
		CacheWrite5mTokens int `gorm:"column:cache_write_5m_tokens"`
		CacheWrite1hTokens int `gorm:"column:cache_write_1h_tokens"`
		ProviderUsage      json.RawMessage
		CostUSD            string `gorm:"column:cost_usd"`
	}
	if err := db.Table("personal_usage_records").Where("request_id = ?", requestID).Take(&got).Error; err != nil {
		t.Fatal(err)
	}
	actual := [6]int{got.InputTokens, got.OutputTokens, got.CachedTokens, got.ReasoningTokens, got.CacheWrite5mTokens, got.CacheWrite1hTokens}
	if actual != want {
		t.Fatalf("token projection=%v, want %v", actual, want)
	}
	var gotCompact, wantCompact bytes.Buffer
	if err := json.Compact(&gotCompact, got.ProviderUsage); err != nil {
		t.Fatal(err)
	}
	if err := json.Compact(&wantCompact, wantProvider); err != nil {
		t.Fatal(err)
	}
	if gotCompact.String() != wantCompact.String() {
		t.Fatalf("provider_usage=%s, want unchanged %s", got.ProviderUsage, wantProvider)
	}
	gotCost, gotCostErr := decimal.NewFromString(got.CostUSD)
	wantCostDecimal, wantCostErr := decimal.NewFromString(wantCost)
	if gotCostErr != nil || wantCostErr != nil || !gotCost.Equal(wantCostDecimal) {
		t.Fatalf("cost_usd=%s, want unchanged %s", got.CostUSD, wantCost)
	}
}
