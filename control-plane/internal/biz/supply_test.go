package biz

import (
	"context"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

type supplyRepoProbe struct {
	reserveCalls      int
	provider          SupplyProvider
	credentials       *SupplyProvider
	providers         []SupplyProvider
	models            []SupplyModel
	model             SupplyModel
	offers            int64
	offer             SupplyOffer
	imported          []SupplyImportEntry
	keyModelsAllUsers bool
	ledger            int64
	reservations      int64
	deleted           string
	offerEnabled      *bool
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
func (*supplyRepoProbe) AdjustProvider(context.Context, int64, money.Decimal, string) (*SupplyLedgerEntry, error) {
	return nil, nil
}
func (*supplyRepoProbe) ListLedger(context.Context, int64) ([]SupplyLedgerEntry, error) {
	return nil, nil
}
func (r *supplyRepoProbe) ListModels(context.Context) ([]SupplyModel, error) {
	return r.models, nil
}
func (r *supplyRepoProbe) GetModel(_ context.Context, id int64) (*SupplyModel, error) {
	for i := range r.models {
		if r.models[i].ID == id {
			return &r.models[i], nil
		}
	}
	return nil, apierr.New(apierr.ResourceNotFound, "model not found")
}
func (r *supplyRepoProbe) UpsertModel(_ context.Context, model SupplyModel) (*SupplyModel, error) {
	r.model = model
	return &model, nil
}
func (r *supplyRepoProbe) UpsertOffer(_ context.Context, offer SupplyOffer) (*SupplyOffer, error) {
	r.offer = offer
	return &offer, nil
}
func (r *supplyRepoProbe) SetOfferEnabled(_ context.Context, id int64, enabled bool) (*SupplyOffer, error) {
	r.offerEnabled = &enabled
	return &SupplyOffer{ID: id, Enabled: enabled}, nil
}
func (r *supplyRepoProbe) CountProviderOffers(context.Context, int64) (int64, error) {
	return r.offers, nil
}
func (r *supplyRepoProbe) CountProviderLedger(context.Context, int64) (int64, error) {
	return r.ledger, nil
}
func (r *supplyRepoProbe) CountModelOffers(context.Context, int64) (int64, error) {
	return r.offers, nil
}
func (r *supplyRepoProbe) CountOfferReservations(context.Context, int64) (int64, error) {
	return r.reservations, nil
}
func (r *supplyRepoProbe) DeleteProvider(_ context.Context, id int64) error {
	r.deleted = "provider"
	return nil
}
func (r *supplyRepoProbe) DeleteModel(_ context.Context, id int64) error {
	r.deleted = "model"
	return nil
}
func (r *supplyRepoProbe) DeleteOffer(_ context.Context, id int64) error {
	r.deleted = "offer"
	return nil
}
func (r *supplyRepoProbe) Reserve(context.Context, SupplyReserveInput) (*SupplyReservation, error) {
	r.reserveCalls++
	return nil, nil
}
func (*supplyRepoProbe) Settle(context.Context, SupplySettleInput) error { return nil }
func (r *supplyRepoProbe) ProviderCredentials(context.Context, int64) (*SupplyProvider, error) {
	return r.credentials, nil
}
func (r *supplyRepoProbe) ImportModels(_ context.Context, _ int64, entries []SupplyImportEntry) ([]SupplyModel, error) {
	r.imported = entries
	return nil, nil
}

func (r *supplyRepoProbe) KeyModels(_ context.Context, _, _ int64, allUsers bool) ([]SupplyKeyModel, error) {
	r.keyModelsAllUsers = allUsers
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

func TestSupplySettleRejectsNegativeTTLBucketsForAnyContract(t *testing.T) {
	uc := &SupplyUsecase{repo: &supplyRepoProbe{}}
	for _, field := range []string{"30m", "12h"} {
		in := SupplySettleInput{Outcome: SupplyOutcomeSucceeded}
		if field == "30m" {
			in.CacheWrite30mTokens = -1
		} else {
			in.CacheWrite12hTokens = -1
		}
		if err := uc.Settle(context.Background(), in); err == nil {
			t.Fatalf("negative %s bucket accepted", field)
		}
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
		{name: "credentials", provider: SupplyProvider{Slug: "unsafe", Name: "Unsafe", BaseURLs: map[string]string{"openai": "https://user:pass@1.1.1.1"}}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repo := &supplyRepoProbe{}
			uc := &SupplyUsecase{repo: repo, identities: identities}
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

func TestUpsertProviderNormalizesAndValidatesVendor(t *testing.T) {
	identities := NewIdentityUsecase(routingIdentityRepo{RoleAdmin})
	base := SupplyProvider{Slug: "vendor-test", Name: "Vendor Test", BaseURLs: map[string]string{"openai": "https://1.1.1.1"}, APIKey: "secret", Enabled: true}

	// A blank vendor normalizes to custom instead of wiping the stored value.
	repo := &supplyRepoProbe{}
	uc := &SupplyUsecase{repo: repo, identities: identities}
	if _, err := uc.UpsertProvider(context.Background(), 1, base); err != nil {
		t.Fatal(err)
	}
	if repo.provider.Vendor != "custom" {
		t.Fatalf("blank vendor = %q", repo.provider.Vendor)
	}

	// A template key is preserved; whitespace is trimmed.
	repo = &supplyRepoProbe{}
	uc = &SupplyUsecase{repo: repo, identities: identities}
	withVendor := base
	withVendor.Vendor = " deepseek "
	if _, err := uc.UpsertProvider(context.Background(), 1, withVendor); err != nil {
		t.Fatal(err)
	}
	if repo.provider.Vendor != "deepseek" {
		t.Fatalf("template vendor = %q", repo.provider.Vendor)
	}

	// Invalid characters and overlong values are rejected.
	for _, vendor := range []string{"OpenAI", "with_underscore", strings.Repeat("a", 65)} {
		repo = &supplyRepoProbe{}
		uc = &SupplyUsecase{repo: repo, identities: identities}
		invalid := base
		invalid.Vendor = vendor
		if _, err := uc.UpsertProvider(context.Background(), 1, invalid); err == nil {
			t.Fatalf("vendor %q accepted", vendor)
		}
	}
}

func TestUpsertModelPreservesModalitiesWhenOmitted(t *testing.T) {
	identities := NewIdentityUsecase(routingIdentityRepo{RoleAdmin})
	price, _ := money.ParseDecimal("1")
	base := func() SupplyModel {
		return SupplyModel{ID: 21, Slug: "vision/model", DisplayName: "Vision", EmployeeInputPrice: &price, EmployeeOutputPrice: &price, EmployeeCachedInputPrice: &price}
	}

	// An omitted modality list keeps the stored modalities on update.
	repo := &supplyRepoProbe{models: []SupplyModel{{ID: 21, Slug: "vision/model", Modalities: []string{"text", "image"}}}}
	uc := &SupplyUsecase{repo: repo, identities: identities}
	if _, err := uc.UpsertModel(context.Background(), 1, base()); err != nil {
		t.Fatal(err)
	}
	if len(repo.model.Modalities) != 2 || repo.model.Modalities[1] != "image" {
		t.Fatalf("omitted modalities = %v", repo.model.Modalities)
	}

	// An explicit empty list resets to text-only.
	repo = &supplyRepoProbe{models: []SupplyModel{{ID: 21, Slug: "vision/model", Modalities: []string{"text", "image"}}}}
	uc = &SupplyUsecase{repo: repo, identities: identities}
	explicit := base()
	explicit.Modalities = []string{}
	if _, err := uc.UpsertModel(context.Background(), 1, explicit); err != nil {
		t.Fatal(err)
	}
	if len(repo.model.Modalities) != 1 || repo.model.Modalities[0] != "text" {
		t.Fatalf("explicit empty modalities = %v", repo.model.Modalities)
	}

	// A new model without modalities defaults to text-only.
	repo = &supplyRepoProbe{}
	uc = &SupplyUsecase{repo: repo, identities: identities}
	created := base()
	created.ID = 0
	if _, err := uc.UpsertModel(context.Background(), 1, created); err != nil {
		t.Fatal(err)
	}
	if len(repo.model.Modalities) != 1 || repo.model.Modalities[0] != "text" {
		t.Fatalf("new model modalities = %v", repo.model.Modalities)
	}
}

func TestUpsertModelValidatesContextWindow(t *testing.T) {
	identities := NewIdentityUsecase(routingIdentityRepo{RoleAdmin})
	price, _ := money.ParseDecimal("1")
	base := func(window int64) SupplyModel {
		return SupplyModel{Slug: "vision/model", DisplayName: "Vision", ContextWindow: window, EmployeeInputPrice: &price, EmployeeOutputPrice: &price, EmployeeCachedInputPrice: &price}
	}

	for _, window := range SupplyContextWindowChoices {
		repo := &supplyRepoProbe{}
		uc := &SupplyUsecase{repo: repo, identities: identities}
		if _, err := uc.UpsertModel(context.Background(), 1, base(window)); err != nil {
			t.Fatalf("context_window %d rejected: %v", window, err)
		}
		if repo.model.ContextWindow != window {
			t.Fatalf("stored context_window = %d, want %d", repo.model.ContextWindow, window)
		}
	}

	repo := &supplyRepoProbe{}
	uc := &SupplyUsecase{repo: repo, identities: identities}
	if _, err := uc.UpsertModel(context.Background(), 1, base(12345)); err == nil {
		t.Fatal("non-preset context_window accepted")
	}
}

func TestDeleteProviderBlockedByOffersAndLedger(t *testing.T) {
	identities := NewIdentityUsecase(routingIdentityRepo{RoleAdmin})

	repo := &supplyRepoProbe{offers: 2}
	uc := &SupplyUsecase{repo: repo, identities: identities}
	if err := uc.DeleteProvider(context.Background(), 1, 9); err == nil || repo.deleted != "" {
		t.Fatalf("provider with offers deleted: err=%v deleted=%q", err, repo.deleted)
	}

	repo = &supplyRepoProbe{ledger: 1}
	uc = &SupplyUsecase{repo: repo, identities: identities}
	if err := uc.DeleteProvider(context.Background(), 1, 9); err == nil || repo.deleted != "" {
		t.Fatalf("provider with ledger deleted: err=%v deleted=%q", err, repo.deleted)
	}

	repo = &supplyRepoProbe{}
	uc = &SupplyUsecase{repo: repo, identities: identities}
	if err := uc.DeleteProvider(context.Background(), 1, 9); err != nil || repo.deleted != "provider" {
		t.Fatalf("clean provider delete: err=%v deleted=%q", err, repo.deleted)
	}
}

func TestDeleteModelBlockedByOffers(t *testing.T) {
	identities := NewIdentityUsecase(routingIdentityRepo{RoleAdmin})

	repo := &supplyRepoProbe{offers: 1}
	uc := &SupplyUsecase{repo: repo, identities: identities}
	if err := uc.DeleteModel(context.Background(), 1, 9); err == nil || repo.deleted != "" {
		t.Fatalf("model with offers deleted: err=%v deleted=%q", err, repo.deleted)
	}

	repo = &supplyRepoProbe{}
	uc = &SupplyUsecase{repo: repo, identities: identities}
	if err := uc.DeleteModel(context.Background(), 1, 9); err != nil || repo.deleted != "model" {
		t.Fatalf("clean model delete: err=%v deleted=%q", err, repo.deleted)
	}
}

func TestDeleteOfferBlockedByReservations(t *testing.T) {
	identities := NewIdentityUsecase(routingIdentityRepo{RoleAdmin})

	repo := &supplyRepoProbe{reservations: 1}
	uc := &SupplyUsecase{repo: repo, identities: identities}
	if err := uc.DeleteOffer(context.Background(), 1, 9); err == nil || repo.deleted != "" {
		t.Fatalf("offer with reservations deleted: err=%v deleted=%q", err, repo.deleted)
	}

	repo = &supplyRepoProbe{}
	uc = &SupplyUsecase{repo: repo, identities: identities}
	if err := uc.DeleteOffer(context.Background(), 1, 9); err != nil || repo.deleted != "offer" {
		t.Fatalf("clean offer delete: err=%v deleted=%q", err, repo.deleted)
	}
}

// TestSupplyOfferUpsertIsLastWriteWins proves console offer writes carry no
// client version: a second write built from stale form data still succeeds
// and fully overwrites the stored row.
func TestSupplyOfferUpsertIsLastWriteWins(t *testing.T) {
	repo := &supplyRepoProbe{credentials: &SupplyProvider{BaseURLs: map[string]string{"openai": "https://1.1.1.1"}}}
	uc := &SupplyUsecase{repo: repo, identities: NewIdentityUsecase(routingIdentityRepo{RoleAdmin})}
	price := func(v string) money.Decimal {
		d, _ := money.ParseDecimal(v)
		return d
	}
	base := SupplyOffer{
		ID:             11,
		ModelID:        2,
		ProviderID:     3,
		UpstreamModel:  "gpt-5",
		InputPrice:     price("1"),
		OutputPrice:    price("2"),
		MaxInputTokens: 1024, MaxOutputTokens: 512,
		Weight:  1,
		Enabled: true,
	}
	if _, err := uc.UpsertOffer(context.Background(), 1, base); err != nil {
		t.Fatal(err)
	}
	stale := base
	stale.Weight = 7
	stale.InputPrice = price("3")
	if _, err := uc.UpsertOffer(context.Background(), 1, stale); err != nil {
		t.Fatal(err)
	}
	if repo.offer.Weight != 7 || repo.offer.InputPrice.String() != "3" {
		t.Fatalf("offer=%+v", repo.offer)
	}
}

// TestSupplyOfferUpsertDerivesProtocols proves the stored set is the provider's
// URL-derived full set, optionally narrowed by a client-supplied subset;
// embedding-named models default to embeddings only and selections the
// provider cannot serve are rejected.
func TestSupplyOfferUpsertDerivesProtocols(t *testing.T) {
	price := func(v string) money.Decimal {
		d, _ := money.ParseDecimal(v)
		return d
	}
	offer := func(upstream string, protocols ...string) SupplyOffer {
		return SupplyOffer{
			ModelID: 2, ProviderID: 3, UpstreamModel: upstream,
			Protocols:      protocols,
			InputPrice:     price("1"),
			OutputPrice:    price("2"),
			MaxInputTokens: 1024, MaxOutputTokens: 512,
			Weight: 1, Enabled: true,
		}
	}
	repo := &supplyRepoProbe{credentials: &SupplyProvider{BaseURLs: map[string]string{"openai": "https://1.1.1.1", "anthropic": "https://1.1.1.2"}}}
	uc := &SupplyUsecase{repo: repo, identities: NewIdentityUsecase(routingIdentityRepo{RoleAdmin})}

	// Empty client list keeps the full derived set (legacy behavior).
	if _, err := uc.UpsertOffer(context.Background(), 1, offer("gpt-5")); err != nil {
		t.Fatal(err)
	}
	want := []string{"openai_chat_completions", "openai_responses", "openai_embeddings", "anthropic_messages"}
	if strings.Join(repo.offer.Protocols, ",") != strings.Join(want, ",") {
		t.Fatalf("derived=%v want=%v", repo.offer.Protocols, want)
	}

	// A valid subset narrows the stored set, and a foreign protocol in the
	// selection is filtered out rather than stored.
	if _, err := uc.UpsertOffer(context.Background(), 1, offer("gpt-5", "anthropic_messages", "gemini_generate_content")); err != nil {
		t.Fatal(err)
	}
	if strings.Join(repo.offer.Protocols, ",") != "anthropic_messages" {
		t.Fatalf("narrowed=%v", repo.offer.Protocols)
	}

	// A selection disjoint from the served set is rejected.
	if _, err := uc.UpsertOffer(context.Background(), 1, offer("gpt-5", "gemini_generate_content")); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("err=%v", err)
	}

	// Embedding narrowing still wins for embedding-named models.
	if _, err := uc.UpsertOffer(context.Background(), 1, offer("Text-Embedding-3-Large")); err != nil {
		t.Fatal(err)
	}
	if len(repo.offer.Protocols) != 1 || repo.offer.Protocols[0] != "openai_embeddings" {
		t.Fatalf("embedding derived=%v", repo.offer.Protocols)
	}
	if _, err := uc.UpsertOffer(context.Background(), 1, offer("Text-Embedding-3-Large", "openai_chat_completions", "openai_embeddings")); err != nil {
		t.Fatal(err)
	}
	if strings.Join(repo.offer.Protocols, ",") != "openai_chat_completions,openai_embeddings" {
		t.Fatalf("explicit capabilities changed during offer edit: %v", repo.offer.Protocols)
	}

	// A provider without any base URL cannot produce a valid protocol set.
	repo = &supplyRepoProbe{credentials: &SupplyProvider{}}
	uc = &SupplyUsecase{repo: repo, identities: NewIdentityUsecase(routingIdentityRepo{RoleAdmin})}
	if _, err := uc.UpsertOffer(context.Background(), 1, offer("gpt-5")); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("err=%v", err)
	}
}

// TestSupplyKeyModelsScope proves members only see their own key catalogs
// while admins resolve an all-users scope.
func TestSupplyKeyModelsScope(t *testing.T) {
	repo := &supplyRepoProbe{}
	member := &SupplyUsecase{repo: repo, identities: NewIdentityUsecase(routingIdentityRepo{RoleMember})}
	if _, err := member.KeyModels(context.Background(), 1, 5); err != nil {
		t.Fatal(err)
	}
	if repo.keyModelsAllUsers {
		t.Fatal("member scope must not be all-users")
	}
	admin := &SupplyUsecase{repo: repo, identities: NewIdentityUsecase(routingIdentityRepo{RoleAdmin})}
	if _, err := admin.KeyModels(context.Background(), 1, 5); err != nil {
		t.Fatal(err)
	}
	if !repo.keyModelsAllUsers {
		t.Fatal("admin scope must be all-users")
	}
}

// TestSupplyImportDerivesProtocols exercises the legacy manual batch import.
func TestSupplyImportDerivesProtocols(t *testing.T) {
	repo := &supplyRepoProbe{credentials: &SupplyProvider{BaseURLs: map[string]string{"openai": "https://1.1.1.1"}}}
	uc := &SupplyUsecase{repo: repo, identities: NewIdentityUsecase(routingIdentityRepo{RoleAdmin})}
	price := func(v string) money.Decimal {
		d, _ := money.ParseDecimal(v)
		return d
	}
	entries := []SupplyImportEntry{
		// An empty selection keeps the full derived set.
		{SupplyOffer: SupplyOffer{ModelID: 2, UpstreamModel: "gpt-5", InputPrice: price("1"), OutputPrice: price("2"), MaxInputTokens: 1024, MaxOutputTokens: 512, Weight: 1, Enabled: true}},
		// A valid subset narrows the stored set, and a foreign protocol in
		// the selection is filtered out rather than stored.
		{SupplyOffer: SupplyOffer{ModelID: 4, UpstreamModel: "gpt-5-mini", Protocols: []string{"openai_responses", "gemini_generate_content"}, InputPrice: price("1"), OutputPrice: price("2"), MaxInputTokens: 1024, MaxOutputTokens: 512, Weight: 1, Enabled: true}},
		{SupplyOffer: SupplyOffer{ModelID: 3, UpstreamModel: "text-embedding-3-small", InputPrice: price("0"), OutputPrice: price("0"), MaxInputTokens: 8192, MaxOutputTokens: 512, Weight: 1, Enabled: true}},
		// Slug entries let the importer create-or-reuse the logical model.
		{SupplyOffer: SupplyOffer{UpstreamModel: "gpt-5", InputPrice: price("1"), OutputPrice: price("2"), MaxInputTokens: 1024, MaxOutputTokens: 512, Weight: 1, Enabled: true}, ModelSlug: " gpt-5 ", ModelDisplayName: "  "},
	}
	if _, err := uc.ImportModels(context.Background(), 1, 7, entries); err != nil {
		t.Fatal(err)
	}
	if len(repo.imported) != 4 {
		t.Fatalf("imported=%v", repo.imported)
	}
	want := []string{"openai_chat_completions", "openai_responses", "openai_embeddings"}
	if strings.Join(repo.imported[0].Protocols, ",") != strings.Join(want, ",") {
		t.Fatalf("chat derived=%v", repo.imported[0].Protocols)
	}
	if strings.Join(repo.imported[1].Protocols, ",") != "openai_responses" {
		t.Fatalf("narrowed=%v", repo.imported[1].Protocols)
	}
	if len(repo.imported[2].Protocols) != 1 || repo.imported[2].Protocols[0] != "openai_embeddings" {
		t.Fatalf("embedding derived=%v", repo.imported[2].Protocols)
	}
	if repo.imported[0].ProviderID != 7 {
		t.Fatalf("provider=%d", repo.imported[0].ProviderID)
	}
	if repo.imported[3].ModelSlug != "gpt-5" || repo.imported[3].ModelDisplayName != "gpt-5" {
		t.Fatalf("slug entry normalized: %q %q", repo.imported[3].ModelSlug, repo.imported[3].ModelDisplayName)
	}
	// A selection disjoint from the served set rejects the whole import and
	// never reaches the repository.
	repo.imported = nil
	disjoint := []SupplyImportEntry{{SupplyOffer: SupplyOffer{ModelID: 5, UpstreamModel: "gpt-5", Protocols: []string{"anthropic_messages"}, InputPrice: price("1"), OutputPrice: price("2"), MaxInputTokens: 1024, MaxOutputTokens: 512, Weight: 1, Enabled: true}}}
	if _, err := uc.ImportModels(context.Background(), 1, 7, disjoint); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("err=%v", err)
	}
	if repo.imported != nil {
		t.Fatalf("disjoint selection reached the repository: %v", repo.imported)
	}
	// An entry without model_id and model_slug is rejected.
	unbound := []SupplyImportEntry{{SupplyOffer: SupplyOffer{UpstreamModel: "gpt-5", InputPrice: price("1"), OutputPrice: price("2"), MaxInputTokens: 1024, MaxOutputTokens: 512, Weight: 1, Enabled: true}}}
	if _, err := uc.ImportModels(context.Background(), 1, 7, unbound); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("err=%v", err)
	}
}
