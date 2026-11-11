//go:build integration

package data

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/gorm"
)

type supplyUsageKeyLookup struct{}

func (supplyUsageKeyLookup) LookupByID(_ context.Context, id int64) (*biz.APIKey, error) {
	return &biz.APIKey{ID: id, UserID: 1}, nil
}

func supplyUsageFixture(t *testing.T, version int) (*gorm.DB, *biz.GatewayUsecase, biz.GatewayRawReport, *biz.SupplyReservation) {
	t.Helper()
	entry, path := "anthropic_messages", "/v1/messages"
	if version == 2 {
		entry, path = "openai_responses", "/v1/responses"
	}
	db, repo, in, _, _ := conversionFixture(t, entry, conversionOfferSpec{protocols: []string{"anthropic_messages"}, weight: 1})
	in.ContractVersion = version
	if version == 2 {
		in.CandidateProtocols = []string{entry, "anthropic_messages"}
	} else {
		in.ConversionContract = ""
	}
	reservation, err := repo.Reserve(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Claim(context.Background(), biz.SupplyClaimInput{APIKeyID: in.APIKeyID, RequestID: in.RequestID,
		ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	logger := log.NewStdLogger(io.Discard)
	usageRepo := NewGatewayRepo(&Data{primary: db, analytics: db}, nil, logger)
	uc := biz.NewGatewayUsecase(usageRepo, supplyUsageKeyLookup{}, nil, logger)
	usage := map[string]any{"input_tokens": json.Number("50"), "output_tokens": json.Number("10"), "cache_read_input_tokens": json.Number("20")}
	rawUsage, err := json.Marshal(usage)
	if err != nil {
		t.Fatal(err)
	}
	raw := biz.GatewayRawReport{SchemaVersion: 3, APIKeyID: in.APIKeyID, RequestID: in.RequestID,
		SupplyReservationID: reservation.ReservationID, UpstreamRequestID: "fixture-provider-id", Model: in.Model,
		Family: "anthropic", RequestPath: path, Status: "success", DeliveryStatus: "completed",
		Usage: usage, ProviderUsage: rawUsage, Ts: time.Now().UTC()}
	return db, uc, raw, reservation
}

func TestGatewaySupplyNativeFamilyMismatchFailsBeforeSettlement(t *testing.T) {
	for _, version := range []int{1, 2} {
		t.Run(fmt.Sprintf("reservation-v%d", version), func(t *testing.T) {
			db, uc, raw, reservation := supplyUsageFixture(t, version)
			var before SupplyProvider
			if err := db.Where("id=?", reservation.ProviderID).Take(&before).Error; err != nil {
				t.Fatal(err)
			}
			wrong := raw
			wrong.Family = "openai"
			unpriced, err := uc.ProcessUsage(context.Background(), wrong)
			if err != nil || unpriced.Settled {
				t.Fatalf("mismatched family was not retained for review: %+v, %v", unpriced, err)
			}
			var after SupplyProvider
			if err := db.Where("id=?", reservation.ProviderID).Take(&after).Error; err != nil || before.AvailableBalance.Cmp(after.AvailableBalance) != 0 {
				t.Fatalf("family mismatch changed supplier balance: %v", err)
			}
			var row SupplyReservation
			if err := db.Where("id=?", reservation.ReservationID).Take(&row).Error; err != nil || row.Status != "unknown" || row.DispatchStatus != "dispatched" {
				t.Fatalf("family mismatch changed reservation: %+v, %v", row, err)
			}
			var recorded int64
			if err := db.Table("usage_records").Where("request_id=? AND settled=false", raw.RequestID).Count(&recorded).Error; err != nil || recorded != 1 {
				t.Fatalf("family mismatch did not retain pending usage: %d, %v", recorded, err)
			}
			var reviewCount int64
			if err := db.Model(&supplyUsageReviewFact{}).Where("reservation_id=? AND reason=?", reservation.ReservationID, "supply_usage_family_mismatch").Count(&reviewCount).Error; err != nil || reviewCount != 1 {
				t.Fatalf("family mismatch review facts=%d err=%v", reviewCount, err)
			}
			var held int64
			if err := db.Table("spend_budget_reservations").Where("request_id=? AND status='unknown'", raw.RequestID).Count(&held).Error; err != nil || held != 1 {
				t.Fatalf("family mismatch released the employee hold: %d, %v", held, err)
			}
			result, err := uc.ProcessUsage(context.Background(), raw)
			if err != nil || !result.Settled || !sameUsageAmount(result.OriginalCostUSD, "0.00008") || !sameUsageAmount(result.CostUSD, "0.00033") {
				t.Fatalf("corrected native report did not use frozen quotes: %+v, %v", result, err)
			}
			assertNativeSupplyUsage(t, db, raw, true)
		})
	}
}

func TestGatewaySupplyNativeUsageSettlesDespiteUpstreamOrDeliveryError(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   string
		delivery string
		ok       bool
	}{
		{"provider rejection with verified usage", "http_429", "completed", false},
		{"client conversion failure after native success", "success", "interrupted", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, uc, raw, reservation := supplyUsageFixture(t, 2)
			raw.Status, raw.DeliveryStatus = tc.status, tc.delivery
			for range 2 {
				result, err := uc.ProcessUsage(context.Background(), raw)
				if err != nil || !result.Settled || !sameUsageAmount(result.OriginalCostUSD, "0.00008") || !sameUsageAmount(result.CostUSD, "0.00033") {
					t.Fatalf("verified usage was discarded because delivery failed: %+v, %v", result, err)
				}
			}
			assertNativeSupplyUsage(t, db, raw, tc.ok)
			var ledgerCount int64
			if err := db.Model(&SupplyLedger{}).Where("reservation_id=? AND kind='settle'", reservation.ReservationID).Count(&ledgerCount).Error; err != nil || ledgerCount != 1 {
				t.Fatalf("replay duplicated the native charge: %d, %v", ledgerCount, err)
			}
		})
	}
}

func assertNativeSupplyUsage(t *testing.T, db *gorm.DB, raw biz.GatewayRawReport, ok bool) {
	t.Helper()
	var usage UsageRecord
	if err := db.Table("usage_records").Where("request_id=?", raw.RequestID).Take(&usage).Error; err != nil {
		t.Fatal(err)
	}
	if !usage.Settled || usage.OK != ok || usage.Family != "anthropic" || usage.InputTokens != 50 || usage.CachedTokens != 20 ||
		usage.OutputTokens != 10 || usage.RequestPath == nil || *usage.RequestPath != raw.RequestPath ||
		!sameJSONValue(usage.ProviderUsage, raw.ProviderUsage) {
		t.Fatalf("native usage or client entry attribution changed: %+v", usage)
	}
}

func TestGatewaySupplyEmptyLegacyFailureUsesFrozenFamily(t *testing.T) {
	for _, version := range []int{1, 2} {
		for _, delivery := range []string{"completed", "unknown"} {
			t.Run(fmt.Sprintf("v%d-%s", version, delivery), func(t *testing.T) {
				db, uc, raw, reservation := supplyUsageFixture(t, version)
				confirmed := raw
				raw.Family, raw.Status, raw.DeliveryStatus, raw.UpstreamRequestID = "openai", "upstream_error", delivery, ""
				raw.Usage, raw.ProviderUsage = nil, nil
				result, err := uc.ProcessUsage(context.Background(), raw)
				if err != nil || result.Settled != (delivery == "completed") {
					t.Fatalf("legacy empty failure: %+v, %v", result, err)
				}
				var row SupplyReservation
				if err := db.Where("id=?", reservation.ReservationID).Take(&row).Error; err != nil {
					t.Fatal(err)
				}
				want := "released"
				if delivery == "unknown" {
					want = "unknown"
				}
				if row.Status != want {
					t.Fatalf("reservation=%s want=%s", row.Status, want)
				}
				var usage UsageRecord
				if err := db.Table("usage_records").Where("request_id=?", raw.RequestID).Take(&usage).Error; err != nil || usage.Family != "anthropic" || usage.Vendor != "anthropic" {
					t.Fatalf("empty usage did not inherit frozen attribution: %+v, %v", usage, err)
				}
				if delivery == "unknown" {
					result, err = uc.ProcessUsage(context.Background(), confirmed)
					if err != nil || !result.Settled || !sameUsageAmount(result.CostUSD, "0.00033") {
						t.Fatalf("native confirmation lost legacy attribution: %+v, %v", result, err)
					}
				}
			})
		}
	}
}
