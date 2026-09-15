//go:build integration

package data

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestGatewaySupplyUsageCostPostgresSettlement(t *testing.T) {
	db, repo := newGatewaySupplyCostIntegrationDB(t)
	ctx := context.Background()

	requestID := uuid.NewString()
	reservation := reserveGatewaySupplyUsage(t, ctx, repo, 12, requestID)
	in := gatewaySupplyReport(reservation.ReservationID, requestID, 12)
	settleGatewaySupplyUsage(t, db, in)
	if in.CostUSD != "0.000242" || in.OriginalCostUSD != "0.000242" || in.CostUsdCents != 1 || in.OriginalCostUsdCents == nil || *in.OriginalCostUsdCents != 1 {
		t.Fatalf("frozen supply cost = cost=%q original=%q cents=%d original_cents=%v", in.CostUSD, in.OriginalCostUSD, in.CostUsdCents, in.OriginalCostUsdCents)
	}
	assertGatewaySupplyUsage(t, db, in.RequestID, true, "settled", "0.000242", 12, 11, false)

	settleGatewaySupplyUsage(t, db, in)
	var usageCount, settleCount int64
	if err := db.Table("usage_records").Where("request_id = ?", in.RequestID).Count(&usageCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&SupplyLedger{}).Where("reservation_id = ? AND kind = 'settle'", reservation.ReservationID).Count(&settleCount).Error; err != nil {
		t.Fatal(err)
	}
	if usageCount != 1 || settleCount != 1 {
		t.Fatalf("replay duplicated usage=%d supply_settles=%d", usageCount, settleCount)
	}
}

