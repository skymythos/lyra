//go:build integration

package data

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func flatPrice(t *testing.T, raw string) money.Decimal {
	t.Helper()
	price, err := money.ParseDecimal(raw)
	if err != nil {
		t.Fatal(err)
	}
	return price
}

func flatFixture(t *testing.T, retailFlat, purchaseFlat *money.Decimal, pricingContract string) (*gorm.DB, *supplyRepo, biz.SupplyReserveInput, *biz.SupplyModel, *biz.SupplyOffer) {
	t.Helper()
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	input, output, cached := flatPrice(t, "1"), flatPrice(t, "2"), flatPrice(t, "0.5")
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "flat-model", DisplayName: "Flat model", EmployeeInputPrice: &input, EmployeeOutputPrice: &output, EmployeeCachedInputPrice: &cached,
		EmployeeCacheWriteFlatPrice: retailFlat, ExposedProtocols: []string{"openai_responses"}, ExposedProtocolsSet: true})
	if err != nil {
		t.Fatal(err)
	}
	provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: "Flat supplier", Slug: "flat-supplier", BaseURLs: map[string]string{"openai": "https://example.com"}, APIKey: "fixture-only", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	credit := flatPrice(t, "1")
	if _, err := repo.CreditProvider(ctx, provider.ID, credit, "flat-credit"); err != nil {
		t.Fatal(err)
	}
	offer, err := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: "flat-upstream", Protocols: []string{"openai_chat_completions"}, InputPrice: input, OutputPrice: output, CachedInputPrice: cached,
		CacheWriteFlatPrice: purchaseFlat, CacheWritePricingContract: pricingContract, CacheWritePricingContractSet: true, Weight: 10, MaxInputTokens: 1000, MaxOutputTokens: 100, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	bound := int64(1000)
	in := biz.SupplyReserveInput{ContractVersion: 2, APIKeyID: 12, RequestID: uuid.NewString(), Model: model.Slug, Protocol: "openai_responses", CandidateProtocols: []string{"openai_responses", "openai_chat_completions"}, ConversionContract: biz.SupplyConversionTextV1, InputBound: &bound}
	return db, repo, in, model, offer
}

func TestFlatCacheWriteFrozenConversionAndMixedUsagePostgres(t *testing.T) {
	purchase, retail := flatPrice(t, "3"), flatPrice(t, "4")
	db, repo, in, model, offer := flatFixture(t, &retail, &purchase, "flat_total_v1")
	ctx := context.Background()
	reservation, err := repo.Reserve(ctx, in)
	if err != nil || reservation.UpstreamProtocol != "openai_chat_completions" {
		t.Fatalf("converted reserve=%+v %v", reservation, err)
	}
	var frozen SupplyReservation
	if err := db.Where("id=?", reservation.ReservationID).Take(&frozen).Error; err != nil {
		t.Fatal(err)
	}
	if frozen.CacheWritePricingContract != "flat_total_v1" || frozen.CacheWriteFlatPrice == nil || frozen.CacheWriteFlatPrice.String() != "3" || frozen.EmployeeCacheWriteFlatPrice == nil || frozen.EmployeeCacheWriteFlatPrice.String() != "4" ||
		frozen.ReservedAmount.String() != "0.0032" || frozen.EmployeeReservedAmount.String() != "0.0042" {
		t.Fatalf("flat snapshot/holds=%+v", frozen)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE supply_model_offers SET cache_write_flat_price=99 WHERE id=?", offer.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE supply_models SET employee_cache_write_flat_price=NULL WHERE id=?", model.ID).Error; err != nil {
		t.Fatal(err)
	}
	usage := biz.SupplySettleInput{ReservationID: reservation.ReservationID, RequestID: in.RequestID, InputTokens: 700, CachedInputTokens: 200, CacheWriteTokens: 100, OutputTokens: 50, Outcome: biz.SupplyOutcomeSucceeded}
	if err := repo.Settle(ctx, usage); err != nil {
		t.Fatal(err)
	}
	if err := repo.Settle(ctx, usage); err != nil {
		t.Fatalf("idempotent settle: %v", err)
	}
	if err := db.Where("id=?", reservation.ReservationID).Take(&frozen).Error; err != nil || frozen.SettledAmount == nil || frozen.SettledAmount.String() != "0.0012" || frozen.EmployeeSettledAmount == nil || frozen.EmployeeSettledAmount.String() != "0.0013" {
		t.Fatalf("mixed settlement=%+v %v", frozen, err)
	}
	var count int64
	if err := db.Model(&SupplyLedger{}).Where("reservation_id=? AND kind='settle'", reservation.ReservationID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("settle ledgers=%d %v", count, err)
	}
}

