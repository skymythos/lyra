//go:build integration

package data

import (
	"context"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"gorm.io/gorm"
)

func importDecisionPrice(t *testing.T, value string) money.Decimal {
	t.Helper()
	price, err := money.ParseDecimal(value)
	if err != nil {
		t.Fatal(err)
	}
	return price
}

func importDecisionOffer(t *testing.T, protocol string) biz.SupplyOffer {
	t.Helper()
	ceiling := int64(1000)
	write := importDecisionPrice(t, "3")
	return biz.SupplyOffer{UpstreamModel: "upstream-decision", Protocols: []string{protocol},
		InputPrice: importDecisionPrice(t, "1"), OutputPrice: importDecisionPrice(t, "0"),
		CachedInputPrice: importDecisionPrice(t, "0.5"), CacheWritePrice: &write,
		MaxBillableInputTokens: &ceiling, MaxInputTokens: 128000, MaxOutputTokens: 100,
		Weight: 1, Enabled: true}
}

func importDecisionProvider(t *testing.T, repo *supplyRepo, families map[string]string) *biz.SupplyProvider {
	t.Helper()
	provider, err := repo.UpsertProvider(context.Background(), biz.SupplyProvider{
		Name: "Imported supplier", Slug: "imported-supplier", BaseURLs: families, APIKey: "fixture-only", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.CreditProvider(context.Background(), provider.ID, importDecisionPrice(t, "1"), "initial"); err != nil {
		t.Fatal(err)
	}
	return provider
}

func TestSupplyImportManualModelFieldsAtomicPostgres(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	provider := importDecisionProvider(t, repo, map[string]string{"openai": "https://example.com"})
	offer := biz.SupplyOffer{UpstreamModel: "manual-upstream", Protocols: []string{"openai_chat_completions"},
		InputPrice: importDecisionPrice(t, "1"), OutputPrice: importDecisionPrice(t, "2"),
		CachedInputPrice: importDecisionPrice(t, "0.5"), MaxInputTokens: 100, MaxOutputTokens: 10, Weight: 1, Enabled: true}
	zero := importDecisionPrice(t, "0")
	retail := importDecisionPrice(t, "3")
	entry := biz.SupplyImportEntry{SupplyOffer: offer, ModelSlug: "manual-import", ModelDisplayName: "Manual import",
		ModelModalities: []string{"text", "image"}, EmployeeInputPrice: &zero, EmployeeOutputPrice: &retail,
		EmployeeCachedInputPrice: &zero, EmployeeCacheWritePriceSet: true}
	models, err := repo.ImportModels(ctx, provider.ID, []biz.SupplyImportEntry{entry})
	if err != nil || len(models) != 1 {
		t.Fatalf("manual import: %+v %v", models, err)
	}
	model := models[0]
	if len(model.Modalities) != 2 || model.EmployeeInputPrice.String() != "0" || model.EmployeeOutputPrice.String() != "3" ||
		model.EmployeeCachedInputPrice.String() != "0" || model.EmployeeCacheWritePrice != nil {
		t.Fatalf("manual values lost: %+v", model)
	}
	// A legacy re-import omits model fields and keeps the operator quote.
	if _, err := repo.ImportModels(ctx, provider.ID, []biz.SupplyImportEntry{{SupplyOffer: offer, ModelSlug: model.Slug}}); err != nil {
		t.Fatal(err)
	}
	conflict := entry
	changed := importDecisionPrice(t, "9")
	conflict.EmployeeInputPrice = &changed
	second := biz.SupplyImportEntry{SupplyOffer: offer, ModelSlug: "would-rollback", ModelDisplayName: "Rollback"}
	if _, err := repo.ImportModels(ctx, provider.ID, []biz.SupplyImportEntry{second, conflict}); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("conflicting batch accepted: %v", err)
	}
	var count int64
	if err := db.Model(&SupplyModel{}).Where("slug=?", second.ModelSlug).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("conflicting batch left model: %d %v", count, err)
	}
	conflict = entry
	conflict.ModelModalities = []string{"image"}
	conflict.ModelID = model.ID
	if _, err := repo.ImportModels(ctx, provider.ID, []biz.SupplyImportEntry{conflict}); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("model_id conflict accepted: %v", err)
	}
	if err := db.Model(&SupplyModelOffer{}).Where("model_id=?", model.ID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("binding changed after rejection: %d %v", count, err)
	}
	legacy := biz.SupplyImportEntry{SupplyOffer: offer, ModelSlug: "legacy-import", ModelDisplayName: "Legacy", EmployeeCacheWritePrice: &zero, EmployeeCacheWritePriceSet: true}
	legacyModels, err := repo.ImportModels(ctx, provider.ID, []biz.SupplyImportEntry{legacy})
	if err != nil || len(legacyModels) != 2 {
		t.Fatalf("legacy import: %+v %v", legacyModels, err)
	}
	var legacyModel *biz.SupplyModel
	for i := range legacyModels {
		if legacyModels[i].Slug == legacy.ModelSlug {
			legacyModel = &legacyModels[i]
		}
	}
	if legacyModel == nil || len(legacyModel.Modalities) != 1 || legacyModel.Modalities[0] != "text" ||
		legacyModel.EmployeeInputPrice.Cmp(offer.InputPrice) != 0 ||
		legacyModel.EmployeeOutputPrice.Cmp(offer.OutputPrice) != 0 ||
		legacyModel.EmployeeCachedInputPrice.Cmp(offer.CachedInputPrice) != 0 ||
		legacyModel.EmployeeCacheWritePrice == nil || legacyModel.EmployeeCacheWritePrice.Sign() != 0 {
		t.Fatalf("legacy defaults or explicit zero lost: %+v", legacyModel)
	}
}

