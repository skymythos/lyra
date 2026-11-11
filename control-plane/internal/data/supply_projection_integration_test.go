//go:build integration

package data

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/data/apikeycache"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

func TestSupplyConversionOnlyProjectionAndMetadata(t *testing.T) {
	for _, edge := range []struct{ entry, upstream string }{
		{"openai_responses", "anthropic_messages"},
		{"openai_responses", "openai_chat_completions"},
		{"anthropic_messages", "openai_chat_completions"},
	} {
		t.Run(edge.entry+"-"+edge.upstream, func(t *testing.T) {
			db, repo, in, _, _ := conversionFixture(t, edge.entry, conversionOfferSpec{protocols: []string{edge.upstream}, weight: 1, maxOutput: 777})
			ctx := context.Background()
			check := func(want []string) {
				t.Helper()
				_, slugs, inventory, err := repo.SupplyProjection(ctx)
				if err != nil || !slices.Equal(inventory[in.Model], want) || len(slugs) != len(inventory) {
					t.Fatalf("slugs=%v inventory=%v want=%v error=%v", slugs, inventory, want, err)
				}
				metadata := map[string]apikeycache.ModelMetadata{}
				writer := &APIKeyCacheWriter{data: &Data{primary: db, analytics: db}}
				if err := writer.supplyModelMetadata(ctx, inventory, metadata); err != nil {
					t.Fatal(err)
				}
				if len(want) > 0 {
					got := metadata[in.Model]
					if got.MaxInputTokens != 1000 || got.MaxOutputTokens != 777 || got.ContextWindow != 1000 || len(got.PricingHeadline) == 0 {
						t.Fatalf("conversion metadata lost native limits/prices: %+v", got)
					}
				} else if len(metadata) != 0 {
					t.Fatalf("hidden model metadata leaked: %+v", metadata)
				}
			}
			check([]string{edge.entry})
			for _, mutation := range []struct{ disable, restore string }{
				{"UPDATE supply_model_offers SET weight=0", "UPDATE supply_model_offers SET weight=1"},
				{"UPDATE supply_model_offers SET enabled=false", "UPDATE supply_model_offers SET enabled=true"},
				{"UPDATE supply_providers SET enabled=false", "UPDATE supply_providers SET enabled=true"},
				{"UPDATE supply_providers SET api_key_encrypted=''", "UPDATE supply_providers SET api_key_encrypted='fixture'"},
				{"UPDATE supply_providers SET available_balance=0", "UPDATE supply_providers SET available_balance=1"},
				{"UPDATE supply_models SET exposed_protocols='[]'", "UPDATE supply_models SET exposed_protocols='[\"" + edge.entry + "\"]'"},
			} {
				if err := db.Exec(mutation.disable).Error; err != nil {
					t.Fatal(err)
				}
				check(nil)
				if err := db.Exec(mutation.restore).Error; err != nil {
					t.Fatal(err)
				}
				check([]string{edge.entry})
			}
			if err := db.Exec("UPDATE supply_models SET exposed_protocols=NULL").Error; err != nil {
				t.Fatal(err)
			}
			check([]string{edge.upstream})
		})
	}
}

