//go:build integration

package data

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"gorm.io/gorm"
)

func TestDecisionModelUpdatePreservesOfferContractPostgres(t *testing.T) {
	for _, tc := range []struct {
		name, family, protocol string
		disabled               bool
	}{
		{"OpenAI enabled", "openai", "openai_decisions", false},
		{"OpenAI disabled", "openai", "openai_decisions", true},
		{"TypeSafe disabled", "typesafe", "typesafe_systemone", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, port := newGatewaySupplyCostIntegrationDB(t)
			repo := port.(*supplyRepo)
			model, offer := decisionSupplyFixture(t, repo, tc.family, tc.protocol, "decision-model-update", 1000)
			if tc.disabled {
				if err := db.Model(&SupplyModelOffer{}).Where("id=?", offer.ID).Update("enabled", false).Error; err != nil {
					t.Fatal(err)
				}
			}
			original := *model
			paidOutput := importDecisionPrice(t, "1")
			changed := original
			changed.EmployeeOutputPrice = &paidOutput
			if _, err := repo.UpsertModel(context.Background(), changed); apierr.From(err).Code != apierr.ValidationFailed {
				t.Fatalf("decision model accepted nonzero output price: %v", err)
			}
			changed = original
			changed.Modalities = []string{"image"}
			if _, err := repo.UpsertModel(context.Background(), changed); apierr.From(err).Code != apierr.ValidationFailed {
				t.Fatalf("decision model accepted image-only modality: %v", err)
			}
			changed = original
			changed.EmployeeCacheWritePrice = nil
			changed.EmployeeCacheWritePriceSet = true
			_, err := repo.UpsertModel(context.Background(), changed)
			if tc.protocol == "openai_decisions" && apierr.From(err).Code != apierr.ValidationFailed {
				t.Fatalf("OpenAI decision model accepted null retail write price: %v", err)
			}
			if tc.protocol == "typesafe_systemone" && err != nil {
				t.Fatalf("TypeSafe model requires unrelated write price: %v", err)
			}
			var stored SupplyModel
			if err := db.Where("id=?", model.ID).Take(&stored).Error; err != nil || stored.EmployeeOutputPrice.Sign() != 0 ||
				!supplyModelSupportsText(stored.Modalities) {
				t.Fatalf("rejected update changed model: %+v err=%v", stored, err)
			}
			if tc.protocol == "openai_decisions" {
				if stored.EmployeeCacheWritePrice == nil {
					t.Fatal("rejected null write price was stored")
				}
				zero := money.ZeroDecimal()
				changed = original
				changed.EmployeeCacheWritePrice, changed.EmployeeCacheWritePriceSet = &zero, true
				changed.Modalities = []string{"text", "image"}
				if _, err := repo.UpsertModel(context.Background(), changed); err != nil {
					t.Fatalf("zero write price and text+image should be valid: %v", err)
				}
			}
		})
	}
}

func TestDecisionModelTextRequirementAndLegacyFailClosedPostgres(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	provider := importDecisionProvider(t, repo, map[string]string{"openai": "https://example.com"})
	zero, one := money.ZeroDecimal(), importDecisionPrice(t, "1")
	image, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "image-only", DisplayName: "Image only", Modalities: []string{"image"},
		EmployeeInputPrice: &one, EmployeeOutputPrice: &zero, EmployeeCachedInputPrice: &zero, EmployeeCacheWritePrice: &zero})
	if err != nil {
		t.Fatal(err)
	}
	decision := importDecisionOffer(t, "openai_decisions")
	decision.ModelID, decision.ProviderID = image.ID, provider.ID
	if _, err := repo.UpsertOffer(ctx, decision); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("decision offer accepted image-only model: %v", err)
	}
	if _, err := repo.ImportModels(ctx, provider.ID, []biz.SupplyImportEntry{{SupplyOffer: decision}}); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("decision import accepted image-only model: %v", err)
	}
	ordinary := decision
	ordinary.Protocols = []string{"openai_responses"}
	ordinary.OutputPrice = one
	if _, err := repo.UpsertOffer(ctx, ordinary); err != nil {
		t.Fatalf("ordinary image-only offer changed: %v", err)
	}
	if _, err := repo.UpsertModel(ctx, biz.SupplyModel{ID: image.ID, Slug: image.Slug, DisplayName: image.DisplayName,
		Modalities: []string{"image"}, EmployeeInputPrice: &one, EmployeeOutputPrice: &one,
		EmployeeCachedInputPrice: &zero, EmployeeCacheWritePriceSet: true}); err != nil {
		t.Fatalf("ordinary image-only model update changed: %v", err)
	}

	model, _ := decisionSupplyFixture(t, repo, "openai", "openai_decisions", "legacy-image-decision", 1000)
	in := decisionReserveInput(model.Slug, "openai_decisions")
	in.CacheWriteTTL = "30m"
	prepared, err := repo.Reserve(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&SupplyModel{}).Where("id=?", model.ID).Update("modalities", supplyJSON([]string{"image"})).Error; err != nil {
		t.Fatal(err)
	}
	enabled := NewSupplyRepo(repo.data, repo.crypt, SupplyRepoOptions{DecisionProjectionEnabled: true}).(*supplyRepo)
	_, slugs, _, err := enabled.SupplyProjection(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range slugs {
		if slug == model.Slug {
			t.Fatal("legacy image-only decision was projected")
		}
	}
	blocked := decisionReserveInput(model.Slug, "openai_decisions")
	blocked.CacheWriteTTL = "30m"
	if _, err := repo.Reserve(ctx, blocked); apierr.From(err).Code != apierr.ModelProtocolUnsupported {
		t.Fatalf("legacy image-only decision was reserved: %v", err)
	}
	if err := repo.Claim(ctx, biz.SupplyClaimInput{APIKeyID: in.APIKeyID, RequestID: in.RequestID,
		ReservationID: prepared.ReservationID, AffinityVersion: prepared.AffinityVersion}); apierr.From(err).Code != apierr.ModelProtocolUnsupported {
		t.Fatalf("legacy image-only decision was claimed: %v", err)
	}
}