func TestSupplyImportLocksModelBeforeProviderPostgres(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	provider := importDecisionProvider(t, repo, map[string]string{"openai": "https://example.com"})
	offer := biz.SupplyOffer{UpstreamModel: "lock-upstream", Protocols: []string{"openai_chat_completions"},
		InputPrice: importDecisionPrice(t, "1"), OutputPrice: importDecisionPrice(t, "2"),
		CachedInputPrice: importDecisionPrice(t, "0"), MaxInputTokens: 100, MaxOutputTokens: 10, Weight: 1, Enabled: true}
	entry := biz.SupplyImportEntry{SupplyOffer: offer, ModelSlug: "lock-order", ModelDisplayName: "Lock order"}
	if _, err := repo.ImportModels(ctx, provider.ID, []biz.SupplyImportEntry{entry}); err != nil {
		t.Fatal(err)
	}
	modelLock := db.Begin()
	if modelLock.Error != nil {
		t.Fatal(modelLock.Error)
	}
	defer modelLock.Rollback()
	var id int64
	if err := modelLock.Raw("SELECT id FROM supply_models WHERE slug=? FOR UPDATE", entry.ModelSlug).Scan(&id).Error; err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, err := repo.ImportModels(ctx, provider.ID, []biz.SupplyImportEntry{entry}); result <- err }()
	deadline := time.Now().Add(5 * time.Second)
	blocked := false
	for time.Now().Before(deadline) {
		var waiting int64
		if err := db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type='Lock' AND query LIKE '%supply_models%' AND pid <> pg_backend_pid()`).Scan(&waiting).Error; err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			blocked = true
			break
		}
		select {
		case err := <-result:
			t.Fatalf("import completed before model lock release: %v", err)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !blocked {
		t.Fatal("import did not wait for the model lock")
	}
	// A provider lock is still available while import waits for the model.
	if err := db.Transaction(func(tx *gorm.DB) error {
		return tx.Raw("SELECT id FROM supply_providers WHERE id=? FOR UPDATE NOWAIT", provider.ID).Scan(&id).Error
	}); err != nil {
		t.Fatalf("import locked provider before model: %v", err)
	}
	if err := modelLock.Commit().Error; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("import failed after model release: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("import remained blocked after model release")
	}
}

func TestSupplyImportDecisionFieldsAndFrozenSettlementPostgres(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	applyDecisionMigration(t, db)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	provider := importDecisionProvider(t, repo, map[string]string{"openai": "https://example.com"})
	offer := importDecisionOffer(t, "openai_decisions")
	models, err := repo.ImportModels(ctx, provider.ID, []biz.SupplyImportEntry{{SupplyOffer: offer, ModelSlug: "imported-decision", ModelDisplayName: "Imported decision"}})
	if err != nil || len(models) != 1 || len(models[0].Offers) != 1 {
		t.Fatalf("decision import models=%+v err=%v", models, err)
	}
	model, storedOffer := models[0], models[0].Offers[0]
	if model.EmployeeCacheWritePrice == nil || model.EmployeeCacheWritePrice.String() != "3" ||
		storedOffer.CacheWritePrice == nil || storedOffer.CacheWritePrice.String() != "3" ||
		storedOffer.MaxBillableInputTokens == nil || *storedOffer.MaxBillableInputTokens != 1000 ||
		len(storedOffer.Protocols) != 1 || storedOffer.Protocols[0] != "openai_decisions" {
		t.Fatalf("decision quote was dropped: model=%+v offer=%+v", model, storedOffer)
	}
	changed := offer
	changed.InputPrice = importDecisionPrice(t, "9")
	write := importDecisionPrice(t, "9")
	changed.CacheWritePrice = &write
	if _, err := repo.ImportModels(ctx, provider.ID, []biz.SupplyImportEntry{{SupplyOffer: changed, ModelSlug: model.Slug}}); err != nil {
		t.Fatal(err)
	}
	var unchanged SupplyModelOffer
	if err := db.Where("id=?", storedOffer.ID).Take(&unchanged).Error; err != nil ||
		unchanged.InputPrice.String() != "1" || unchanged.CacheWritePrice == nil || unchanged.CacheWritePrice.String() != "3" {
		t.Fatalf("reimport changed administrator quote: %+v err=%v", unchanged, err)
	}
	if err := db.Model(&SupplyModel{}).Where("id=?", model.ID).Update("exposed_protocols", supplyJSON([]string{"openai_decisions"})).Error; err != nil {
		t.Fatal(err)
	}
	in := decisionReserveInput(model.Slug, "openai_decisions")
	in.CacheWriteTTL = "30m"
	reservation, err := repo.Reserve(ctx, in)
	if err != nil || reservation.UpstreamProtocol != "openai_decisions" || reservation.MaxInputTokens != 1000 {
		t.Fatalf("imported decision cannot reserve: %+v err=%v", reservation, err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: in.APIKeyID, RequestID: in.RequestID,
		ReservationID: reservation.ReservationID, AffinityVersion: reservation.AffinityVersion}); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&SupplyModelOffer{}).Where("id=?", storedOffer.ID).Update("cache_write_price", "99").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&SupplyModel{}).Where("id=?", model.ID).Update("employee_cache_write_price", "99").Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.Settle(ctx, biz.SupplySettleInput{ReservationID: reservation.ReservationID, RequestID: in.RequestID,
		InputTokens: 5, CachedInputTokens: 2, CacheWriteTokens: 3, Outcome: biz.SupplyOutcomeSucceeded}); err != nil {
		t.Fatal(err)
	}
	var row SupplyReservation
	if err := db.Where("id=?", reservation.ReservationID).Take(&row).Error; err != nil ||
		row.SettledAmount == nil || row.SettledAmount.String() != "0.000015" ||
		row.EmployeeSettledAmount == nil || row.EmployeeSettledAmount.String() != "0.000015" {
		t.Fatalf("imported frozen quote was repriced: %+v err=%v", row, err)
	}
}

func TestSupplyImportDecisionAtomicValidationAndCompatibilityPostgres(t *testing.T) {
	for _, tc := range []struct {
		name      string
		families  map[string]string
		protocol  string
		mutate    func(*biz.SupplyOffer)
		wantError bool
	}{
		{"OpenAI missing write", map[string]string{"openai": "https://example.com"}, "openai_decisions", func(o *biz.SupplyOffer) { o.CacheWritePrice = nil }, true},
		{"OpenAI zero write", map[string]string{"openai": "https://example.com"}, "openai_decisions", func(o *biz.SupplyOffer) { zero := money.ZeroDecimal(); o.CacheWritePrice = &zero }, false},
		{"OpenAI missing ceiling", map[string]string{"openai": "https://example.com"}, "openai_decisions", func(o *biz.SupplyOffer) { o.MaxBillableInputTokens = nil }, true},
		{"OpenAI zero ceiling", map[string]string{"openai": "https://example.com"}, "openai_decisions", func(o *biz.SupplyOffer) { zero := int64(0); o.MaxBillableInputTokens = &zero }, true},
		{"TypeSafe without write", map[string]string{"typesafe": "https://example.com"}, "typesafe_systemone", func(o *biz.SupplyOffer) { o.CacheWritePrice = nil }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, port := newGatewaySupplyCostIntegrationDB(t)
			repo := port.(*supplyRepo)
			provider := importDecisionProvider(t, repo, tc.families)
			normal := biz.SupplyImportEntry{SupplyOffer: biz.SupplyOffer{UpstreamModel: "ordinary", Protocols: []string{"openai_chat_completions"},
				InputPrice: importDecisionPrice(t, "1"), OutputPrice: importDecisionPrice(t, "2"),
				CachedInputPrice: importDecisionPrice(t, "0"), MaxInputTokens: 100, MaxOutputTokens: 10, Weight: 1, Enabled: true},
				ModelSlug: "ordinary-import", ModelDisplayName: "Ordinary"}
			if tc.protocol == "typesafe_systemone" {
				normal.Protocols = []string{"typesafe_systemone"}
				normal.OutputPrice = importDecisionPrice(t, "0")
				ceiling := int64(100)
				normal.MaxBillableInputTokens = &ceiling
			}
			decision := importDecisionOffer(t, tc.protocol)
			tc.mutate(&decision)
			_, err := repo.ImportModels(context.Background(), provider.ID, []biz.SupplyImportEntry{normal,
				{SupplyOffer: decision, ModelSlug: "decision-import", ModelDisplayName: "Decision"}})
			if tc.wantError {
				if apierr.From(err).Code != apierr.ValidationFailed {
					t.Fatalf("unsafe batch was accepted: %v", err)
				}
				var count int64
				if err := db.Model(&SupplyModel{}).Count(&count).Error; err != nil || count != 0 {
					t.Fatalf("invalid second entry left %d models: %v", count, err)
				}
				if err := db.Model(&SupplyModelOffer{}).Count(&count).Error; err != nil || count != 0 {
					t.Fatalf("invalid second entry left %d offers: %v", count, err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSupplyImportDecisionReimportRejectsIncompatibleBindingPostgres(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	provider := importDecisionProvider(t, repo, map[string]string{"openai": "https://example.com"})
	ordinary := importDecisionOffer(t, "openai_responses")
	ordinary.OutputPrice = importDecisionPrice(t, "0")
	if _, err := repo.ImportModels(ctx, provider.ID, []biz.SupplyImportEntry{{SupplyOffer: ordinary, ModelSlug: "reimport-binding"}}); err != nil {
		t.Fatal(err)
	}
	decision := importDecisionOffer(t, "openai_decisions")
	if _, err := repo.ImportModels(ctx, provider.ID, []biz.SupplyImportEntry{{SupplyOffer: decision, ModelSlug: "reimport-binding"}}); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("incompatible decision reimport was accepted: %v", err)
	}
	var row SupplyModelOffer
	if err := db.Take(&row).Error; err != nil || string(row.Protocols) != `["openai_responses"]` || row.InputPrice.String() != "1" {
		t.Fatalf("reimport changed ordinary binding: %+v err=%v", row, err)
	}
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "no-retail-write", DisplayName: "No retail write",
		EmployeeInputPrice: &ordinary.InputPrice, EmployeeOutputPrice: &ordinary.OutputPrice, EmployeeCachedInputPrice: &ordinary.CachedInputPrice})
	if err != nil {
		t.Fatal(err)
	}
	decision.ModelID = model.ID
	if _, err := repo.ImportModels(ctx, provider.ID, []biz.SupplyImportEntry{{SupplyOffer: decision}}); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("decision import without existing retail write was accepted: %v", err)
	}
}

func TestSupplyImportTypeSafeLegacyEmptyProtocolsReimportRejectsUnpricedBindingPostgres(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	provider := importDecisionProvider(t, repo, map[string]string{"typesafe": "https://example.com"})
	input, output, cached := importDecisionPrice(t, "1"), importDecisionPrice(t, "0"), importDecisionPrice(t, "0")
	model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "legacy-typesafe", DisplayName: "Legacy TypeSafe",
		EmployeeInputPrice: &input, EmployeeOutputPrice: &output, EmployeeCachedInputPrice: &cached})
	if err != nil {
		t.Fatal(err)
	}
	legacy := SupplyModelOffer{ID: idcodec.New(), ModelID: model.ID, ProviderID: provider.ID,
		UpstreamModel: "old-typesafe", Protocols: supplyJSON(nil), InputPrice: input,
		OutputPrice: importDecisionPrice(t, "2"), CachedInputPrice: cached,
		MaxInputTokens: 1000, MaxOutputTokens: 100, Weight: 1, Enabled: true, Version: 1}
	if err := db.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	valid := importDecisionOffer(t, "typesafe_systemone")
	valid.CacheWritePrice = nil
	_, err = repo.ImportModels(ctx, provider.ID, []biz.SupplyImportEntry{
		{SupplyOffer: valid, ModelSlug: "batch-first"},
		{SupplyOffer: biz.SupplyOffer{ModelID: model.ID, UpstreamModel: "old-typesafe",
			Protocols: []string{"typesafe_systemone"}, InputPrice: input, OutputPrice: output,
			CachedInputPrice: cached, MaxBillableInputTokens: valid.MaxBillableInputTokens,
			MaxInputTokens: 1000, MaxOutputTokens: 100, Weight: 1, Enabled: true}},
	})
	if err == nil || apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("unpriced legacy TypeSafe binding was accepted: %v", err)
	}
	var modelCount, offerCount int64
	if err := db.Model(&SupplyModel{}).Count(&modelCount).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&SupplyModelOffer{}).Count(&offerCount).Error; err != nil {
		t.Fatal(err)
	}
	if modelCount != 1 || offerCount != 1 {
		t.Fatalf("rejected batch left models=%d offers=%d", modelCount, offerCount)
	}
	var stored SupplyModelOffer
	if err := db.Where("id=?", legacy.ID).Take(&stored).Error; err != nil ||
		stored.MaxBillableInputTokens != nil || stored.OutputPrice.String() != "2" ||
		string(stored.Protocols) != "[]" {
		t.Fatalf("rejected reimport changed administrator quote: %+v err=%v", stored, err)
	}
}