func TestGatewaySupplyUsageCostPostgresUnknownConfirmationAndIndependentKey(t *testing.T) {
	db, repo := newGatewaySupplyCostIntegrationDB(t)
	ctx := context.Background()

	requestID := uuid.NewString()
	reservation := reserveGatewaySupplyUsage(t, ctx, repo, 13, requestID)
	in := gatewaySupplyReport(reservation.ReservationID, requestID, 13)
	in.DeliveryStatus = "unknown"
	in.ResourceStatus = "upstream_error"
	in.UpstreamRequestID = ""
	in.OK = false
	in.InputTokens, in.OutputTokens, in.CachedTokens, in.ReasoningTokens = 0, 0, 0, 0
	in.CacheWrite5mTokens, in.CacheWrite1hTokens = 0, 0
	in.ProviderUsage = []byte(`{"phase":"unknown"}`)
	settleGatewaySupplyUsage(t, db, in)
	assertGatewaySupplyUsage(t, db, in.RequestID, false, "unavailable", "0.000000000000000000", 13, 0, true)

	confirmed := gatewaySupplyReport(reservation.ReservationID, requestID, 13)
	confirmed.Ts = in.Ts.Add(time.Minute)
	confirmed.ProviderUsage = []byte(`{"phase":"confirmed","exact":true}`)
	settleGatewaySupplyUsage(t, db, confirmed)
	assertGatewaySupplyUsage(t, db, confirmed.RequestID, true, "settled", "0.000242", 13, 0, true)

	var final UsageRecord
	if err := db.Table(usageRecordsTable).Where("api_key_id = ? AND request_id = ?", 13, requestID).Take(&final).Error; err != nil {
		t.Fatal(err)
	}
	if final.ResourceStatus == nil || *final.ResourceStatus != "success" || final.DeliveryStatus == nil || *final.DeliveryStatus != "completed" ||
		final.InputTokens != 100 || final.OutputTokens != 50 || final.CachedTokens != 20 || final.ReasoningTokens != 10 ||
		final.CacheWrite5mTokens != 5 || final.CacheWrite1hTokens != 7 || !sameJSONValue(final.ProviderUsage, confirmed.ProviderUsage) {
		t.Fatalf("confirmed usage facts were not fully persisted: %+v provider_usage=%s", final, final.ProviderUsage)
	}

	exactReplay := *confirmed
	exactReplay.Ts = confirmed.Ts.Add(time.Minute)
	settleGatewaySupplyUsage(t, db, &exactReplay)
	if !exactReplay.OK || exactReplay.DeliveryStatus != "completed" || !sameUsageAmount(exactReplay.CostUSD, "0.000242") {
		t.Fatalf("exact replay did not return canonical terminal state: %+v", exactReplay)
	}

	conflictingReplay := *confirmed
	conflictingReplay.Ts = confirmed.Ts.Add(2 * time.Minute)
	conflictingReplay.DeliveryStatus = "unknown"
	conflictingReplay.ResourceStatus = "upstream_error"
	conflictingReplay.OK = false
	if err := settleGatewaySupplyUsageResult(db, &conflictingReplay); err == nil {
		t.Fatal("terminal replay with a conflicting outcome was accepted")
	}

	conflictingTokens := *confirmed
	conflictingTokens.Ts = confirmed.Ts.Add(3 * time.Minute)
	conflictingTokens.InputTokens++
	if err := settleGatewaySupplyUsageResult(db, &conflictingTokens); err == nil {
		t.Fatal("terminal replay with conflicting token facts was accepted")
	}

	identityConflictID := uuid.NewString()
	identityReservation := reserveExistingGatewaySupplyUsage(t, ctx, repo, 13, identityConflictID)
	identityUnknown := gatewaySupplyReport(identityReservation.ReservationID, identityConflictID, 13)
	identityUnknown.UpstreamRequestID = ""
	identityUnknown.DeliveryStatus = "unknown"
	identityUnknown.ResourceStatus = "upstream_error"
	identityUnknown.OK = false
	settleGatewaySupplyUsage(t, db, identityUnknown)
	identityConfirmed := gatewaySupplyReport(identityReservation.ReservationID, identityConflictID, 13)
	identityConfirmed.Model = "different-model"
	identityConfirmed.Vendor = "different-vendor"
	identityConfirmed.UserID = 1
	if err := settleGatewaySupplyUsageResult(db, identityConfirmed); err == nil {
		t.Fatal("unknown confirmation with conflicting immutable identity was accepted")
	}

	var key APIKey
	if err := db.Where("id = ?", 13).Take(&key).Error; err != nil {
		t.Fatal(err)
	}
	if key.ScopeType != "user" || key.ScopeID != 2 {
		t.Fatalf("key scope=%s:%d, want user:2", key.ScopeType, key.ScopeID)
	}
}

