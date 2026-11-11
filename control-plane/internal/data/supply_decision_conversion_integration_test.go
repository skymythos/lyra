//go:build integration

package data

import (
	"context"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

func TestDecisionTextConversionUsesActualOfferAndFrozenPricing(t *testing.T) {
	for _, tc := range []struct {
		entry, upstream            string
		purchaseHold, employeeHold string
	}{
		{"typesafe_systemone", "openai_decisions", "0.003", "0.004"},
		{"openai_decisions", "typesafe_systemone", "0.001", "0.002"},
	} {
		t.Run(tc.entry+"-to-"+tc.upstream, func(t *testing.T) {
			db, port := newGatewaySupplyCostIntegrationDB(t)
			applyDecisionMigration(t, db)
			repo := port.(*supplyRepo)
			ctx := context.Background()
			model, _ := decisionSupplyFixture(t, repo, supplyProtocolFamily(tc.entry), tc.entry, "decision-conversion", 1000)
			provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: "conversion-upstream", Slug: "conversion-upstream", Protocol: supplyProtocolFamily(tc.upstream), BaseURL: "https://example.com", APIKey: "secret", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			one, _ := money.ParseDecimal("1")
			three, _ := money.ParseDecimal("3")
			zero := money.ZeroDecimal()
			if _, err := repo.CreditProvider(ctx, provider.ID, one, "credit-conversion-upstream"); err != nil {
				t.Fatal(err)
			}
			limit := int64(1000)
			offer := biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: "upstream-converted", Protocols: []string{tc.upstream}, InputPrice: one,
				OutputPrice: zero, CachedInputPrice: zero, Weight: 10, MaxInputTokens: 128000, MaxOutputTokens: 100, MaxBillableInputTokens: &limit, Enabled: true}
			if tc.upstream == "openai_decisions" {
				offer.CacheWritePrice = &three
			}
			convertedOffer, err := repo.UpsertOffer(ctx, offer)
			if err != nil {
				t.Fatal(err)
			}
			in := decisionReserveInput(model.Slug, tc.entry)
			in.CandidateProtocols = []string{tc.entry, tc.upstream}
			in.ConversionContract = biz.SupplyConversionDecisionTextV1
			in.CacheWriteTTL = "30m"
			reservation, err := repo.Reserve(ctx, in)
			if err != nil || reservation.OfferID != convertedOffer.ID || reservation.EntryProtocol != tc.entry || reservation.UpstreamProtocol != tc.upstream ||
				reservation.Protocol != supplyProtocolFamily(tc.upstream) || reservation.MaxInputTokens != 1000 || reservation.MaxOutputTokens != 0 {
				t.Fatalf("converted reserve=%+v err=%v", reservation, err)
			}
			var row SupplyReservation
			if err := db.Where("id=?", reservation.ReservationID).Take(&row).Error; err != nil || row.ReservedAmount.String() != tc.purchaseHold || row.EmployeeReservedAmount.String() != tc.employeeHold ||
				(row.CacheWritePrice != nil) != (tc.upstream == "openai_decisions") {
				t.Fatalf("actual upstream prices not frozen: row=%+v err=%v", row, err)
			}
			if got := reservationHasDecisionsWriteContract(&row); got != (tc.upstream == "openai_decisions") {
				t.Fatalf("write contract follows entry rather than upstream: %v", got)
			}
			if err := db.Model(&SupplyModelOffer{}).Where("id=?", convertedOffer.ID).Update("protocols", supplyJSON([]string{tc.entry})).Error; err != nil {
				t.Fatal(err)
			}
			if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err == nil || apierr.From(err).Code != apierr.Conflict {
				t.Fatalf("claim accepted offer without frozen upstream: %v", err)
			}
			if err := db.Model(&SupplyModelOffer{}).Where("id=?", convertedOffer.ID).Update("protocols", supplyJSON([]string{tc.upstream})).Error; err != nil {
				t.Fatal(err)
			}
			if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
				t.Fatalf("claim converted route: %v", err)
			}
			replayed, err := repo.Reserve(ctx, in)
			if err != nil || !replayed.Replayed || replayed.UpstreamProtocol != tc.upstream {
				t.Fatalf("converted replay=%+v err=%v", replayed, err)
			}
			in.PreviousReservationID, in.PreviousStatus = reservation.ReservationID, 503
			if _, err := repo.Reserve(ctx, in); err == nil || apierr.From(err).Code != apierr.ValidationFailed {
				t.Fatalf("decision conversion retry admitted: %v", err)
			}
			raw := biz.GatewayRawReport{SchemaVersion: 3, APIKeyID: 12, RequestID: in.RequestID, SupplyReservationID: reservation.ReservationID,
				UpstreamRequestID: "provider-converted-id", Model: model.Slug, Family: supplyProtocolFamily(tc.upstream), Status: "success", DeliveryStatus: "completed",
				Usage:         map[string]any{"input_tokens": float64(1000), "output_tokens": float64(0)},
				ProviderUsage: []byte(`{"input_tokens":1000,"output_tokens":0}`), Ts: time.Now().UTC()}
			wantPurchase, wantEmployee := "0.001", "0.002"
			if tc.upstream == "openai_decisions" {
				raw.Usage = map[string]any{"input_tokens": float64(1000), "output_tokens": float64(0), "total_tokens": float64(1000), "output_tokens_details": map[string]any{"reasoning_tokens": float64(0)},
					"input_tokens_details": map[string]any{"cached_tokens": float64(0), "cache_write_tokens": float64(300)}}
				raw.ProviderUsage = []byte(`{"input_tokens":1000,"output_tokens":0,"total_tokens":1000,"output_tokens_details":{"reasoning_tokens":0},"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":300}}`)
				wantPurchase, wantEmployee = "0.0016", "0.0026"
			}
			for range 2 {
				result, err := reviewUsecase(db).ProcessUsage(ctx, raw)
				if err != nil || !result.Settled || !sameUsageAmount(result.OriginalCostUSD, wantPurchase) || !sameUsageAmount(result.CostUSD, wantEmployee) {
					t.Fatalf("converted provider usage result=%+v err=%v", result, err)
				}
			}
			if err := db.Where("id=?", reservation.ReservationID).Take(&row).Error; err != nil || row.Status != "settled" ||
				row.SettledAmount == nil || row.SettledAmount.String() != wantPurchase || row.EmployeeSettledAmount == nil || row.EmployeeSettledAmount.String() != wantEmployee {
				t.Fatalf("converted settlement used entry prices: row=%+v err=%v", row, err)
			}
			var count int64
			if err := db.Model(&SupplyLedger{}).Where("reservation_id=? AND kind='settle'", reservation.ReservationID).Count(&count).Error; err != nil || count != 1 {
				t.Fatalf("converted replay duplicated settlement=%d err=%v", count, err)
			}
		})
	}
}

