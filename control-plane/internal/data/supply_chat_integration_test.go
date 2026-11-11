//go:build integration

package data

import (
	"context"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

func chatSupplyTestPrices(t *testing.T) money.Decimal {
	t.Helper()
	price, err := money.ParseDecimal("1")
	if err != nil {
		t.Fatal(err)
	}
	return price
}

func chatSupplyTestModel(t *testing.T, repo biz.SupplyRepo, slug string) *biz.SupplyModel {
	t.Helper()
	price := chatSupplyTestPrices(t)
	model, err := repo.UpsertModel(context.Background(), biz.SupplyModel{
		Slug: slug, DisplayName: slug,
		EmployeeInputPrice: &price, EmployeeOutputPrice: &price, EmployeeCachedInputPrice: &price,
	})
	if err != nil {
		t.Fatal(err)
	}
	return model
}

func chatSupplyTestProvider(t *testing.T, repo biz.SupplyRepo, name, apiKey string, enabled bool) *biz.SupplyProvider {
	t.Helper()
	provider, err := repo.UpsertProvider(context.Background(), biz.SupplyProvider{
		Name: name, Slug: name, Protocol: "openai",
		BaseURL: "https://" + name + ".example.com", APIKey: apiKey, Enabled: enabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	return provider
}

func chatSupplyTestOffer(t *testing.T, repo biz.SupplyRepo, modelID, providerID int64, weight int, enabled bool) *biz.SupplyOffer {
	t.Helper()
	price := chatSupplyTestPrices(t)
	offer, err := repo.UpsertOffer(context.Background(), biz.SupplyOffer{
		ModelID: modelID, ProviderID: providerID, UpstreamModel: "upstream-" + string(rune('a'+weight%26)),
		Protocols:  []string{"openai_chat_completions"},
		InputPrice: price, OutputPrice: price, CachedInputPrice: price,
		Weight: weight, MaxInputTokens: 100, MaxOutputTokens: 100, Enabled: enabled,
	})
	if err != nil {
		t.Fatal(err)
	}
	return offer
}

func chatSupplySelector(t *testing.T, repo biz.SupplyRepo) biz.ChatSupplySelector {
	t.Helper()
	selector, ok := repo.(biz.ChatSupplySelector)
	if !ok {
		t.Fatal("supply repo does not implement biz.ChatSupplySelector")
	}
	return selector
}

func TestSelectChatSupplySkipsIneligibleOffers(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	selector := chatSupplySelector(t, repo)
	ctx := context.Background()

	disabledProvider := chatSupplyTestProvider(t, repo, "chat-disabled-provider", "secret", false)
	enabledProvider := chatSupplyTestProvider(t, repo, "chat-enabled-provider", "secret", true)
	keylessProvider := chatSupplyTestProvider(t, repo, "chat-keyless-provider", "secret", true)
	if err := db.Model(&SupplyProvider{}).Where("id = ?", keylessProvider.ID).Update("api_key_encrypted", "").Error; err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		slug    string
		arrange func(modelID int64)
	}{
		{"chat-no-offer", func(int64) {}},
		{"chat-disabled-provider", func(modelID int64) { chatSupplyTestOffer(t, repo, modelID, disabledProvider.ID, 10, true) }},
		{"chat-disabled-offer", func(modelID int64) { chatSupplyTestOffer(t, repo, modelID, enabledProvider.ID, 10, false) }},
		{"chat-keyless-provider", func(modelID int64) { chatSupplyTestOffer(t, repo, modelID, keylessProvider.ID, 10, true) }},
		{"chat-zero-weight", func(modelID int64) { chatSupplyTestOffer(t, repo, modelID, enabledProvider.ID, 0, true) }},
	}
	for _, tc := range cases {
		t.Run(tc.slug, func(t *testing.T) {
			tc.arrange(chatSupplyTestModel(t, repo, tc.slug).ID)
			_, err := selector.SelectChatSupply(ctx, tc.slug, "openai_chat_completions")
			appErr := apierr.From(err)
			if appErr.Code != apierr.ModelNotAvailable {
				t.Fatalf("SelectChatSupply() error = %v, want ModelNotAvailable", err)
			}
			if appErr.Message == "" || appErr.Code.String() == "" {
				t.Fatalf("SelectChatSupply() error must be actionable, got %+v", appErr)
			}
		})
	}
}

func TestSelectChatSupplyOrdersByWeightThenOfferID(t *testing.T) {
	_, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	selector := chatSupplySelector(t, repo)
	ctx := context.Background()

	lowProvider := chatSupplyTestProvider(t, repo, "chat-low", "secret-low", true)
	highProvider := chatSupplyTestProvider(t, repo, "chat-high", "secret-high", true)

	weighted := chatSupplyTestModel(t, repo, "chat-weighted")
	chatSupplyTestOffer(t, repo, weighted.ID, lowProvider.ID, 10, true)
	highOffer := chatSupplyTestOffer(t, repo, weighted.ID, highProvider.ID, 100, true)
	target, err := selector.SelectChatSupply(ctx, weighted.Slug, "openai_chat_completions")
	if err != nil {
		t.Fatal(err)
	}
	if target.ProviderID != highProvider.ID || target.OfferID != highOffer.ID {
		t.Fatalf("target = %+v, want highest weight offer %d on provider %d", target, highOffer.ID, highProvider.ID)
	}
	if target.APIKey != "secret-high" {
		t.Fatalf("target API key = %q, want decrypted provider secret", target.APIKey)
	}
	if target.Protocol != "openai_chat_completions" || target.BaseURL != "https://chat-high.example.com" {
		t.Fatalf("target = %+v, want protocol and provider base URL", target)
	}

	tied := chatSupplyTestModel(t, repo, "chat-tied")
	firstOffer := chatSupplyTestOffer(t, repo, tied.ID, lowProvider.ID, 50, true)
	chatSupplyTestOffer(t, repo, tied.ID, highProvider.ID, 50, true)
	target, err = selector.SelectChatSupply(ctx, tied.Slug, "openai_chat_completions")
	if err != nil {
		t.Fatal(err)
	}
	if target.OfferID != firstOffer.ID || target.ProviderID != lowProvider.ID {
		t.Fatalf("tie broke to offer %d, want lowest offer ID %d", target.OfferID, firstOffer.ID)
	}
}

func TestSelectChatSupplyForProviderPinsTheRequestedSupplier(t *testing.T) {
	_, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx := context.Background()

	lowProvider := chatSupplyTestProvider(t, repo, "chat-pin-low", "secret-low", true)
	highProvider := chatSupplyTestProvider(t, repo, "chat-pin-high", "secret-high", true)
	model := chatSupplyTestModel(t, repo, "chat-pin-model")
	lowOffer := chatSupplyTestOffer(t, repo, model.ID, lowProvider.ID, 10, true)
	chatSupplyTestOffer(t, repo, model.ID, highProvider.ID, 100, true)

	target, err := repo.SelectChatSupply(ctx, model.Slug, "openai_chat_completions")
	if err != nil {
		t.Fatal(err)
	}
	if target.ProviderID != highProvider.ID {
		t.Fatalf("unpinned target provider = %d, want highest weight %d", target.ProviderID, highProvider.ID)
	}

	pinned, err := repo.SelectChatSupplyForProvider(ctx, model.Slug, "openai_chat_completions", lowProvider.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pinned.ProviderID != lowProvider.ID || pinned.OfferID != lowOffer.ID || pinned.APIKey != "secret-low" {
		t.Fatalf("pinned target = %+v, want provider %d offer %d", pinned, lowProvider.ID, lowOffer.ID)
	}

	inferred, err := repo.SelectChatSupplyForProvider(ctx, model.Slug, "", lowProvider.ID)
	if err != nil {
		t.Fatal(err)
	}
	if inferred.ProviderID != lowProvider.ID || inferred.Protocol != "openai_chat_completions" || inferred.APIKey != "secret-low" {
		t.Fatalf("empty-protocol pin = %+v, want openai_chat_completions on provider %d", inferred, lowProvider.ID)
	}
}

func TestSelectChatSupplyFiltersByProtocolAndBaseURLs(t *testing.T) {
	_, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	selector := chatSupplySelector(t, repo)
	ctx := context.Background()
	price := chatSupplyTestPrices(t)

	multiProvider, err := repo.UpsertProvider(ctx, biz.SupplyProvider{
		Slug: "chat-multi", Name: "chat-multi",
		BaseURLs: map[string]string{"openai": "https://openai.example.com", "anthropic": "https://anthropic.example.com"},
		APIKey:   "multi-secret", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	multiModel := chatSupplyTestModel(t, repo, "chat-multi-protocol")
	if _, err = repo.UpsertOffer(ctx, biz.SupplyOffer{
		ModelID: multiModel.ID, ProviderID: multiProvider.ID, UpstreamModel: "upstream-multi",
		Protocols:  []string{"openai_responses", "anthropic_messages"},
		InputPrice: price, OutputPrice: price, CachedInputPrice: price,
		Weight: 1, MaxInputTokens: 100, MaxOutputTokens: 100, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	for protocol, wantURL := range map[string]string{
		"openai_responses":   "https://openai.example.com",
		"anthropic_messages": "https://anthropic.example.com",
	} {
		target, selErr := selector.SelectChatSupply(ctx, multiModel.Slug, protocol)
		if selErr != nil {
			t.Fatal(selErr)
		}
		if target.BaseURL != wantURL || target.APIKey != "multi-secret" || target.UpstreamModel != "upstream-multi" {
			t.Fatalf("%s target = %+v, want base URL %q", protocol, target, wantURL)
		}
	}
	if _, err = selector.SelectChatSupply(ctx, multiModel.Slug, "gemini_generate_content"); apierr.From(err).Code != apierr.ModelNotAvailable {
		t.Fatalf("unbound protocol error = %v, want ModelNotAvailable", err)
	}

	// An offer that does not list the request protocol is skipped even when the
	// provider family would be compatible.
	restrictedProvider := chatSupplyTestProvider(t, repo, "chat-restricted", "secret", true)
	restrictedModel := chatSupplyTestModel(t, repo, "chat-restricted-protocol")
	if _, err = repo.UpsertOffer(ctx, biz.SupplyOffer{
		ModelID: restrictedModel.ID, ProviderID: restrictedProvider.ID, UpstreamModel: "upstream-restricted",
		Protocols:  []string{"openai_chat_completions"},
		InputPrice: price, OutputPrice: price, CachedInputPrice: price,
		Weight: 1, MaxInputTokens: 100, MaxOutputTokens: 100, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = selector.SelectChatSupply(ctx, restrictedModel.Slug, "openai_responses"); apierr.From(err).Code != apierr.ModelNotAvailable {
		t.Fatalf("offer without the request protocol error = %v, want ModelNotAvailable", err)
	}
}

func TestSelectChatSupplyHonorsExposedProtocols(t *testing.T) {
	db, port := newGatewaySupplyCostIntegrationDB(t)
	repo := port.(*supplyRepo)
	ctx := context.Background()
	provider := chatSupplyTestProvider(t, repo, "chat-exposed", "secret", true)
	model := chatSupplyTestModel(t, repo, "chat-exposed-model")
	chatSupplyTestOffer(t, repo, model.ID, provider.ID, 10, true)
	selectCases := []struct {
		name string
		call func() (*biz.ChatSupplyTarget, error)
	}{
		{"normal", func() (*biz.ChatSupplyTarget, error) {
			return repo.SelectChatSupply(ctx, model.Slug, "openai_chat_completions")
		}},
		{"pinned", func() (*biz.ChatSupplyTarget, error) {
			return repo.SelectChatSupplyForProvider(ctx, model.Slug, "openai_chat_completions", provider.ID)
		}},
		{"pinned inferred", func() (*biz.ChatSupplyTarget, error) {
			return repo.SelectChatSupplyForProvider(ctx, model.Slug, "", provider.ID)
		}},
	}
	for _, state := range []struct {
		raw     string
		allowed bool
	}{{"NULL", true}, {"'[]'", false}, {"'[\"openai_responses\"]'", false}, {"'[\"openai_chat_completions\"]'", true}} {
		if err := db.Exec("UPDATE supply_models SET exposed_protocols="+state.raw+" WHERE id=?", model.ID).Error; err != nil {
			t.Fatal(err)
		}
		for _, tc := range selectCases {
			t.Run(state.raw+"/"+tc.name, func(t *testing.T) {
				target, err := tc.call()
				if state.allowed && (err != nil || target == nil) {
					t.Fatalf("expected target: %v", err)
				}
				if !state.allowed && (target != nil || apierr.From(err).Code != apierr.ModelNotAvailable) {
					t.Fatalf("expected rejection: %v", err)
				}
			})
		}
	}
}