func TestUsageWithoutExplicitPriceRemainsUnavailablePostgres(t *testing.T) {
	db, _ := newGatewaySupplyCostIntegrationDB(t)
	ts := time.Now().UTC()
	report := &biz.GatewayReportInput{
		RequestID: uuid.NewString(), UpstreamRequestID: "upstream-without-price",
		APIKeyID: 12, UserID: 1,
		Model: "unpriced-model", Family: "openai", Vendor: "test",
		OK: true, Ts: ts,
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		_, _, err := settleUsageWithResult(tx, report)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var row UsageRecord
	if err := db.Table(usageRecordsTable).Where("request_id = ?", report.RequestID).Take(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Settled || row.BillingStatus != "unavailable" || row.BillingFailureReason == nil || *row.BillingFailureReason != "retail_price_unconfigured" {
		t.Fatalf("unpriced usage was treated as settled: %+v", row)
	}
}

func TestGatewayManagedToolSynchronousSettlementPostgres(t *testing.T) {
	db, _ := newGatewaySupplyCostIntegrationDB(t)
	report := &biz.GatewayReportInput{
		RequestID: uuid.NewString(), UpstreamRequestID: "upstream-tool-sync", ReportSchemaVersion: 3,
		ResourceStatus: "success", DeliveryStatus: "completed", APIKeyID: 12, UserID: 1,
		Model: "unpriced-model", Family: "openai", Vendor: "test", OK: true, Ts: time.Now().UTC(),
		RetailPriceUnavailable: true,
		ToolFacts:              []byte(`{"version":1,"entries":[{"tool_type":"web_search","model_call_count":1,"provider_attempts":[{"provider":"firecrawl","attempted_count":1,"succeeded_count":1}]}]}`),
		ToolPricingSnapshot:    []byte(`{"version":1,"tool_type":"web_search","unit_price_usd_exact":"10","price_unit":"1K_calls","pricing_type":"platform_fixed"}`),
		ToolSuccessfulCalls:    1, ToolOriginalCostUSD: "0.01", ToolCostUSD: "0.01", ToolBillingStatus: "settled",
		ToolBilling:     &biz.BillingBreakdown{Currency: "USD", OriginalCostUSDExact: "0.01", SubtotalUSDExact: "0.01", ChargedCostUSDExact: "0.01"},
		OriginalCostUSD: "0.01", CostUSD: "0.01", CostUsdCents: 1,
	}
	originalCents := int64(1)
	report.OriginalCostUsdCents = &originalCents
	report.Billing = report.ToolBilling
	if err := db.Transaction(func(tx *gorm.DB) error {
		_, _, err := settleUsageWithResult(tx, report)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var row UsageRecord
	if err := db.Table(usageRecordsTable).Where("api_key_id = ? AND request_id = ?", report.APIKeyID, report.RequestID).Take(&row).Error; err != nil {
		t.Fatal(err)
	}
	if !row.Settled || row.BillingStatus != "settled" || row.ToolBillingStatus != "settled" || row.ToolBillingSettledAt == nil ||
		row.ToolSuccessfulCalls != 1 || !sameUsageAmount(row.CostUSD, "0.01") || !sameUsageAmount(row.ToolCostUSD, "0.01") {
		t.Fatalf("managed tool charge was not synchronously settled: %+v", row)
	}
}

func newGatewaySupplyCostIntegrationDB(t *testing.T) (*gorm.DB, biz.SupplyRepo) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	adminSQL, err := admin.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adminSQL.Close() })
	schema := fmt.Sprintf("gateway_supply_cost_%d", time.Now().UnixNano())
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })
	db, err := gorm.Open(postgres.Open(withSearchPath(t, dsn, schema)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	testSQL, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = testSQL.Close() })
	schemaSQL, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(schemaSQL)).Error; err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO users(id,email,email_normalized,password_hash,name,status,role,day_limit_usd_cents,d7_limit_usd_cents,d30_limit_usd_cents) VALUES (1,'supply@test.local','supply@test.local','x','Supply','active','member',NULL,NULL,NULL),(2,'second@test.local','second@test.local','x','Second','active','member',NULL,NULL,NULL)`,
		`INSERT INTO api_keys(id,scope_type,scope_id,name,secret_hash,secret_prefix,status,day_limit_usd_cents,d7_limit_usd_cents,d30_limit_usd_cents,limits_anchor) VALUES (12,'user',1,'member','member-hash','sk-member','active',NULL,NULL,NULL,now()),(13,'user',2,'second','second-hash','sk-second','active',NULL,NULL,NULL,now())`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db, NewSupplyRepo(&Data{primary: db, analytics: db}, configcrypt.New(strings.Repeat("11", 32)))
}

func reserveGatewaySupplyUsage(t *testing.T, ctx context.Context, repo biz.SupplyRepo, apiKeyID int64, requestID string) *biz.SupplyReservation {
	t.Helper()
	provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: "Supply " + requestID, Protocol: "openai", BaseURL: "https://example.com", APIKey: "secret", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	credit, err := money.ParseDecimal("0.01")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreditProvider(ctx, provider.ID, credit, "credit-"+requestID); err != nil {
		t.Fatal(err)
	}
	input, _ := money.ParseDecimal("1")
	output, _ := money.ParseDecimal("2")
	cached, _ := money.ParseDecimal("0.5")
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "supply-model", DisplayName: "Supply model", EmployeeInputPrice: &input, EmployeeOutputPrice: &output, EmployeeCachedInputPrice: &cached})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: "supply-model-v1", InputPrice: input, OutputPrice: output, CachedInputPrice: cached, Weight: 1, MaxInputTokens: 1000, MaxOutputTokens: 1000, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	reservation, err := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: apiKeyID, RequestID: requestID, Model: "supply-model", Protocol: "openai_responses"})
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.(*supplyRepo).Claim(ctx, biz.SupplyClaimInput{APIKeyID: apiKeyID, RequestID: requestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	return reservation
}

func reserveExistingGatewaySupplyUsage(t *testing.T, ctx context.Context, repo biz.SupplyRepo, apiKeyID int64, requestID string) *biz.SupplyReservation {
	t.Helper()
	reservation, err := repo.Reserve(ctx, biz.SupplyReserveInput{APIKeyID: apiKeyID, RequestID: requestID, Model: "supply-model", Protocol: "openai_responses"})
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.(*supplyRepo).Claim(ctx, biz.SupplyClaimInput{APIKeyID: apiKeyID, RequestID: requestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	return reservation
}

func gatewaySupplyReport(reservationID, requestID string, apiKeyID int64) *biz.GatewayReportInput {
	in := &biz.GatewayReportInput{RequestID: requestID, SupplyReservationID: reservationID, ReportSchemaVersion: 2, ResourceStatus: "success", DeliveryStatus: "completed", UpstreamRequestID: "upstream-" + requestID, APIKeyID: apiKeyID, Model: "supply-model", Family: "openai", Vendor: "supply", InputTokens: 100, OutputTokens: 50, CachedTokens: 20, ReasoningTokens: 10, CacheWrite5mTokens: 5, CacheWrite1hTokens: 7, OK: true, Ts: time.Now().UTC()}
	if apiKeyID == 12 {
		in.UserID = 1
	} else {
		in.UserID = 2
	}
	return in
}

func settleGatewaySupplyUsage(t *testing.T, db *gorm.DB, in *biz.GatewayReportInput) {
	t.Helper()
	if err := settleGatewaySupplyUsageResult(db, in); err != nil {
		t.Fatal(err)
	}
}

func settleGatewaySupplyUsageResult(db *gorm.DB, in *biz.GatewayReportInput) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := settleSupplyUsageCost(tx, in); err != nil {
			return err
		}
		_, _, err := settleUsageWithResult(tx, in)
		return err
	})
}

func assertGatewaySupplyUsage(t *testing.T, db *gorm.DB, requestID string, settled bool, billingStatus, cost string, apiKeyID, _ int64, wantIndependentIdentity bool) {
	t.Helper()
	var record struct {
		Settled       bool
		BillingStatus string
		CostUSD       string `gorm:"column:cost_usd"`
		APIKeyID      int64
		UserID        int64
	}
	if err := db.Table("usage_records").Where("request_id = ?", requestID).Take(&record).Error; err != nil {
		t.Fatal(err)
	}
	expectedCost, err := money.ParseDecimal(cost)
	if err != nil {
		t.Fatal(err)
	}
	actualCost, err := money.ParseDecimal(record.CostUSD)
	if err != nil {
		t.Fatal(err)
	}
	if record.Settled != settled || record.BillingStatus != billingStatus || actualCost.Cmp(expectedCost) != 0 || record.APIKeyID != apiKeyID {
		t.Fatalf("usage record = settled=%v status=%q cost=%q key=%d user=%d", record.Settled, record.BillingStatus, record.CostUSD, record.APIKeyID, record.UserID)
	}
	wantUserID := int64(1)
	if wantIndependentIdentity {
		wantUserID = 2
	}
	if record.UserID != wantUserID {
		t.Fatalf("usage user=%d, want %d", record.UserID, wantUserID)
	}
}