func TestDecisionTextNativeOpenAIWriteSettlement(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	applyDecisionMigration(t, db)
	repo := port.(*supplyRepo)
	model, _ := decisionSupplyFixture(t, repo, "openai", "openai_decisions", "decision-native-with-conversion", 1000)
	in := decisionReserveInput(model.Slug, "openai_decisions")
	in.CandidateProtocols = []string{"openai_decisions", "typesafe_systemone"}
	in.ConversionContract = biz.SupplyConversionDecisionTextV1
	in.CacheWriteTTL = "30m"
	reservation, err := repo.Reserve(context.Background(), in)
	if err != nil || reservation.UpstreamProtocol != "openai_decisions" {
		t.Fatalf("native reservation=%+v err=%v", reservation, err)
	}
	if err := repo.Claim(context.Background(), biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	raw := biz.GatewayRawReport{SchemaVersion: 3, APIKeyID: 12, RequestID: in.RequestID, SupplyReservationID: reservation.ReservationID,
		UpstreamRequestID: "provider-native-id", Model: model.Slug, Family: "openai", Status: "success", DeliveryStatus: "completed",
		Usage: map[string]any{"input_tokens": float64(1000), "output_tokens": float64(0), "total_tokens": float64(1000), "output_tokens_details": map[string]any{"reasoning_tokens": float64(0)},
			"input_tokens_details": map[string]any{"cached_tokens": float64(100), "cache_write_tokens": float64(300)}},
		ProviderUsage: []byte(`{"input_tokens":1000,"output_tokens":0,"total_tokens":1000,"output_tokens_details":{"reasoning_tokens":0},"input_tokens_details":{"cached_tokens":100,"cache_write_tokens":300}}`), Ts: time.Now().UTC()}
	result, err := reviewUsecase(db).ProcessUsage(context.Background(), raw)
	if err != nil || !result.Settled || !sameUsageAmount(result.OriginalCostUSD, "0.00155") || !sameUsageAmount(result.CostUSD, "0.0025") {
		t.Fatalf("native decision with conversion contract=%+v err=%v", result, err)
	}
}