func TestFlatCacheWriteNativeTotalTokensReviewAndCompatibilityPostgres(t *testing.T) {
	for _, tc := range []struct {
		name, usage string
		invalid     bool
	}{
		{"matching total", `{"prompt_tokens":1000,"completion_tokens":100,"total_tokens":1100,"prompt_tokens_details":{"cached_tokens":200,"cache_write_tokens":100}}`, false},
		{"mismatched total", `{"prompt_tokens":1000,"completion_tokens":100,"total_tokens":1101,"prompt_tokens_details":{"cached_tokens":200,"cache_write_tokens":100}}`, true},
		{"legacy absent total", `{"prompt_tokens":1000,"completion_tokens":100,"prompt_tokens_details":{"cached_tokens":200,"cache_write_tokens":100}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			purchase, retail := flatPrice(t, "3"), flatPrice(t, "4")
			db, repo, in, _, _ := flatFixture(t, &retail, &purchase, "flat_total_v1")
			ctx := context.Background()
			reservation, err := repo.Reserve(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
				t.Fatal(err)
			}
			before := reviewFinancialState(t, db, reservation.ReservationID)
			raw := reviewRawReport(t, reservation.ReservationID, in.RequestID, tc.usage)
			raw.Model = in.Model
			uc := reviewUsecase(db)
			for range 2 {
				result, err := uc.ProcessUsage(ctx, raw)
				if err != nil || result.Settled != !tc.invalid {
					t.Fatalf("native total result=%+v %v", result, err)
				}
			}
			state := reviewFinancialState(t, db, reservation.ReservationID)
			if tc.invalid {
				if state.status != "unknown" || state.budgetStatus != "unknown" || state.providerBalance != before.providerBalance || state.unknownLedgers != 1 || state.settleLedgers != 0 || state.unresolvedFacts != 1 {
					t.Fatalf("mismatched total changed holds: before=%+v after=%+v", before, state)
				}
				corrected := reviewRawReport(t, reservation.ReservationID, in.RequestID, `{"prompt_tokens":1000,"completion_tokens":100,"total_tokens":1100,"prompt_tokens_details":{"cached_tokens":200,"cache_write_tokens":100}}`)
				corrected.Model = in.Model
				for range 2 {
					result, err := uc.ProcessUsage(ctx, corrected)
					if err != nil || !result.Settled {
						t.Fatalf("trusted correction failed: %+v %v", result, err)
					}
				}
				state = reviewFinancialState(t, db, reservation.ReservationID)
			}
			if state.status != "settled" || state.budgetStatus != "settled" || state.settleLedgers != 1 {
				t.Fatalf("valid native total not settled exactly once: %+v", state)
			}
		})
	}
}

func TestFlatCacheWriteReviewAuditPreservesAllowedNullsPostgres(t *testing.T) {
	for _, tc := range []struct {
		name, raw   string
		nullPath    []string
		missingPath []string
	}{
		{"total null", `{"prompt_tokens":1000,"completion_tokens":100,"total_tokens":null,"account_id":"private","private":null}`, []string{"total_tokens"}, []string{"input_tokens"}},
		{"input null", `{"prompt_tokens":null,"completion_tokens":100,"input_tokens_details":{"cached_tokens":20},"account_id":"private","private":null}`, []string{"prompt_tokens"}, []string{"total_tokens"}},
		{"cache null", `{"prompt_tokens":1000,"completion_tokens":100,"prompt_tokens_details":{"cached_tokens":null,"cache_write_tokens":null},"account_id":"private","private":null}`, []string{"prompt_tokens_details", "cached_tokens"}, []string{"total_tokens"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			purchase, retail := flatPrice(t, "3"), flatPrice(t, "4")
			db, repo, in, _, _ := flatFixture(t, &retail, &purchase, "flat_total_v1")
			ctx := context.Background()
			reservation, err := repo.Reserve(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
				t.Fatal(err)
			}
			before := reviewFinancialState(t, db, reservation.ReservationID)
			raw := reviewRawReport(t, reservation.ReservationID, in.RequestID, tc.raw)
			raw.Model = in.Model
			uc := reviewUsecase(db)
			for range 2 {
				result, err := uc.ProcessUsage(ctx, raw)
				if err != nil || result.Settled {
					t.Fatalf("null report settled: %+v %v", result, err)
				}
			}
			state := reviewFinancialState(t, db, reservation.ReservationID)
			if state.status != "unknown" || state.budgetStatus != "unknown" || state.providerBalance != before.providerBalance || state.unresolvedFacts != 1 || state.settleLedgers != 0 {
				t.Fatalf("null report changed holds: %+v", state)
			}
			var facts []supplyUsageReviewFact
			if err := db.Where("reservation_id=?", reservation.ReservationID).Find(&facts).Error; err != nil || len(facts) != 1 {
				t.Fatalf("review facts=%d %v", len(facts), err)
			}
			var audit map[string]any
			if err := json.Unmarshal(facts[0].ProviderUsage, &audit); err != nil {
				t.Fatal(err)
			}
			if _, found := audit["private"]; found {
				t.Fatalf("private null leaked: %s", facts[0].ProviderUsage)
			}
			if _, found := audit["account_id"]; found {
				t.Fatalf("account id leaked: %s", facts[0].ProviderUsage)
			}
			lookup := func(path []string) (any, bool) {
				current := any(audit)
				for _, part := range path {
					object, ok := current.(map[string]any)
					if !ok {
						return nil, false
					}
					current, ok = object[part]
					if !ok {
						return nil, false
					}
				}
				return current, true
			}
			if value, found := lookup(tc.nullPath); !found || value != nil {
				t.Fatalf("allowed null lost: %s", facts[0].ProviderUsage)
			}
			if _, found := lookup(tc.missingPath); found {
				t.Fatalf("missing field materialized: %s", facts[0].ProviderUsage)
			}
			corrected := reviewRawReport(t, reservation.ReservationID, in.RequestID, `{"prompt_tokens":1000,"completion_tokens":100,"total_tokens":1100,"prompt_tokens_details":{"cached_tokens":200,"cache_write_tokens":100}}`)
			corrected.Model = in.Model
			for range 2 {
				result, err := uc.ProcessUsage(ctx, corrected)
				if err != nil || !result.Settled {
					t.Fatalf("trusted correction failed: %+v %v", result, err)
				}
			}
			state = reviewFinancialState(t, db, reservation.ReservationID)
			if state.status != "settled" || state.budgetStatus != "settled" || state.settleLedgers != 1 {
				t.Fatalf("correction duplicated or failed: %+v", state)
			}
		})
	}
}

func TestFlatCacheWriteMissingAndZeroPostgres(t *testing.T) {
	for _, tc := range []struct {
		name             string
		retail, purchase *money.Decimal
		contract         string
		wantHold         string
		canSettle        bool
	}{
		{"missing contract", func() *money.Decimal { v := flatPrice(t, "4"); return &v }(), func() *money.Decimal { v := flatPrice(t, "3"); return &v }(), "", "0.0012", false},
		{"zero flat", func() *money.Decimal { v := flatPrice(t, "0"); return &v }(), func() *money.Decimal { v := flatPrice(t, "0"); return &v }(), "flat_total_v1", "0.0012", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, repo, in, _, _ := flatFixture(t, tc.retail, tc.purchase, tc.contract)
			reservation, err := repo.Reserve(context.Background(), in)
			if err != nil {
				t.Fatal(err)
			}
			var row SupplyReservation
			if err := db.Where("id=?", reservation.ReservationID).Take(&row).Error; err != nil || row.EmployeeReservedAmount.String() != tc.wantHold {
				t.Fatalf("hold=%+v %v", row, err)
			}
			if err := repo.Claim(context.Background(), biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
				t.Fatal(err)
			}
			report := reviewRawReport(t, reservation.ReservationID, in.RequestID, `{"prompt_tokens":100,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":20,"cache_write_tokens":30,"cache_write_tokens_details":{"ttl_30m_tokens":10,"ttl_12h_tokens":20}}}`)
			report.Model = in.Model
			result, err := reviewUsecase(db).ProcessUsage(context.Background(), report)
			if err != nil {
				t.Fatal(err)
			}
			var settled SupplyReservation
			if err := db.Where("id=?", reservation.ReservationID).Take(&settled).Error; err != nil {
				t.Fatal(err)
			}
			if tc.canSettle {
				if !result.Settled || settled.Status != "settled" || settled.SettledAmount == nil || settled.SettledAmount.String() != "0.00008" {
					t.Fatalf("zero flat failed: %+v %+v", result, settled)
				}
			} else if result.Settled || settled.Status != "unknown" {
				t.Fatalf("missing quote settled: %+v %+v", result, settled)
			}
		})
	}
}

