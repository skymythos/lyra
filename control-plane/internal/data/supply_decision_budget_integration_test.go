//go:build integration

package data

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func TestDecisionInputNativeOpenAIHoldsAndSettlesFrozenPrices(t *testing.T) {
	if supplyOfferProtocol(supplyJSON(nil), "openai", "openai_decisions") || !supplyOfferProtocol(supplyJSON([]string{"openai_decisions"}), "openai", "openai_decisions") {
		t.Fatal("OpenAI Decisions must be declared by the offer")
	}
	db, port := newGatewaySupplyCostIntegrationDB(t)
	applyDecisionMigration(t, db)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	model, offer := decisionSupplyFixture(t, repo, "openai", "openai_decisions", "decision-openai", 1000)
	if model.ContextWindow != 128000 || offer.MaxInputTokens != 128000 {
		t.Fatal("fixture must distinguish context from billable ceiling")
	}
	in := decisionReserveInput(model.Slug, "openai_decisions")
	in.CacheWriteTTL = "30m"
	legacy := in
	legacy.ContractVersion, legacy.BudgetMode = 1, ""
	if _, err := repo.Reserve(ctx, legacy); err == nil {
		t.Fatal("legacy v1 admitted Decisions")
	}
	first, err := repo.Reserve(ctx, in)
	if err != nil || first.MaxInputTokens != 1000 || first.MaxOutputTokens != 0 || first.BudgetMode != biz.SupplyBudgetDecisionInput {
		t.Fatalf("decision reserve=%+v err=%v", first, err)
	}
	var row SupplyReservation
	if err := db.Where("id=?", first.ReservationID).Take(&row).Error; err != nil || row.ReservedAmount.String() != "0.003" || row.EmployeeReservedAmount.String() != "0.004" {
		t.Fatalf("conservative buy/sell hold=%+v err=%v", row, err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: first.ReservationID, AffinityVersion: first.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	const count = 4
	var wg sync.WaitGroup
	errs := make(chan error, count)
	for range count {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, e := repo.Reserve(ctx, in)
			errs <- e
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatalf("concurrent replay: %v", e)
		}
	}
	raw := biz.GatewayRawReport{SchemaVersion: 3, APIKeyID: 12, RequestID: in.RequestID, SupplyReservationID: first.ReservationID,
		UpstreamRequestID: "openai-provider-id", Model: model.Slug, Family: "openai", Status: "success", DeliveryStatus: "completed",
		Usage: map[string]any{"input_tokens": float64(1000), "output_tokens": float64(0), "total_tokens": float64(1000), "output_tokens_details": map[string]any{"reasoning_tokens": float64(0)},
			"input_tokens_details": map[string]any{"cached_tokens": float64(100), "cache_write_tokens": float64(300)}},
		ProviderUsage: []byte(`{"input_tokens":1000,"output_tokens":0,"total_tokens":1000,"output_tokens_details":{"reasoning_tokens":0},"input_tokens_details":{"cached_tokens":100,"cache_write_tokens":300}}`), Ts: time.Now().UTC()}
	for range 2 {
		result, err := reviewUsecase(db).ProcessUsage(ctx, raw)
		if err != nil || !result.Settled || !sameUsageAmount(result.OriginalCostUSD, "0.00155") || !sameUsageAmount(result.CostUSD, "0.0025") {
			t.Fatalf("native Decisions billing=%+v err=%v", result, err)
		}
	}
	if err := db.Where("id=?", first.ReservationID).Take(&row).Error; err != nil || row.SettledAmount == nil || row.SettledAmount.String() != "0.00155" || row.EmployeeSettledAmount == nil || row.EmployeeSettledAmount.String() != "0.0025" {
		t.Fatalf("frozen settlement=%+v err=%v", row, err)
	}
	var countLedger int64
	if err := db.Model(&SupplyLedger{}).Where("reservation_id=? AND kind='settle'", first.ReservationID).Count(&countLedger).Error; err != nil || countLedger != 1 {
		t.Fatalf("duplicate financial settlement=%d err=%v", countLedger, err)
	}
	if err := db.Model(&SupplyModelOffer{}).Where("id=?", offer.ID).Update("cache_write_price", nil).Error; err != nil {
		t.Fatal(err)
	}
	unpriced := decisionReserveInput(model.Slug, "openai_decisions")
	unpriced.CacheWriteTTL = "30m"
	if _, err := repo.Reserve(ctx, unpriced); err == nil || apierr.From(err).Code != apierr.ModelNotAvailable {
		t.Fatalf("missing frozen write price admitted: %v", err)
	}
}

func TestDecisionInputTypeSafeNativeAndMissingCeilingReject(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	applyDecisionMigration(t, db)
	repo := port.(*supplyRepo)
	model, offer := decisionSupplyFixture(t, repo, "typesafe", "typesafe_systemone", "decision-typesafe", 500)
	in := decisionReserveInput(model.Slug, "typesafe_systemone")
	first, err := repo.Reserve(context.Background(), in)
	if err != nil || first.Protocol != "typesafe" || first.MaxInputTokens != 500 || first.MaxOutputTokens != 0 {
		t.Fatalf("TypeSafe native reserve=%+v err=%v", first, err)
	}
	if err := repo.Claim(context.Background(), biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: first.ReservationID, AffinityVersion: first.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	raw := biz.GatewayRawReport{SchemaVersion: 3, APIKeyID: 12, RequestID: in.RequestID, SupplyReservationID: first.ReservationID,
		UpstreamRequestID: "typesafe-provider-id", Model: model.Slug, Family: "typesafe", Status: "success", DeliveryStatus: "completed",
		Usage:         map[string]any{"input_tokens": float64(80), "output_tokens": float64(7)},
		ProviderUsage: []byte(`{"input_tokens":80,"output_tokens":7}`), Ts: time.Now().UTC()}
	result, err := reviewUsecase(db).ProcessUsage(context.Background(), raw)
	if err != nil || !result.Settled || !sameUsageAmount(result.OriginalCostUSD, "0.00008") || !sameUsageAmount(result.CostUSD, "0.00016") {
		t.Fatalf("TypeSafe native usage billing=%+v err=%v", result, err)
	}
	var settled SupplyReservation
	if err := db.Where("id=?", first.ReservationID).Take(&settled).Error; err != nil || settled.SettledAmount == nil || settled.SettledAmount.String() != "0.00008" || settled.EmployeeSettledAmount == nil || settled.EmployeeSettledAmount.String() != "0.00016" {
		t.Fatalf("TypeSafe purchase/retail settlement=%+v err=%v", settled, err)
	}
	unknownInput := decisionReserveInput(model.Slug, "typesafe_systemone")
	unknown, err := repo.Reserve(context.Background(), unknownInput)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Claim(context.Background(), biz.SupplyClaimInput{APIKeyID: 12, RequestID: unknownInput.RequestID, ReservationID: unknown.ReservationID, AffinityVersion: unknown.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	beforeUnknown := reviewFinancialState(t, db, unknown.ReservationID)
	missingOutput := raw
	missingOutput.RequestID, missingOutput.SupplyReservationID = unknownInput.RequestID, unknown.ReservationID
	missingOutput.UpstreamRequestID = "typesafe-missing-usage"
	missingOutput.Usage = map[string]any{"input_tokens": float64(20)}
	missingOutput.ProviderUsage = []byte(`{"input_tokens":20}`)
	missingOutput.Ts = time.Now().UTC()
	unknownResult, err := reviewUsecase(db).ProcessUsage(context.Background(), missingOutput)
	if err != nil || unknownResult.Settled {
		t.Fatalf("missing TypeSafe output was silently priced: %+v err=%v", unknownResult, err)
	}
	afterUnknown := reviewFinancialState(t, db, unknown.ReservationID)
	if afterUnknown.status != "unknown" || afterUnknown.budgetStatus != "unknown" || afterUnknown.providerBalance != beforeUnknown.providerBalance || afterUnknown.settleLedgers != 0 || afterUnknown.unresolvedFacts != 1 {
		t.Fatalf("missing TypeSafe usage released hold: before=%+v after=%+v", beforeUnknown, afterUnknown)
	}
	if err := db.Model(&SupplyModelOffer{}).Where("id=?", offer.ID).Update("max_billable_input_tokens", nil).Error; err != nil {
		t.Fatal(err)
	}
	rejected := decisionReserveInput(model.Slug, "typesafe_systemone")
	if _, err := repo.Reserve(context.Background(), rejected); err == nil || apierr.From(err).Code != apierr.ModelNotAvailable {
		t.Fatalf("missing operator ceiling admitted request: %v", err)
	}
	var reservations int64
	if err := db.Model(&SupplyReservation{}).Where("request_id=?", rejected.RequestID).Count(&reservations).Error; err != nil || reservations != 0 {
		t.Fatalf("pre-dispatch rejection created reservation=%d err=%v", reservations, err)
	}
	if err := db.Model(&SupplyModelOffer{}).Where("id=?", offer.ID).Updates(map[string]any{"max_billable_input_tokens": int64(500), "output_price": "1"}).Error; err != nil {
		t.Fatal(err)
	}
	wrongOutput := decisionReserveInput(model.Slug, "typesafe_systemone")
	if _, err := repo.Reserve(context.Background(), wrongOutput); err == nil || apierr.From(err).Code != apierr.ModelNotAvailable {
		t.Fatalf("nonzero TypeSafe output quote admitted: %v", err)
	}
}

func TestDecisionInputRetryKeepsRootBudgetAndNativeContract(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	applyDecisionMigration(t, db)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	model, firstOffer := decisionSupplyFixture(t, repo, "openai", "openai_decisions", "decision-retry", 1000)
	if err := db.Model(&SupplyModelOffer{}).Where("id=?", firstOffer.ID).Update("weight", 10).Error; err != nil {
		t.Fatal(err)
	}
	secondProvider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: "decision-retry-second", Slug: "decision-retry-second", Protocol: "openai", BaseURL: "https://example.com", APIKey: "secret", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	one, _ := money.ParseDecimal("1")
	three, _ := money.ParseDecimal("3")
	zero := money.ZeroDecimal()
	limit := int64(800)
	if _, err := repo.CreditProvider(ctx, secondProvider.ID, one, "credit-retry-second"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: secondProvider.ID, UpstreamModel: "native-two", Protocols: []string{"openai_decisions"}, InputPrice: one, OutputPrice: zero, CachedInputPrice: zero, CacheWritePrice: &three,
		Weight: 1, MaxInputTokens: 128000, MaxOutputTokens: 100, MaxBillableInputTokens: &limit, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	in := decisionReserveInput(model.Slug, "openai_decisions")
	in.CacheWriteTTL = "30m"
	first, err := repo.Reserve(ctx, in)
	if err != nil || first.OfferID != firstOffer.ID {
		t.Fatalf("first attempt=%+v err=%v", first, err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: first.ReservationID, AffinityVersion: first.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	in.PreviousReservationID, in.PreviousStatus = first.ReservationID, 503
	child, err := repo.Reserve(ctx, in)
	if err != nil || child.ProviderID != secondProvider.ID || child.MaxInputTokens != 800 || child.MaxOutputTokens != 0 || child.Attempt != 2 {
		t.Fatalf("decision retry=%+v err=%v", child, err)
	}
	var root, next SupplyReservation
	if err := db.Where("id=?", first.ReservationID).Take(&root).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("id=?", child.ReservationID).Take(&next).Error; err != nil {
		t.Fatal(err)
	}
	if root.Status != "released" || next.Status != "reserved" || next.RootReservationID == nil || *next.RootReservationID != root.ID || next.EmployeeOutputPrice.Sign() != 0 {
		t.Fatalf("retry broke root budget or native quote: root=%+v child=%+v", root, next)
	}
	var budgets int64
	if err := db.Table("spend_budget_reservations").Where("request_id=?", in.RequestID).Count(&budgets).Error; err != nil || budgets != 1 {
		t.Fatalf("retry duplicated budget=%d err=%v", budgets, err)
	}
	replayed, err := repo.Reserve(ctx, in)
	if err != nil || !replayed.Replayed || replayed.ReservationID != child.ReservationID {
		t.Fatalf("retry replay=%+v err=%v", replayed, err)
	}
}

func TestDecisionInputRetryRejectsLargerOfferThanRootBudget(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	applyDecisionMigration(t, db)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	model, firstOffer := decisionSupplyFixture(t, repo, "openai", "openai_decisions", "decision-retry-ceiling", 1000)
	if err := db.Model(&SupplyModelOffer{}).Where("id=?", firstOffer.ID).Update("weight", 10).Error; err != nil {
		t.Fatal(err)
	}
	provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: "decision-retry-ceiling-second", Slug: "decision-retry-ceiling-second", Protocol: "openai", BaseURL: "https://example.com", APIKey: "secret", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	one, _ := money.ParseDecimal("1")
	three, _ := money.ParseDecimal("3")
	zero := money.ZeroDecimal()
	limit := int64(2000)
	if _, err := repo.CreditProvider(ctx, provider.ID, one, "credit-retry-ceiling-second"); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.UpsertOffer(ctx, biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: "native-two", Protocols: []string{"openai_decisions"}, InputPrice: one, OutputPrice: zero, CachedInputPrice: zero, CacheWritePrice: &three,
		Weight: 1, MaxInputTokens: 128000, MaxOutputTokens: 100, MaxBillableInputTokens: &limit, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	in := decisionReserveInput(model.Slug, "openai_decisions")
	in.CacheWriteTTL = "30m"
	first, err := repo.Reserve(ctx, in)
	if err != nil || first.OfferID != firstOffer.ID || first.MaxInputTokens != 1000 {
		t.Fatalf("first attempt=%+v err=%v", first, err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: first.ReservationID, AffinityVersion: first.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	in.PreviousReservationID, in.PreviousStatus = first.ReservationID, 503
	if child, err := repo.Reserve(ctx, in); err == nil || apierr.From(err).Code != apierr.ModelNotAvailable {
		t.Fatalf("retry with larger ceiling admitted: child=%+v err=%v", child, err)
	}
	var attempts int64
	if err := db.Model(&SupplyReservation{}).Where("request_id=?", in.RequestID).Count(&attempts).Error; err != nil || attempts != 1 {
		t.Fatalf("larger ceiling created child attempt=%d err=%v", attempts, err)
	}
	var root SupplyReservation
	if err := db.Where("id=?", first.ReservationID).Take(&root).Error; err != nil || root.Status != "released" || root.MaxInputTokens != 1000 {
		t.Fatalf("root state after failed retry=%+v err=%v", root, err)
	}
	var budget struct {
		Status         string
		ReservedAmount money.Decimal
	}
	if err := db.Table("spend_budget_reservations").Select("status, reserved_amount").Where("id=?", first.ReservationID).Take(&budget).Error; err != nil || budget.Status != "released" || budget.ReservedAmount.String() != "0.004" {
		t.Fatalf("root budget after failed retry=%+v err=%v", budget, err)
	}
}

func TestDecisionInputUsageOverCeilingKeepsBothHoldsUnknown(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	applyDecisionMigration(t, db)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	model, _ := decisionSupplyFixture(t, repo, "openai", "openai_decisions", "decision-input-over-ceiling", 1000)
	in := decisionReserveInput(model.Slug, "openai_decisions")
	in.CacheWriteTTL = "30m"
	first, err := repo.Reserve(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: 12, RequestID: in.RequestID, ReservationID: first.ReservationID, AffinityVersion: first.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	before := reviewFinancialState(t, db, first.ReservationID)
	raw := biz.GatewayRawReport{SchemaVersion: 3, APIKeyID: 12, RequestID: in.RequestID, SupplyReservationID: first.ReservationID,
		UpstreamRequestID: "provider-over-ceiling", Model: model.Slug, Family: "openai", Status: "success", DeliveryStatus: "completed",
		Usage: map[string]any{"input_tokens": float64(1001), "output_tokens": float64(0), "total_tokens": float64(1000), "output_tokens_details": map[string]any{"reasoning_tokens": float64(0)},
			"input_tokens_details": map[string]any{"cached_tokens": float64(0), "cache_write_tokens": float64(0)}},
		ProviderUsage: []byte(`{"input_tokens":1001,"output_tokens":0,"total_tokens":1000,"output_tokens_details":{"reasoning_tokens":0},"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0}}`), Ts: time.Now().UTC()}
	result, err := reviewUsecase(db).ProcessUsage(ctx, raw)
	if err != nil || result.Settled {
		t.Fatalf("over-ceiling usage was settled: result=%+v err=%v", result, err)
	}
	after := reviewFinancialState(t, db, first.ReservationID)
	if after.status != "unknown" || after.budgetStatus != "unknown" || after.providerBalance != before.providerBalance || after.unknownLedgers != 1 || after.settleLedgers != 0 || after.unresolvedFacts != 1 {
		t.Fatalf("over-ceiling usage released a hold or lost review facts: before=%+v after=%+v", before, after)
	}
}

func decisionSupplyFixture(t *testing.T, repo *supplyRepo, family, protocol, slug string, billable int64) (*biz.SupplyModel, *biz.SupplyOffer) {
	t.Helper()
	ctx := context.Background()
	provider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{Name: slug, Slug: slug, Protocol: family, BaseURL: "https://example.com", APIKey: "secret", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	one, _ := money.ParseDecimal("1")
	two, _ := money.ParseDecimal("2")
	three, _ := money.ParseDecimal("3")
	four, _ := money.ParseDecimal("4")
	half, _ := money.ParseDecimal("0.5")
	zero := money.ZeroDecimal()
	if _, err := repo.CreditProvider(ctx, provider.ID, one, "credit-"+slug); err != nil {
		t.Fatal(err)
	}
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: slug, DisplayName: slug, ContextWindow: 128000, ExposedProtocols: []string{protocol}, EmployeeInputPrice: &two,
		EmployeeOutputPrice: &zero, EmployeeCachedInputPrice: &one, EmployeeCacheWritePrice: &four})
	if err != nil {
		t.Fatal(err)
	}
	offer := biz.SupplyOffer{ModelID: model.ID, ProviderID: provider.ID, UpstreamModel: "native", Protocols: []string{protocol}, InputPrice: one,
		OutputPrice: zero, CachedInputPrice: zero, Weight: 1, MaxInputTokens: 128000, MaxOutputTokens: 100, MaxBillableInputTokens: &billable, Enabled: true}
	if protocol == "openai_decisions" {
		offer.CacheWritePrice = &three
		offer.CachedInputPrice = half
	}
	created, err := repo.UpsertOffer(ctx, offer)
	if err != nil {
		t.Fatal(err)
	}
	return model, created
}

func decisionReserveInput(model, protocol string) biz.SupplyReserveInput {
	return biz.SupplyReserveInput{ContractVersion: 2, BudgetMode: biz.SupplyBudgetDecisionInput, APIKeyID: 12,
		RequestID: uuid.NewString(), Model: model, Protocol: protocol, CandidateProtocols: []string{protocol}}
}

func TestDecisionInputMigrationIsIdempotentAcrossSchemas(t *testing.T) {
	db, _ := newGatewaySupplyCostIntegrationDB(t)
	applyDecisionMigration(t, db)
	applyDecisionMigration(t, db)
	otherSchema := fmt.Sprintf("decision_second_%d", time.Now().UnixNano())
	if err := db.Exec(`CREATE SCHEMA "` + otherSchema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Exec(`DROP SCHEMA IF EXISTS "` + otherSchema + `" CASCADE`).Error })
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	other, err := gorm.Open(postgres.Open(withSearchPath(t, dsn, otherSchema)), &gorm.Config{Logger: gormlogger.Default.LogMode(gormlogger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	otherConn, err := other.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = otherConn.Close() })
	otherSQL, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Exec(string(otherSQL)).Error; err != nil {
		t.Fatalf("create independent schema: %v", err)
	}
	if err := other.Exec("ALTER TABLE supply_reservations DROP CONSTRAINT supply_reservations_decision_output_check").Error; err != nil {
		t.Fatal(err)
	}
	applyDecisionMigration(t, other)
	applyDecisionMigration(t, other)
	var constraint struct{ Count int64 }
	for _, current := range []*gorm.DB{db, other} {
		if err := current.Raw("SELECT count(*) AS count FROM pg_constraint WHERE conname='supply_reservations_decision_output_check' AND conrelid='supply_reservations'::regclass").Scan(&constraint).Error; err != nil || constraint.Count != 1 {
			t.Fatalf("009 constraint count=%d err=%v", constraint.Count, err)
		}
	}
}

func applyDecisionMigration(t *testing.T, db *gorm.DB) {
	t.Helper()
	sql, err := os.ReadFile("../../migrations/009_decision_input_budget.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(sql)).Error; err != nil {
		t.Fatalf("apply 009: %v", err)
	}
}
