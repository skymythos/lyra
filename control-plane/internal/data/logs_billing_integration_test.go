package data

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestLogsLyraSettlementPostgres(t *testing.T) {
	repo := newGroupedLogsPostgresRepo(t).(*logsRepo)
	db := repo.data.primaryDB()
	ctx := context.Background()
	supply := NewSupplyRepo(repo.data, configcrypt.New(strings.Repeat("11", 32))).(*supplyRepo)
	gateway := NewGatewayRepo(repo.data, nil, log.NewStdLogger(io.Discard))
	provider, err := supply.UpsertProvider(ctx, biz.SupplyProvider{
		Name: "Log billing test supplier", Protocol: "openai", BaseURL: "https://example.com", APIKey: "fixture-only", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := supply.CreditProvider(ctx, provider.ID, *lyraBillingPrice(t, "1"), "logs-credit"); err != nil {
		t.Fatal(err)
	}
	protocol := "openai_responses"
	model, err := supply.UpsertModel(ctx, biz.SupplyModel{
		Slug: "test-billing-model", DisplayName: "Log billing test model",
		ExposedProtocols: []string{protocol}, ExposedProtocolsSet: true,
		EmployeeInputPrice: lyraBillingPrice(t, "1"), EmployeeOutputPrice: lyraBillingPrice(t, "2"), EmployeeCachedInputPrice: lyraBillingPrice(t, "0.5"),
		EmployeeCacheWrite30mPrice: lyraBillingPrice(t, "5"), EmployeeCacheWrite12hPrice: lyraBillingPrice(t, "6"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := supply.UpsertOffer(ctx, biz.SupplyOffer{
		ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: "test-upstream",
		Protocols: []string{protocol}, CacheWritePricingContract: "ttl_split_v1", CacheWritePricingContractSet: true,
		InputPrice: *lyraBillingPrice(t, "2"), OutputPrice: *lyraBillingPrice(t, "4"), CachedInputPrice: *lyraBillingPrice(t, "1"),
		CacheWrite30mPrice: lyraBillingPrice(t, "10"), CacheWrite12hPrice: lyraBillingPrice(t, "12"),
		Weight: 1, MaxInputTokens: 1000, MaxOutputTokens: 1000, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	requestID := uuid.NewString()
	aliceKey, bobKey := int64(1001), int64(2002)
	alice, bob := biz.UserScope{ActorUserID: 101}, biz.UserScope{ActorUserID: 202}
	noLimits := map[string]any{"day_limit_usd_cents": nil, "d7_limit_usd_cents": nil, "d30_limit_usd_cents": nil}
	if err := db.Model(&User{}).Where("id IN ?", []int64{alice.ActorUserID, bob.ActorUserID}).Updates(noLimits).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&APIKey{}).Where("id IN ?", []int64{aliceKey, bobKey}).Updates(noLimits).Error; err != nil {
		t.Fatal(err)
	}
	record := func(key, user int64, executionID, parentID string, ts time.Time, input int) *biz.GatewayReportInput {
		t.Helper()
		bound := int64(1000)
		res, err := supply.Reserve(ctx, biz.SupplyReserveInput{
			APIKeyID: key, RequestID: requestID, Model: model.Slug, Protocol: protocol,
			ContractVersion: 2, CandidateProtocols: []string{protocol}, InputBound: &bound,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := supply.Claim(ctx, biz.SupplyClaimInput{APIKeyID: key, RequestID: requestID, ReservationID: res.ReservationID, AffinityVersion: res.AffinityVersion}); err != nil {
			t.Fatal(err)
		}
		report := &biz.GatewayReportInput{
			APIKeyID: key, UserID: user, RequestID: requestID, SupplyReservationID: res.ReservationID, Ts: ts,
			LyraExecutionID: executionID, LyraParentRequestID: parentID, Model: model.Slug, Family: "openai",
			ReportSchemaVersion: 2, ResourceStatus: "success", DeliveryStatus: "completed", OK: true, InputTokens: input,
			OutputTokens: 50, CachedTokens: 20, ReasoningTokens: 10, CacheWriteTokens: 12, CacheWrite30mTokens: 5, CacheWrite12hTokens: 7,
			ProviderUsage: []byte(`{"input_tokens_details":{"cache_write_tokens":12,"cache_write_tokens_details":{"ttl_30m_tokens":5,"ttl_12h_tokens":7}}}`),
		}
		if err := gateway.ReportUsage(ctx, report); err != nil {
			t.Fatal(err)
		}
		return report
	}
	historical := record(aliceKey, alice.ActorUserID, "execution-alpha", groupedParentAlpha, time.Now().UTC().AddDate(0, -1, 0), 100)
	record(bobKey, bob.ActorUserID, "execution-bob", groupedParentBob, time.Now().UTC(), 30)
	if err := db.Model(&SupplyModel{}).Where("id = ?", model.ID).Update("employee_input_price", "9").Error; err != nil {
		t.Fatal(err)
	}

	read := func(scope biz.UserScope, key *int64) *biz.LogDetail {
		t.Helper()
		detail, err := repo.Detail(ctx, scope, requestID, key)
		if err != nil {
			t.Fatal(err)
		}
		return detail
	}
	otherItems := []lyraBillingItem{
		{"output", 50, "2", "0.0001"}, {"cached_input", 20, "0.5", "0.00001"}, {"reasoning", 10, "2", "0.00002"},
		{"cache_write_30m", 5, "5", "0.000025"}, {"cache_write_12h", 7, "6", "0.000042"},
	}
	aliceItems := append([]lyraBillingItem{{"input", 100, "1", "0.0001"}}, otherItems...)
	detail := read(alice, &aliceKey)
	requireLyraBilling(t, detail.Billing, "0.000297", aliceItems)
	if detail.OriginalCostUSD == nil || !sameUsageAmount(*detail.OriginalCostUSD, "0.000594") {
		t.Fatalf("fixture original charge does not differ from charged price: %+v", detail)
	}
	bobItems := append([]lyraBillingItem{{"input", 30, "1", "0.00003"}}, otherItems...)
	requireLyraBilling(t, read(bob, &bobKey).Billing, "0.000227", bobItems)
	if read(alice, &bobKey) != nil {
		t.Fatal("detail of another user's key was returned")
	}
	var usage UsageRecord
	if err := db.Table(usageRecordsTable).Where("api_key_id = ? AND request_id = ?", aliceKey, requestID).Take(&usage).Error; err != nil {
		t.Fatal(err)
	}
	if len(usage.BillingBreakdown) != 0 {
		t.Fatalf("reading historical usage wrote a billing snapshot: %s", usage.BillingBreakdown)
	}

	var attempt SupplyReservation
	if err := db.Where("id = ?", historical.SupplyReservationID).Take(&attempt).Error; err != nil {
		t.Fatal(err)
	}
	attempt.ID, attempt.Attempt, attempt.Status = uuid.NewString(), 2, "released"
	if err := db.Create(&attempt).Error; err != nil {
		t.Fatal(err)
	}
	requireLyraBilling(t, read(alice, &aliceKey).Billing, "0.000297", aliceItems)
	if err := db.Model(&attempt).Update("status", "settled").Error; err != nil {
		t.Fatal(err)
	}
	if read(alice, &aliceKey).Billing != nil {
		t.Fatal("ambiguous settled attempts produced model billing")
	}
	if err := db.Model(&attempt).Update("status", "released").Error; err != nil {
		t.Fatal(err)
	}
	frozen := db.Model(&SupplyReservation{}).Where("id = ?", historical.SupplyReservationID)
	if err := frozen.Update("status", "unknown").Error; err != nil {
		t.Fatal(err)
	}
	if read(alice, &aliceKey).Billing != nil {
		t.Fatal("unsettled reservation produced model billing")
	}
	if err := frozen.Update("status", "settled").Error; err != nil {
		t.Fatal(err)
	}

	usageRow := db.Table(usageRecordsTable).Where("api_key_id = ? AND request_id = ?", aliceKey, requestID)
	if err := usageRow.Updates(map[string]any{
		"settled": false, "billing_status": "waiting_bill", "tool_billing_status": "settled", "tool_cost_usd": "0.01",
	}).Error; err != nil {
		t.Fatal(err)
	}
	detail = read(alice, &aliceKey)
	if detail.Billing != nil || detail.ToolBilling == nil || detail.ToolBilling.Status != "settled" {
		t.Fatalf("independent tool billing produced model billing: %+v", detail)
	}
	if err := usageRow.Updates(map[string]any{
		"settled": true, "billing_status": "settled", "billing_breakdown": gorm.Expr(`'{"currency":"USD","mode":"saved","items":[]}'::jsonb`),
	}).Error; err != nil {
		t.Fatal(err)
	}
	if billing := read(alice, &aliceKey).Billing; billing == nil || billing.Mode != "saved" {
		t.Fatalf("existing billing snapshot was replaced: %+v", billing)
	}
}