func TestFlatCacheWriteReservationSnapshotsAreIndependent(t *testing.T) {
	// This guards historical rows even when a live offer later adopts flat pricing.
	purchase, retail := flatPrice(t, "3"), flatPrice(t, "4")
	db, repo, in, _, offer := flatFixture(t, &retail, &purchase, "")
	first, err := repo.Reserve(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&SupplyModelOffer{}).Where("id=?", offer.ID).Updates(map[string]any{"cache_write_pricing_contract": "flat_total_v1", "cache_write_flat_price": purchase}).Error; err != nil {
		t.Fatal(err)
	}
	var row SupplyReservation
	if err := db.Where("id=?", first.ReservationID).Take(&row).Error; err != nil || row.CacheWritePricingContract != "" || reservationHasFlatWriteContract(&row) {
		t.Fatalf("historical quote repriced: %+v %v", row, err)
	}
	contract, _ := json.Marshal(reserveContract(in))
	if !sameJSONValue(row.RequestContract, contract) {
		t.Fatalf("request contract changed: %s", row.RequestContract)
	}
}

func TestFlatCacheWriteRetryKeepsRootRetailQuoteAndAckPostgres(t *testing.T) {
	purchase, retail := flatPrice(t, "3"), flatPrice(t, "4")
	db, repo, in, model, _ := flatFixture(t, &retail, &purchase, "flat_total_v1")
	ctx := context.Background()
	second, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: "second flat", Slug: "second-flat", BaseURLs: map[string]string{"openai": "https://second.example.com"}, APIKey: "fixture-second", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	credit := flatPrice(t, "1")
	if _, err := repo.CreditProvider(ctx, second.ID, credit, "second-credit"); err != nil {
		t.Fatal(err)
	}
	secondPurchase := flatPrice(t, "5")
	if _, err := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: second.ID, UpstreamModel: "second-upstream", Protocols: []string{"openai_chat_completions"}, InputPrice: flatPrice(t, "1"), OutputPrice: flatPrice(t, "2"), CachedInputPrice: flatPrice(t, "0.5"), CacheWriteFlatPrice: &secondPurchase, CacheWritePricingContract: "flat_total_v1", CacheWritePricingContractSet: true, Weight: 5, MaxInputTokens: 1000, MaxOutputTokens: 200, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	root, err := repo.Reserve(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: root.ReservationID, AffinityVersion: root.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	// Live retail edits cannot increase the root spend hold or its unit price.
	if err := db.Exec("UPDATE supply_models SET employee_cache_write_flat_price=NULL WHERE id=?", model.ID).Error; err != nil {
		t.Fatal(err)
	}
	in.PreviousReservationID, in.PreviousStatus = root.ReservationID, 503
	child, err := repo.Reserve(ctx, in)
	if err != nil || child.ProviderID != second.ID || child.Attempt != 2 {
		t.Fatalf("flat retry: %+v %v", child, err)
	}
	replayed, err := repo.Reserve(ctx, in)
	if err != nil || !replayed.Replayed || replayed.ReservationID != child.ReservationID {
		t.Fatalf("flat retry replay: %+v %v", replayed, err)
	}
	var rootRow, childRow SupplyReservation
	if err := db.Where("id=?", root.ReservationID).Take(&rootRow).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("id=?", child.ReservationID).Take(&childRow).Error; err != nil {
		t.Fatal(err)
	}
	if childRow.EmployeeCacheWriteFlatPrice == nil || childRow.EmployeeCacheWriteFlatPrice.String() != "4" || childRow.CacheWriteFlatPrice == nil || childRow.CacheWriteFlatPrice.String() != "5" ||
		childRow.EmployeeReservedAmount.Cmp(rootRow.EmployeeReservedAmount) > 0 || childRow.MaxOutputTokens != rootRow.MaxOutputTokens {
		t.Fatalf("flat retry widened root quote: root=%+v child=%+v", rootRow, childRow)
	}
	// A failed acknowledgement of the released first attempt must release the prepared retry.
	if err := repo.Settle(ctx, biz.SupplySettleInput{ReservationID: root.ReservationID, RequestID: in.RequestID, Outcome: biz.SupplyOutcomeFailed}); err != nil {
		t.Fatal(err)
	}
	if err := db.Where("id=?", child.ReservationID).Take(&childRow).Error; err != nil || childRow.Status != "released" {
		t.Fatalf("prepared retry was not released: %+v %v", childRow, err)
	}
}

func TestFlatCacheWriteRetryRejectsIncompleteFrozenRootPostgres(t *testing.T) {
	purchase, retail := flatPrice(t, "3"), flatPrice(t, "4")
	db, repo, in, model, _ := flatFixture(t, &retail, &purchase, "flat_total_v1")
	ctx := context.Background()
	second, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: "retry root guard", Slug: "retry-root-guard", BaseURLs: map[string]string{"openai": "https://second.example.com"}, APIKey: "fixture", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	credit := flatPrice(t, "1")
	if _, err := repo.CreditProvider(ctx, second.ID, credit, "retry-root-guard-credit"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: second.ID, UpstreamModel: "second", Protocols: []string{"openai_chat_completions"}, InputPrice: flatPrice(t, "1"), OutputPrice: flatPrice(t, "2"), CachedInputPrice: flatPrice(t, "0.5"), CacheWriteFlatPrice: &purchase, CacheWritePricingContract: "flat_total_v1", CacheWritePricingContractSet: true, Weight: 1, MaxInputTokens: 1000, MaxOutputTokens: 100, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	root, err := repo.Reserve(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: root.ReservationID, AffinityVersion: root.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE supply_reservations SET employee_cache_write_flat_price=NULL WHERE id=?", root.ReservationID).Error; err != nil {
		t.Fatal(err)
	}
	in.PreviousReservationID, in.PreviousStatus = root.ReservationID, 503
	if _, err := repo.Reserve(ctx, in); apierr.From(err).Code != apierr.ModelNotAvailable {
		t.Fatalf("incomplete root quote retried: %v", err)
	}
	var count int64
	if err := db.Model(&SupplyReservation{}).Where("request_id=?", in.RequestID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("incomplete root created %d attempts: %v", count, err)
	}
}

func TestFlatCacheWriteIncompleteConfigurationFailsClosedPostgres(t *testing.T) {
	purchase, retail := flatPrice(t, "3"), flatPrice(t, "4")
	for _, tc := range []struct {
		name    string
		corrupt func(*gorm.DB, *biz.SupplyModel, *biz.SupplyOffer) error
	}{
		{"missing retail with high purchase", func(db *gorm.DB, model *biz.SupplyModel, offer *biz.SupplyOffer) error {
			if err := db.Exec("UPDATE supply_models SET employee_cache_write_flat_price=NULL WHERE id=?", model.ID).Error; err != nil {
				return err
			}
			return db.Exec("UPDATE supply_model_offers SET cache_write_flat_price=1000 WHERE id=?", offer.ID).Error
		}},
		{"missing purchase with high retail", func(db *gorm.DB, model *biz.SupplyModel, offer *biz.SupplyOffer) error {
			if err := db.Exec("UPDATE supply_models SET employee_cache_write_flat_price=1000 WHERE id=?", model.ID).Error; err != nil {
				return err
			}
			return db.Exec("UPDATE supply_model_offers SET cache_write_flat_price=NULL WHERE id=?", offer.ID).Error
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, repo, in, model, offer := flatFixture(t, &retail, &purchase, "flat_total_v1")
			if err := tc.corrupt(db, model, offer); err != nil {
				t.Fatal(err)
			}
			var before SupplyProvider
			if err := db.Where("id=?", offer.ProviderID).Take(&before).Error; err != nil {
				t.Fatal(err)
			}
			// Concurrent attempts must all reject the historical incomplete quote.
			var wg sync.WaitGroup
			failures := make(chan error, 4)
			for range 4 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, err := repo.Reserve(context.Background(), in)
					if apierr.From(err).Code != apierr.ModelNotAvailable {
						failures <- fmt.Errorf("incomplete flat quote admitted or wrong error: %v", err)
					}
				}()
			}
			wg.Wait()
			close(failures)
			for err := range failures {
				t.Fatal(err)
			}
			var after SupplyProvider
			if err := db.Where("id=?", offer.ProviderID).Take(&after).Error; err != nil || after.AvailableBalance.Cmp(before.AvailableBalance) != 0 {
				t.Fatalf("failed reserve consumed supplier credit: %+v %+v %v", before, after, err)
			}
			for _, table := range []string{"supply_reservations", "spend_budget_reservations"} {
				var count int64
				if err := db.Table(table).Count(&count).Error; err != nil || count != 0 {
					t.Fatalf("%s has %d failed-reserve rows: %v", table, count, err)
				}
			}
			var reserveLedgers int64
			if err := db.Model(&SupplyLedger{}).Where("kind='reserve'").Count(&reserveLedgers).Error; err != nil || reserveLedgers != 0 {
				t.Fatalf("failed reserve created %d ledgers: %v", reserveLedgers, err)
			}
		})
	}
}