func TestDecisionProjectionOptInMatchesConvertibleOfferHealth(t *testing.T) {
	for _, tc := range []struct{ entry, upstream string }{
		{"openai_decisions", "openai_decisions"},
		{"typesafe_systemone", "typesafe_systemone"},
		{"typesafe_systemone", "openai_decisions"},
		{"openai_decisions", "typesafe_systemone"},
	} {
		t.Run(tc.entry+"-"+tc.upstream, func(t *testing.T) {
			db, port := newGatewaySupplyCostIntegrationDB(t)
			applyDecisionMigration(t, db)
			base := port.(*supplyRepo)
			ctx := context.Background()
			model, firstOffer := decisionSupplyFixture(t, base, supplyProtocolFamily(tc.entry), tc.entry, "decision-projection", 1000)
			selectedOffer := firstOffer
			if tc.upstream != tc.entry {
				if err := db.Model(&SupplyModelOffer{}).Where("id=?", firstOffer.ID).Update("weight", 0).Error; err != nil {
					t.Fatal(err)
				}
				provider, err := base.UpsertProvider(ctx, biz.SupplyProvider{Name: "decision-projection-upstream", Slug: "decision-projection-upstream", Protocol: supplyProtocolFamily(tc.upstream), BaseURL: "https://example.com", APIKey: "secret", Enabled: true})
				if err != nil {
					t.Fatal(err)
				}
				one, _ := money.ParseDecimal("1")
				three, _ := money.ParseDecimal("3")
				zero := money.ZeroDecimal()
				if _, err := base.CreditProvider(ctx, provider.ID, one, "decision-projection-credit"); err != nil {
					t.Fatal(err)
				}
				ceiling := int64(1000)
				offer := biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: "conversion", Protocols: []string{tc.upstream}, InputPrice: one,
					OutputPrice: zero, CachedInputPrice: zero, Weight: 10, MaxInputTokens: 128000, MaxOutputTokens: 100, MaxBillableInputTokens: &ceiling, Enabled: true}
				if tc.upstream == "openai_decisions" {
					offer.CacheWritePrice = &three
				}
				selectedOffer, err = base.UpsertOffer(ctx, offer)
				if err != nil {
					t.Fatal(err)
				}
			}
			enabled := NewSupplyRepo(base.data, base.crypt, SupplyRepoOptions{DecisionProjectionEnabled: true}).(*supplyRepo)
			check := func(repo *supplyRepo, want []string) {
				t.Helper()
				_, slugs, inventory, err := repo.SupplyProjection(ctx)
				if err != nil || !slices.Equal(inventory[model.Slug], want) || len(slugs) != len(inventory) {
					t.Fatalf("slugs=%v inventory=%v want=%v error=%v", slugs, inventory, want, err)
				}
				metadata := map[string]apikeycache.ModelMetadata{}
				writer := &APIKeyCacheWriter{data: &Data{primary: db, analytics: db}}
				if err := writer.supplyModelMetadata(ctx, inventory, metadata); err != nil {
					t.Fatal(err)
				}
				if len(want) > 0 {
					if value := metadata[model.Slug]; value.MaxInputTokens != 1000 || value.MaxOutputTokens != 0 || value.ContextWindow != 128000 {
						t.Fatalf("decision metadata limit diverged from frozen ceiling: %+v", value)
					}
					value := metadata[model.Slug]
					var headline map[string]any
					var items []mappedPriceItem
					if err := json.Unmarshal(value.PricingHeadline, &headline); err != nil || headline["cache_write_usd_per_1m"] != float64(4) {
						t.Fatalf("cache-write headline=%s err=%v", value.PricingHeadline, err)
					}
					if err := json.Unmarshal(value.PriceItems, &items); err != nil {
						t.Fatal(err)
					}
					foundWrite := false
					for _, item := range items {
						if item.ID == "cache_write" && item.Price.String() == "4" {
							foundWrite = true
						}
					}
					if !foundWrite {
						t.Fatalf("cache-write price item missing: %s", value.PriceItems)
					}
				} else if len(metadata) != 0 {
					t.Fatalf("hidden decision metadata leaked: %+v", metadata)
				}
			}
			check(base, nil)
			check(enabled, []string{tc.entry})
			var providerRow SupplyProvider
			if err := db.Where("id=?", selectedOffer.ProviderID).Take(&providerRow).Error; err != nil {
				t.Fatal(err)
			}
			for _, mutation := range []struct {
				table, column      string
				id                 int64
				unhealthy, restore any
			}{
				{"supply_providers", "enabled", providerRow.ID, false, true},
				{"supply_providers", "api_key_encrypted", providerRow.ID, "", providerRow.APIKeyEncrypted},
				{"supply_providers", "available_balance", providerRow.ID, 0, 1},
				{"supply_model_offers", "max_billable_input_tokens", selectedOffer.ID, nil, 1000},
				{"supply_model_offers", "output_price", selectedOffer.ID, 1, 0},
				{"supply_models", "employee_output_price", model.ID, 1, 0},
			} {
				if err := db.Table(mutation.table).Where("id=?", mutation.id).Update(mutation.column, mutation.unhealthy).Error; err != nil {
					t.Fatal(err)
				}
				check(enabled, nil)
				if err := db.Table(mutation.table).Where("id=?", mutation.id).Update(mutation.column, mutation.restore).Error; err != nil {
					t.Fatal(err)
				}
				check(enabled, []string{tc.entry})
			}
			if tc.upstream == "openai_decisions" {
				if err := db.Model(&SupplyModelOffer{}).Where("id=?", selectedOffer.ID).Update("cache_write_price", nil).Error; err != nil {
					t.Fatal(err)
				}
				check(enabled, nil)
				if err := db.Model(&SupplyModelOffer{}).Where("id=?", selectedOffer.ID).Update("cache_write_price", 3).Error; err != nil {
					t.Fatal(err)
				}
				check(enabled, []string{tc.entry})
			}
			if err := db.Model(&SupplyModelOffer{}).Where("id=?", selectedOffer.ID).Update("weight", 0).Error; err != nil {
				t.Fatal(err)
			}
			check(enabled, nil)
			if err := db.Model(&SupplyModelOffer{}).Where("id=?", selectedOffer.ID).Update("weight", 10).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&SupplyModel{}).Where("id=?", model.ID).Update("exposed_protocols", []byte(`[]`)).Error; err != nil {
				t.Fatal(err)
			}
			check(enabled, nil)
			if err := db.Model(&SupplyModel{}).Where("id=?", model.ID).Update("exposed_protocols", nil).Error; err != nil {
				t.Fatal(err)
			}
			check(enabled, nil)
		})
	}
}