func TestDecisionModelOfferConcurrentUpdateMaintainsContractPostgres(t *testing.T) {
	for _, operation := range []string{"offer", "import"} {
		t.Run(operation, func(t *testing.T) {
			db, port := newGatewaySupplyCostIntegrationDB(t)
			repo := port.(*supplyRepo)
			ctx := context.Background()
			provider := importDecisionProvider(t, repo, map[string]string{"openai": "https://example.com"})
			zero, one := money.ZeroDecimal(), importDecisionPrice(t, "1")
			model, err := repo.UpsertModel(ctx, biz.SupplyModel{Slug: "concurrent-decision", DisplayName: "Concurrent",
				EmployeeInputPrice: &one, EmployeeOutputPrice: &zero, EmployeeCachedInputPrice: &zero, EmployeeCacheWritePrice: &zero})
			if err != nil {
				t.Fatal(err)
			}
			lock := db.Begin()
			if err := lockSupplyModelSlugsTx(lock, []string{model.Slug}); err != nil {
				t.Fatal(err)
			}
			work, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			offer := importDecisionOffer(t, "openai_decisions")
			offer.ModelID, offer.ProviderID = model.ID, provider.ID
			started := make(chan struct{}, 2)
			errorsOut := make(chan error, 2)
			go func() {
				started <- struct{}{}
				changed := *model
				changed.EmployeeOutputPrice = &one
				_, err := repo.UpsertModel(work, changed)
				errorsOut <- err
			}()
			go func() {
				started <- struct{}{}
				var err error
				if operation == "offer" {
					_, err = repo.UpsertOffer(work, offer)
				} else {
					_, err = repo.ImportModels(work, provider.ID, []biz.SupplyImportEntry{{SupplyOffer: offer}})
				}
				errorsOut <- err
			}()
			<-started
			<-started
			if err := lock.Commit().Error; err != nil {
				t.Fatal(err)
			}
			first, second := <-errorsOut, <-errorsOut
			if (first == nil) == (second == nil) {
				t.Fatalf("concurrent writes both succeeded or failed: first=%v second=%v", first, second)
			}
			for _, err := range []error{first, second} {
				if err != nil && !errors.Is(err, context.DeadlineExceeded) && apierr.From(err).Code != apierr.ValidationFailed {
					t.Fatalf("concurrent write failed unexpectedly: %v", err)
				}
				if errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("concurrent writes deadlocked: %v", err)
				}
			}
			var stored SupplyModel
			if err := db.Where("id=?", model.ID).Take(&stored).Error; err != nil {
				t.Fatal(err)
			}
			var offers int64
			if err := db.Model(&SupplyModelOffer{}).Where("model_id=?", model.ID).Count(&offers).Error; err != nil {
				t.Fatal(err)
			}
			if (stored.EmployeeOutputPrice.Sign() == 0) != (offers == 1) {
				t.Fatalf("concurrent model/offer contract diverged: output=%s offers=%d", stored.EmployeeOutputPrice.String(), offers)
			}
		})
	}
}

func TestSupplyModelMutationRejectsMissingIDAndChangedSlugPostgres(t *testing.T) {
	_, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	one := importDecisionPrice(t, "1")
	model, err := repo.UpsertModel(context.Background(), biz.SupplyModel{Slug: "stable-slug", DisplayName: "Stable",
		EmployeeInputPrice: &one, EmployeeOutputPrice: &one, EmployeeCachedInputPrice: &one})
	if err != nil {
		t.Fatal(err)
	}
	changed := *model
	changed.Slug = "changed-slug"
	if _, err := repo.UpsertModel(context.Background(), changed); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("slug change was accepted: %v", err)
	}
	changed.ID = model.ID + 999999
	if _, err := repo.UpsertModel(context.Background(), changed); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("missing model id was accepted: %v", err)
	}
}