func TestFlatCacheWriteConfigurationRejectsMissingPricePostgres(t *testing.T) {
	purchase, retail := flatPrice(t, "3"), flatPrice(t, "4")
	_, repo, _, model, offer := flatFixture(t, &retail, &purchase, "flat_total_v1")
	changedOffer := *offer
	changedOffer.CacheWriteFlatPrice = nil
	changedOffer.CacheWriteFlatPriceSet = true
	if _, err := repo.UpsertOffer(context.Background(), changedOffer); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("cleared purchase flat price: %v", err)
	}
	changedModel := *model
	changedModel.EmployeeCacheWriteFlatPrice = nil
	changedModel.EmployeeCacheWriteFlatPriceSet = true
	if _, err := repo.UpsertModel(context.Background(), changedModel); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("cleared retail flat price: %v", err)
	}
	zero := flatPrice(t, "0")
	changedModel.EmployeeCacheWriteFlatPrice = &zero
	if updated, err := repo.UpsertModel(context.Background(), changedModel); err != nil || updated.EmployeeCacheWriteFlatPrice == nil || updated.EmployeeCacheWriteFlatPrice.Sign() != 0 {
		t.Fatalf("explicit zero retail flat price rejected: %+v %v", updated, err)
	}
	// A flat price on a non-Chat offer is dormant and needs no paired rate.
	other, err := repo.UpsertProvider(context.Background(), biz.SupplyProvider{Name: "Responses only", Slug: "responses-only", BaseURLs: map[string]string{"openai": "https://example.com"}, APIKey: "fixture", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.UpsertOffer(context.Background(), biz.SupplyOffer{ModelID: model.ID, ProviderID: other.ID, UpstreamModel: "responses", Protocols: []string{"openai_responses"}, InputPrice: flatPrice(t, "1"), OutputPrice: flatPrice(t, "2"), CachedInputPrice: flatPrice(t, "0"), CacheWritePricingContract: "flat_total_v1", CacheWritePricingContractSet: true, Weight: 1, MaxInputTokens: 100, MaxOutputTokens: 10, Enabled: true}); err != nil {
		t.Fatalf("non-Chat offer unexpectedly required flat price: %v", err)
	}
}
