package biz

import (
	"context"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type modelAccessCatalogStub struct {
	models []*CatalogModel
}

func (s *modelAccessCatalogStub) List(context.Context, ModelFilter) ([]*CatalogModel, error) {
	return append([]*CatalogModel(nil), s.models...), nil
}

func (s *modelAccessCatalogStub) Get(_ context.Context, slug string) (*CatalogModel, error) {
	for _, model := range s.models {
		if model != nil && model.Slug == slug {
			return model, nil
		}
	}
	return nil, nil
}

func (s *modelAccessCatalogStub) Top(context.Context, string, int) ([]*CatalogModel, error) {
	return nil, nil
}

type modelAccessRepoStub struct {
	virtual      []*VirtualModel
	entitlements []WorkspaceModelEntitlement
	upserted     *WorkspaceModelEntitlement
	deleted      bool
	missingWS    bool
}

type modelToolBindingRepoStub struct {
	bindings []ModelToolBinding
}

func (s *modelToolBindingRepoStub) List(context.Context) ([]ModelToolBinding, error) {
	return append([]ModelToolBinding(nil), s.bindings...), nil
}
func (s *modelToolBindingRepoStub) IsEnabled(_ context.Context, modelSlug, toolType string) (bool, error) {
	for _, binding := range s.bindings {
		if binding.ModelSlug == modelSlug && binding.ToolType == toolType {
			return true, nil
		}
	}
	return false, nil
}
func (s *modelToolBindingRepoStub) SetEnabled(_ context.Context, modelSlug, toolType string, enabled bool) error {
	next := make([]ModelToolBinding, 0, len(s.bindings)+1)
	for _, binding := range s.bindings {
		if binding.ModelSlug != modelSlug || binding.ToolType != toolType {
			next = append(next, binding)
		}
	}
	if enabled {
		next = append(next, ModelToolBinding{ModelSlug: modelSlug, ToolType: toolType})
	}
	s.bindings = next
	return nil
}

func (s *modelAccessRepoStub) ListVirtualModels(context.Context) ([]*VirtualModel, error) {
	return append([]*VirtualModel(nil), s.virtual...), nil
}

func (s *modelAccessRepoStub) GetVirtualModel(_ context.Context, slug string) (*VirtualModel, error) {
	for _, model := range s.virtual {
		if model != nil && model.Model != nil && model.Model.Slug == slug {
			return model, nil
		}
	}
	return nil, nil
}

func (s *modelAccessRepoStub) ListEntitlements(_ context.Context, workspaceID int64) ([]WorkspaceModelEntitlement, error) {
	out := make([]WorkspaceModelEntitlement, 0)
	for _, entitlement := range s.entitlements {
		if entitlement.WorkspaceID == workspaceID {
			out = append(out, entitlement)
		}
	}
	return out, nil
}

func (s *modelAccessRepoStub) WorkspaceExists(context.Context, int64) (bool, error) {
	return !s.missingWS, nil
}

func (s *modelAccessRepoStub) UpsertEntitlement(_ context.Context, entitlement WorkspaceModelEntitlement) (*WorkspaceModelEntitlement, error) {
	s.upserted = &entitlement
	return &entitlement, nil
}

func (s *modelAccessRepoStub) DeleteEntitlement(context.Context, int64, string, string) error {
	s.deleted = true
	return nil
}

type modelAccessCacheStub struct {
	workspaceID int64
	refreshErr  error
}

func (s *modelAccessCacheStub) OnAPIKeyChange(context.Context, int64)    {}
func (s *modelAccessCacheStub) OnWorkspaceChange(context.Context, int64) {}
func (s *modelAccessCacheStub) RefreshWorkspace(_ context.Context, workspaceID int64) error {
	s.workspaceID = workspaceID
	return s.refreshErr
}
func (s *modelAccessCacheStub) HydrateBySecretHash(context.Context, string) (int64, bool, error) {
	return 0, false, nil
}
func (s *modelAccessCacheStub) DeleteByHashes(context.Context, int64, []string) {}
func (s *modelAccessCacheStub) HydrateAll(context.Context) (int, error)         { return 0, nil }

func TestModelAccessResolverRequiresGrantForRestrictedVirtualModel(t *testing.T) {
	catalog := &modelAccessCatalogStub{models: []*CatalogModel{{
		Slug: "gpt-public", Status: "live", BillingUnit: "per_1m_tokens",
		APIProtocols: []string{APIProtocolOpenAIChatCompletions}, ModalityOutput: []string{"text"},
	}}}
	repo := &modelAccessRepoStub{
		virtual: []*VirtualModel{{
			Model: &CatalogModel{Slug: "apigo/private-reasoner", Family: "ApiGo", Status: "preview", BillingUnit: "per_execution",
				APIProtocols: []string{APIProtocolOpenAIChatCompletions}, ModalityOutput: []string{"text"}},
			DefaultVisibility: ModelVisibilityRestricted,
		}},
		entitlements: []WorkspaceModelEntitlement{{
			WorkspaceID: 11, ModelSlug: "apigo/private-reasoner", Effect: ModelEntitlementAllow,
			Source: ModelEntitlementSourceManual,
		}},
	}
	resolver := NewModelAccessResolver(catalog, repo, &modelToolBindingRepoStub{})

	allowed, defaultSlug, err := resolver.VisibleChatModels(context.Background(), 11)
	if err != nil {
		t.Fatal(err)
	}
	if len(allowed) != 2 || allowed[0].Slug != "gpt-public" || allowed[1].Slug != "apigo/private-reasoner" {
		t.Fatalf("allowed models = %#v", allowed)
	}
	if defaultSlug != "gpt-public" {
		t.Fatalf("default = %q, want public provider model", defaultSlug)
	}

	denied, _, err := resolver.VisibleChatModels(context.Background(), 12)
	if err != nil {
		t.Fatal(err)
	}
	if len(denied) != 1 || denied[0].Slug != "gpt-public" {
		t.Fatalf("ungranted models = %#v", denied)
	}
	if ok, err := resolver.IsAuthorized(context.Background(), 12, "apigo/private-reasoner"); err != nil || ok {
		t.Fatalf("IsAuthorized = %v, %v; want false, nil", ok, err)
	}
}

func TestModelAccessResolverProjectsAuthorizedVirtualModelsIntoWorkspaceCatalog(t *testing.T) {
	repo := &modelAccessRepoStub{
		virtual: []*VirtualModel{{
			Model: &CatalogModel{
				Slug: "apigo/private-reasoner", Family: "ApiGo", Status: "preview", BillingUnit: "per_execution",
				Capabilities: []string{"chat", "reasoning"}, ContextWindow: 128000,
			},
			DefaultVisibility: ModelVisibilityRestricted,
		}},
		entitlements: []WorkspaceModelEntitlement{{
			WorkspaceID: 11, ModelSlug: "apigo/private-reasoner", Effect: ModelEntitlementAllow,
			Source: ModelEntitlementSourceManual,
		}},
	}
	resolver := NewModelAccessResolver(&modelAccessCatalogStub{}, repo, &modelToolBindingRepoStub{})

	models, err := resolver.AuthorizedVirtualModels(context.Background(), 11, ModelFilter{
		Families: []string{"apigo"}, Capabilities: []string{"reasoning"}, Query: "private",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].Slug != "apigo/private-reasoner" {
		t.Fatalf("authorized virtual models = %#v", models)
	}

	models, err = resolver.AuthorizedVirtualModels(context.Background(), 11, ModelFilter{Statuses: []string{"live"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 0 {
		t.Fatalf("explicit live filter must exclude preview model: %#v", models)
	}

	models, err = resolver.AuthorizedVirtualModels(context.Background(), 12, ModelFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 0 {
		t.Fatalf("ungranted workspace leaked virtual models: %#v", models)
	}
}

func TestModelAccessResolverGetsOnlyAuthorizedVirtualModelDetail(t *testing.T) {
	repo := &modelAccessRepoStub{
		virtual: []*VirtualModel{{
			Model:             &CatalogModel{Slug: "apigo/private-reasoner", Status: "preview"},
			DefaultVisibility: ModelVisibilityRestricted,
		}},
		entitlements: []WorkspaceModelEntitlement{{
			WorkspaceID: 11, ModelSlug: "apigo/private-reasoner", Effect: ModelEntitlementAllow,
		}},
	}
	resolver := NewModelAccessResolver(&modelAccessCatalogStub{}, repo, &modelToolBindingRepoStub{})

	model, err := resolver.AuthorizedVirtualModel(context.Background(), 11, "apigo/private-reasoner")
	if err != nil || model == nil || model.Slug != "apigo/private-reasoner" {
		t.Fatalf("authorized detail = %#v, %v", model, err)
	}
	model, err = resolver.AuthorizedVirtualModel(context.Background(), 12, "apigo/private-reasoner")
	if err != nil || model != nil {
		t.Fatalf("ungranted detail = %#v, %v; want nil, nil", model, err)
	}
}

func TestModelEntitlementUsecaseUpsertRefreshesWorkspaceSnapshots(t *testing.T) {
	repo := &modelAccessRepoStub{virtual: []*VirtualModel{{
		Model: &CatalogModel{Slug: "apigo/private-reasoner", Status: "preview"}, DefaultVisibility: ModelVisibilityRestricted,
	}}}
	cache := &modelAccessCacheStub{}
	uc := NewModelEntitlementUsecase(repo, cache, log.DefaultLogger)

	item, err := uc.Set(context.Background(), WorkspaceModelEntitlement{
		WorkspaceID: 42, ModelSlug: " apigo/private-reasoner ", Effect: ModelEntitlementAllow,
		Source: ModelEntitlementSourceManual,
	})
	if err != nil {
		t.Fatal(err)
	}
	if item.ModelSlug != "apigo/private-reasoner" || item.Effect != ModelEntitlementAllow || item.Source != ModelEntitlementSourceManual {
		t.Fatalf("item = %#v", item)
	}
	if repo.upserted == nil || cache.workspaceID != 42 {
		t.Fatalf("upsert=%#v refreshed=%d", repo.upserted, cache.workspaceID)
	}
}

func TestModelEntitlementUsecaseRejectsMissingWorkspaceForListAndDelete(t *testing.T) {
	uc := NewModelEntitlementUsecase(&modelAccessRepoStub{missingWS: true}, &modelAccessCacheStub{}, log.DefaultLogger)
	if _, err := uc.List(context.Background(), 42); err == nil {
		t.Fatal("List accepted a missing workspace")
	}
	if err := uc.Delete(context.Background(), 42, "apigo/private-reasoner", ModelEntitlementSourceManual); err == nil {
		t.Fatal("Delete accepted a missing workspace")
	}
}

func TestResolveEntitlementDenyWins(t *testing.T) {
	grants := []WorkspaceModelEntitlement{
		{Effect: ModelEntitlementAllow},
		{Effect: ModelEntitlementDeny},
	}
	if got := ResolveModelEntitlement(ModelVisibilityPublic, grants); got {
		t.Fatal("deny must override public visibility and grants")
	}
}
