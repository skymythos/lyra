//go:build integration

package data

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestConvertedDecisionsInvalidNativeUsageRetainsReviewPostgres(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(map[string]any)
	}{
		{"alias conflict", func(u map[string]any) { u["prompt_tokens"] = float64(999) }},
		{"unknown", func(u map[string]any) { u["private_field"] = "secret-not-for-audit" }},
		{"missing details", func(u map[string]any) { delete(u, "input_tokens_details") }},
		{"missing total", func(u map[string]any) { delete(u, "total_tokens") }},
		{"wrong total", func(u map[string]any) { u["total_tokens"] = float64(1) }},
		{"cached overflow", func(u map[string]any) { u["input_tokens_details"].(map[string]any)["cached_tokens"] = float64(101) }},
		{"reasoning overflow", func(u map[string]any) { u["output_tokens_details"].(map[string]any)["reasoning_tokens"] = float64(11) }},
		{"null", func(u map[string]any) { u["input_tokens"] = nil }},
		{"integer overflow", func(u map[string]any) { u["input_tokens"] = float64(2147483648) }},
		{"fraction", func(u map[string]any) { u["input_tokens"] = 100.5 }},
		{"normalized mismatch", func(u map[string]any) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, port := newGatewaySupplyCostIntegrationDB(t)
			applyDecisionMigration(t, db)
			repo := port.(*supplyRepo)
			ctx := context.Background()
			model, _ := decisionSupplyFixture(t, repo, "openai", "openai_decisions", "strict-decision", 1000)
			model.ExposedProtocols = []string{"typesafe_systemone"}
			model.ExposedProtocolsSet = true
			if _, err := repo.UpsertModel(ctx, *model); err != nil {
				t.Fatal(err)
			}
			input := decisionReserveInput(model.Slug, "typesafe_systemone")
			input.CandidateProtocols = []string{"typesafe_systemone", "openai_decisions"}
			input.ConversionContract = biz.SupplyConversionDecisionTextV1
			input.CacheWriteTTL = "30m"
			reservation, err := repo.Reserve(ctx, input)
			if err != nil {
				t.Fatal(err)
			}
			if reservation.UpstreamProtocol != "openai_decisions" {
				t.Fatal("did not select converted upstream")
			}
			if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: input.RequestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
				t.Fatal(err)
			}
			before := reviewFinancialState(t, db, reservation.ReservationID)
			const valid = `{"input_tokens":100,"output_tokens":10,"total_tokens":110,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}`
			var usage map[string]any
			if err := json.Unmarshal([]byte(valid), &usage); err != nil {
				t.Fatal(err)
			}
			tc.edit(usage)
			providerUsage, err := json.Marshal(usage)
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "normalized mismatch" {
				usage["input_tokens"] = float64(50)
			}
			raw := biz.GatewayRawReport{SchemaVersion: 3, APIKeyID: 12, RequestID: input.RequestID, SupplyReservationID: reservation.ReservationID, UpstreamRequestID: "actual-provider-id", Model: model.Slug, Family: "openai", Status: "upstream_error", DeliveryStatus: "unknown", Usage: usage, ProviderUsage: providerUsage, Ts: time.Now().UTC()}
			for range 2 {
				result, err := reviewUsecase(db).ProcessUsage(ctx, raw)
				if err != nil || result.Settled {
					t.Fatalf("review result=%+v err=%v", result, err)
				}
			}
			after := reviewFinancialState(t, db, reservation.ReservationID)
			if after.status != "unknown" || after.budgetStatus != "unknown" || after.providerBalance != before.providerBalance || after.unknownLedgers != 1 || after.settleLedgers != 0 {
				t.Fatalf("holds changed: %+v", after)
			}
			var facts []supplyUsageReviewFact
			if err := db.Where("reservation_id=?", reservation.ReservationID).Find(&facts).Error; err != nil || len(facts) != 1 {
				t.Fatalf("review facts=%d err=%v", len(facts), err)
			}
			if facts[0].Reason != "usage_pricing_unsupported" || bytes.Contains(facts[0].ProviderUsage, []byte("secret-not-for-audit")) {
				t.Fatal("invalid review facts")
			}
			var pending UsageRecord
			if err := db.Where("request_id=?", input.RequestID).Take(&pending).Error; err != nil || pending.Settled || pending.InputTokens != 0 || pending.OutputTokens != 0 {
				t.Fatalf("bad pending usage %+v err=%v", pending, err)
			}
			// Replace the map so removed alias fields cannot survive JSON unmarshalling.
			raw.Usage = map[string]any{}
			if err := json.Unmarshal([]byte(valid), &raw.Usage); err != nil {
				t.Fatal(err)
			}
			raw.ProviderUsage = []byte(valid)
			raw.Status = "success"
			raw.DeliveryStatus = "completed"
			result, err := reviewUsecase(db).ProcessUsage(ctx, raw)
			if err != nil || !result.Settled {
				t.Fatalf("valid confirmation result=%+v err=%v", result, err)
			}
		})
	}
}
