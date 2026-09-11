package biz

import (
	"context"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

type supplyRepoProbe struct {
	reserveCalls int
	provider     SupplyProvider
	credentials  *SupplyProvider
	providers    []SupplyProvider
	models       []SupplyModel
}

func (r *supplyRepoProbe) ListProviders(context.Context) ([]SupplyProvider, error) {
	return r.providers, nil
}
func (r *supplyRepoProbe) UpsertProvider(_ context.Context, provider SupplyProvider) (*SupplyProvider, error) {
	r.provider = provider
	return &provider, nil
}
func (*supplyRepoProbe) CreditProvider(context.Context, int64, money.Decimal, string) (*SupplyLedgerEntry, error) {
	return nil, nil
}
func (*supplyRepoProbe) ListLedger(context.Context, int64) ([]SupplyLedgerEntry, error) {
	return nil, nil
}
func (r *supplyRepoProbe) ListModels(context.Context) ([]SupplyModel, error) {
	return r.models, nil
}
func (*supplyRepoProbe) UpsertModel(context.Context, SupplyModel) (*SupplyModel, error) {
	return nil, nil
}
func (*supplyRepoProbe) UpsertOffer(context.Context, SupplyOffer) (*SupplyOffer, error) {
	return nil, nil
}
func (r *supplyRepoProbe) Reserve(context.Context, SupplyReserveInput) (*SupplyReservation, error) {
	r.reserveCalls++
	return nil, nil
}
func (*supplyRepoProbe) Settle(context.Context, SupplySettleInput) error { return nil }
func (r *supplyRepoProbe) ProviderCredentials(context.Context, int64) (*SupplyProvider, error) {
	return r.credentials, nil
}
func (*supplyRepoProbe) ImportModels(context.Context, int64, []SupplyOffer) ([]SupplyModel, error) {
	return nil, nil
}

func TestSupplyReserveRejectsNonUUIDBeforeRepository(t *testing.T) {
	repo := &supplyRepoProbe{}
	uc := &SupplyUsecase{repo: repo}
	if _, err := uc.Reserve(context.Background(), SupplyReserveInput{APIKeyID: 2, RequestID: "not-a-uuid", Model: "m", Protocol: "openai_responses"}); err == nil {
		t.Fatal("expected validation error")
	}
	if repo.reserveCalls != 0 {
		t.Fatalf("reserve calls=%d", repo.reserveCalls)
	}
}

func TestSupplyProviderBaseURLsValidationAndLegacyInput(t *testing.T) {
	identities := NewIdentityUsecase(routingIdentityRepo{RoleAdmin})
	tests := []struct {
		name     string
		provider SupplyProvider
		wantErr  bool
	}{
		{name: "multiple", provider: SupplyProvider{Slug: "multi", Name: "Multi", BaseURLs: map[string]string{"openai": "https://1.1.1.1/openai", "anthropic": "https://1.1.1.1/anthropic"}, APIKey: "secret", Enabled: true}},
		{name: "legacy", provider: SupplyProvider{Slug: "legacy", Name: "Legacy", Protocol: "gemini", BaseURL: "https://1.1.1.1/gemini", APIKey: "secret", Enabled: true}},
		{name: "empty", provider: SupplyProvider{Slug: "empty", Name: "Empty", BaseURLs: map[string]string{}}, wantErr: true},
		{name: "explicit empty overrides legacy", provider: SupplyProvider{Slug: "empty", Name: "Empty", BaseURLs: map[string]string{}, Protocol: "openai", BaseURL: "https://1.1.1.1"}, wantErr: true},
		{name: "unknown", provider: SupplyProvider{Slug: "unknown", Name: "Unknown", BaseURLs: map[string]string{"cohere": "https://example.com"}}, wantErr: true},
		{name: "padded family", provider: SupplyProvider{Slug: "padded", Name: "Padded", BaseURLs: map[string]string{" openai": "https://1.1.1.1"}}, wantErr: true},
		{name: "unsafe", provider: SupplyProvider{Slug: "unsafe", Name: "Unsafe", BaseURLs: map[string]string{"openai": "http://127.0.0.1:8080"}}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := &supplyRepoProbe{}
			uc := &SupplyUsecase{repo: repo, identities: identities, allowedHosts: "1.1.1.1"}
			got, err := uc.UpsertProvider(context.Background(), 1, tc.provider)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected validation error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got.BaseURLs) == 0 || len(got.Protocols) == 0 {
				t.Fatalf("provider was not normalized: %+v", got)
			}
		})
	}
}

func TestProviderCatalogRequiresOpenAIBaseURL(t *testing.T) {
	identities := NewIdentityUsecase(routingIdentityRepo{RoleAdmin})
	repo := &supplyRepoProbe{credentials: &SupplyProvider{BaseURLs: map[string]string{"anthropic": "https://anthropic.example.com"}, APIKey: "secret"}}
	uc := NewSupplyUsecase(repo, identities, nil, nil)
	if _, err := uc.ProviderCatalog(context.Background(), 1, 20); err == nil {
		t.Fatal("catalog accepted a provider without an OpenAI base URL")
	}
}

func TestListCatalogModelsLimitsMembersToEnabledOffers(t *testing.T) {
	input, _ := money.ParseDecimal("1")
	repo := &supplyRepoProbe{
		providers: []SupplyProvider{{ID: 11, Enabled: true}, {ID: 12, Enabled: false}},
		models: []SupplyModel{
			{ID: 21, Slug: "enabled/model", Offers: []SupplyOffer{{ID: 31, ProviderID: 11, Enabled: true, InputPrice: input}}},
			{ID: 22, Slug: "disabled/model", Offers: []SupplyOffer{{ID: 32, ProviderID: 12, Enabled: true, InputPrice: input}, {ID: 33, ProviderID: 11, Enabled: false, InputPrice: input}}},
		},
	}
	memberUC := NewSupplyUsecase(repo, NewIdentityUsecase(routingIdentityRepo{RoleMember}), nil, nil)
	adminUC := NewSupplyUsecase(repo, NewIdentityUsecase(routingIdentityRepo{RoleAdmin}), nil, nil)

	memberCatalog, err := memberUC.ListCatalogModels(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if memberCatalog.CanManage || len(memberCatalog.Models) != 1 || len(memberCatalog.Models[0].Offers) != 1 || memberCatalog.Models[0].Offers[0].ID != 31 {
		t.Fatalf("member catalog = %#v", memberCatalog)
	}

	adminCatalog, err := adminUC.ListCatalogModels(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if !adminCatalog.CanManage || len(adminCatalog.Models) != 2 || len(adminCatalog.Models[1].Offers) != 2 {
		t.Fatalf("admin catalog = %#v", adminCatalog)
	}
}

func TestListCatalogModelsRequiresIdentity(t *testing.T) {
	uc := NewSupplyUsecase(&supplyRepoProbe{}, nil, nil, nil)
	if _, err := uc.ListCatalogModels(context.Background(), 1); err == nil {
		t.Fatal("expected non-member catalog read to be denied")
	}
}
