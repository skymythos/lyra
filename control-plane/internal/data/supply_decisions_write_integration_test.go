//go:build integration

package data

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func TestDecisionsCacheWritePostgresSettlement(t *testing.T) {
	for _, tc := range []struct {
		name, purchase, retail, wantPurchase, wantRetail string
	}{
		{"separate purchase and retail", "3", "0", "0.0012", "0.0009"},
		{"free purchase and paid retail", "0", "3", "0.0009", "0.0012"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, repo := newGatewaySupplyCostIntegrationDB(t)
			requestID := uuid.NewString()
			reservation := reserveGatewaySupplyUsage(t, context.Background(), repo, 12, requestID)
			setDecisionsWriteFixture(t, db, reservation.ReservationID, tc.purchase, tc.retail)
			report := gatewaySupplyReport(reservation.ReservationID, requestID, 12)
			report.InputTokens, report.CachedTokens, report.CacheWriteTokens = 700, 200, 100
			report.ProviderUsage = []byte(`{"input_tokens":1000,"input_tokens_details":{"cached_tokens":200,"cache_write_tokens":100}}`)
			report.OutputTokens, report.ReasoningTokens = 50, 0
			report.CacheWrite5mTokens, report.CacheWrite1hTokens = 0, 0
			// The accepted reservation snapshot, not a later catalog edit, prices usage.
			if err := db.Exec("UPDATE supply_model_offers SET cache_write_price=999").Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Exec("UPDATE supply_models SET employee_cache_write_price=999").Error; err != nil {
				t.Fatal(err)
			}
			settleGatewaySupplyUsage(t, db, report)
			if report.OriginalCostUSD != tc.wantPurchase || report.CostUSD != tc.wantRetail {
				t.Fatalf("purchase=%s retail=%s", report.OriginalCostUSD, report.CostUSD)
			}
			var row UsageRecord
			if err := db.Where("request_id=?", requestID).Take(&row).Error; err != nil {
				t.Fatal(err)
			}
			if !row.Settled || row.CacheWriteTokens != 100 || row.CachedTokens != 200 || row.InputTokens != 700 {
				t.Fatalf("usage record lost disjoint cache facts: %+v", row)
			}
			settleGatewaySupplyUsage(t, db, report)
			var usageCount, settleCount int64
			if err := db.Model(&UsageRecord{}).Where("request_id=?", requestID).Count(&usageCount).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&SupplyLedger{}).Where("reservation_id=? AND kind='settle'", reservation.ReservationID).Count(&settleCount).Error; err != nil {
				t.Fatal(err)
			}
			if usageCount != 1 || settleCount != 1 {
				t.Fatalf("replay duplicated usage=%d ledger=%d", usageCount, settleCount)
			}
			conflict := *report
			conflict.CacheWriteTokens++
			if err := settleGatewaySupplyUsageResult(db, &conflict); err == nil {
				t.Fatal("changed cache-write usage replay was accepted")
			}
		})
	}
}

func TestDecisionsCacheWritePostgresRejectsUnknownOrForeignContract(t *testing.T) {
	for _, tc := range []struct {
		name, purchase, retail string
		foreign                bool
	}{
		{"unknown purchase", "", "3", false},
		{"unknown retail", "3", "", false},
		{"Responses has no Decisions 30m contract", "3", "3", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, repo := newGatewaySupplyCostIntegrationDB(t)
			requestID := uuid.NewString()
			reservation := reserveGatewaySupplyUsage(t, context.Background(), repo, 12, requestID)
			setDecisionsWriteFixture(t, db, reservation.ReservationID, tc.purchase, tc.retail)
			if tc.foreign {
				if err := db.Model(&SupplyReservation{}).Where("id=?", reservation.ReservationID).Update("upstream_protocol", "openai_responses").Error; err != nil {
					t.Fatal(err)
				}
			}
			report := gatewaySupplyReport(reservation.ReservationID, requestID, 12)
			report.CacheWrite5mTokens, report.CacheWrite1hTokens = 0, 0
			report.CacheWriteTokens = 100
			report.ProviderUsage = []byte(`{"input_tokens":1000,"input_tokens_details":{"cached_tokens":200,"cache_write_tokens":100}}`)
			if err := settleGatewaySupplyUsageResult(db, report); err == nil {
				t.Fatal("unpriced or foreign cache-write usage was settled")
			}
			var usageCount int64
			if err := db.Model(&UsageRecord{}).Where("request_id=?", requestID).Count(&usageCount).Error; err != nil {
				t.Fatal(err)
			}
			if usageCount != 0 {
				t.Fatal("rejected usage was persisted")
			}
			var row SupplyReservation
			if err := db.Where("id=?", reservation.ReservationID).Take(&row).Error; err != nil {
				t.Fatal(err)
			}
			if row.Status != "reserved" {
				t.Fatalf("rejected settlement changed reservation to %q", row.Status)
			}
		})
	}
}

func setDecisionsWriteFixture(t *testing.T, db *gorm.DB, id, purchase, retail string) {
	t.Helper()
	price := func(s string) *money.Decimal {
		if s == "" {
			return nil
		}
		value, err := money.ParseDecimal(s)
		if err != nil {
			t.Fatal(err)
		}
		return &value
	}
	contract, err := json.Marshal(supplyV2Contract{Candidates: []string{"openai_decisions"}, CacheWriteTTL: "30m"})
	if err != nil {
		t.Fatal(err)
	}
	updates := map[string]any{
		"contract_version": 2, "entry_protocol": "openai_decisions", "upstream_protocol": "openai_decisions",
		"candidate_protocols": []byte(`["openai_decisions"]`), "request_contract": contract,
		"target_base_url": "https://example.com", "target_credential_digest": "fixture",
		"cache_write_price": price(purchase), "employee_cache_write_price": price(retail),
	}
	if err := db.Model(&SupplyReservation{}).Where("id=?", id).Updates(updates).Error; err != nil {
		t.Fatal(err)
	}
}
