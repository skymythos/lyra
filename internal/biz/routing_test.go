package biz

import (
	"context"
	"errors"
	"io"
	"sort"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// --- fakes ---

// routingFakeRepo is an in-memory RoutingPolicyRepo.
type routingFakeRepo struct {
	policies  map[int64]*RoutingPolicy
	bindings  map[int64]int64 // apiKeyID -> policyID
	listErr   error
	updateNil bool
}

func newRoutingFakeRepo() *routingFakeRepo {
	return &routingFakeRepo{policies: map[int64]*RoutingPolicy{}, bindings: map[int64]int64{}}
}

func (r *routingFakeRepo) Get(_ context.Context, workspaceID, policyID int64) (*RoutingPolicy, error) {
	p := r.policies[policyID]
	if p == nil || p.WorkspaceID != workspaceID {
		return nil, nil
	}
	return p, nil
}

func (r *routingFakeRepo) ListByWorkspace(_ context.Context, workspaceID int64, filter RoutingPolicyFilter, offset, limit int) ([]*RoutingPolicy, int64, error) {
	var out []*RoutingPolicy
	for _, p := range r.policies {
		if p.WorkspaceID == workspaceID &&
			(filter.Status == "" || p.Status == filter.Status) &&
			(filter.Query == "" || strings.Contains(strings.ToLower(p.Name), strings.ToLower(filter.Query))) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	total := int64(len(out))
	if limit > 0 {
		start := min(offset, len(out))
		end := min(start+limit, len(out))
		out = out[start:end]
	}
	return out, total, nil
}

func (r *routingFakeRepo) Create(_ context.Context, p *RoutingPolicy, apiKeyIDs []int64) (*RoutingPolicy, error) {
	r.policies[p.ID] = p
	for _, apiKeyID := range apiKeyIDs {
		r.bindings[apiKeyID] = p.ID
	}
	return p, nil
}

func (r *routingFakeRepo) Update(_ context.Context, p *RoutingPolicy, apiKeyIDs []int64) (*RoutingPolicy, error) {
	if r.updateNil {
		return nil, nil
	}
	r.policies[p.ID] = p
	for apiKeyID, policyID := range r.bindings {
		if policyID == p.ID {
			delete(r.bindings, apiKeyID)
		}
	}
	for _, apiKeyID := range apiKeyIDs {
		r.bindings[apiKeyID] = p.ID
	}
	return p, nil
}

func (r *routingFakeRepo) SetStatus(_ context.Context, workspaceID, policyID int64, status string) (*RoutingPolicy, error) {
	p := r.policies[policyID]
	p.Status = status
	return p, nil
}

func (r *routingFakeRepo) Delete(_ context.Context, workspaceID, policyID int64) error {
	delete(r.policies, policyID)
	for k, v := range r.bindings {
		if v == policyID {
			delete(r.bindings, k)
		}
	}
	return nil
}

func (r *routingFakeRepo) Bind(_ context.Context, workspaceID, policyID, apiKeyID int64) error {
	r.bindings[apiKeyID] = policyID
	return nil
}

func (r *routingFakeRepo) Unbind(_ context.Context, workspaceID, policyID, apiKeyID int64) error {
	if policyID == 0 || r.bindings[apiKeyID] == policyID {
		delete(r.bindings, apiKeyID)
	}
	return nil
}

func (r *routingFakeRepo) GetPolicyForAPIKey(_ context.Context, apiKeyID int64) (*RoutingPolicy, error) {
	pid, ok := r.bindings[apiKeyID]
	if !ok {
		return nil, nil
	}
	return r.policies[pid], nil
}

func (r *routingFakeRepo) ListAPIKeysForPolicy(_ context.Context, workspaceID, policyID int64) ([]int64, error) {
	if r.listErr != nil {
		return nil, r.listErr
	}
	var out []int64
	for k, v := range r.bindings {
		if v == policyID {
			out = append(out, k)
		}
	}
	return out, nil
}

func TestRoutingDeleteRefreshesWorkspaceWithoutEnumeratingBindings(t *testing.T) {
	uc, repo, cache := newRoutingUC(t)
	repo.policies[9] = &RoutingPolicy{ID: 9, WorkspaceID: rtWS}
	repo.listErr = errors.New("binding lookup failed")

	err := uc.Delete(context.Background(), rtUser, rtWS, 9)
	if err != nil {
		t.Fatalf("Delete error = %v", err)
	}
	if repo.policies[9] != nil {
		t.Fatal("policy was not deleted")
	}
	if len(cache.workspaceHydrated) != 1 || cache.workspaceHydrated[0] != rtWS {
		t.Fatalf("workspace hydrate = %v, want [%d]", cache.workspaceHydrated, rtWS)
	}
}

// routingFakeCache records which api keys were re-hydrated.
type routingFakeCache struct {
	hydrated          []int64
	workspaceHydrated []int64
	workspaceErr      error
}

type routingFakeKeyLookup struct {
	keys             map[int64]*APIKey
	defaultWorkspace int64
}

type routingFakeCatalog struct{}

func (routingFakeCatalog) List(context.Context, ModelFilter) ([]*CatalogModel, error) {
	return nil, nil
}
func (routingFakeCatalog) Top(context.Context, string, int) ([]*CatalogModel, error) { return nil, nil }
func (routingFakeCatalog) Get(_ context.Context, slug string) (*CatalogModel, error) {
	switch {
	case strings.HasPrefix(slug, "gpt-"):
		return &CatalogModel{Slug: slug, APIProtocols: []string{APIProtocolOpenAIChatCompletions}}, nil
	case strings.HasPrefix(slug, "claude-"):
		return &CatalogModel{Slug: slug, APIProtocols: []string{APIProtocolAnthropicMessages}}, nil
	default:
		return nil, nil
	}
}

func (f *routingFakeKeyLookup) LookupByID(_ context.Context, keyID int64) (*APIKey, error) {
	if key := f.keys[keyID]; key != nil {
		return key, nil
	}
	if f.defaultWorkspace != 0 {
		return &APIKey{ID: keyID, WorkspaceID: f.defaultWorkspace}, nil
	}
	return nil, nil
}

func (c *routingFakeCache) OnAPIKeyChange(_ context.Context, apikeyID int64) {
	c.hydrated = append(c.hydrated, apikeyID)
}
func (c *routingFakeCache) OnWorkspaceChange(_ context.Context, workspaceID int64) {
	c.workspaceHydrated = append(c.workspaceHydrated, workspaceID)
}
func (c *routingFakeCache) RefreshWorkspace(_ context.Context, workspaceID int64) error {
	c.workspaceHydrated = append(c.workspaceHydrated, workspaceID)
	return c.workspaceErr
}
func (c *routingFakeCache) HydrateBySecretHash(context.Context, string) (int64, bool, error) {
	return 0, false, nil
}
func (c *routingFakeCache) DeleteByHashes(context.Context, int64, []string) {}
func (c *routingFakeCache) HydrateAll(context.Context) (int, error)         { return 0, nil }

var _ APIKeyCacheWriter = (*routingFakeCache)(nil)

// --- helpers ---

const (
	rtUser = int64(1)
	rtWS   = int64(100)
)

func newRoutingUC(t *testing.T) (*RoutingUsecase, *routingFakeRepo, *routingFakeCache) {
	t.Helper()
	wsUC, wsRepo := newTestWorkspaceUsecase()
	wsRepo.roles[[2]int64{rtUser, rtWS}] = RoleAdmin
	repo := newRoutingFakeRepo()
	cache := &routingFakeCache{}
	keys := &routingFakeKeyLookup{keys: map[int64]*APIKey{}, defaultWorkspace: rtWS}
	return NewRoutingUsecase(repo, wsUC, cache, keys, routingFakeCatalog{}, routingTestLogger()), repo, cache
}

func routingTestLogger() log.Logger {
	return log.NewStdLogger(io.Discard)
}

func TestRoutingReadRejectsMember(t *testing.T) {
	wsUC, wsRepo := newTestWorkspaceUsecase()
	wsRepo.roles[[2]int64{rtUser, rtWS}] = RoleMember
	uc := NewRoutingUsecase(newRoutingFakeRepo(), wsUC, &routingFakeCache{}, &routingFakeKeyLookup{}, routingFakeCatalog{}, routingTestLogger())

	if _, _, err := uc.List(context.Background(), rtUser, rtWS, RoutingPolicyFilter{}, 0, 0); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("List member error = %v", err)
	}
	if _, err := uc.Get(context.Background(), rtUser, rtWS, 1); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("Get member error = %v", err)
	}
}

func TestRoutingReadsIncludeBoundAPIKeyIDs(t *testing.T) {
	uc, repo, _ := newRoutingUC(t)
	repo.policies[9] = &RoutingPolicy{ID: 9, WorkspaceID: rtWS}
	repo.bindings[101] = 9
	repo.bindings[202] = 9

	items, total, err := uc.List(context.Background(), rtUser, rtWS, RoutingPolicyFilter{}, 0, 0)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if total != 1 || len(items) != 1 || len(items[0].BoundAPIKeyIDs) != 2 {
		t.Fatalf("List bound api keys = %+v, want [101 202]", items)
	}

	item, err := uc.Get(context.Background(), rtUser, rtWS, 9)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if item == nil || len(item.BoundAPIKeyIDs) != 2 {
		t.Fatalf("Get bound api keys = %+v, want [101 202]", item)
	}
}

func TestRoutingListFiltersAndPages(t *testing.T) {
	uc, repo, _ := newRoutingUC(t)
	repo.policies[1] = &RoutingPolicy{ID: 1, WorkspaceID: rtWS, Name: "Development", Status: RoutingStatusPaused}
	repo.policies[2] = &RoutingPolicy{ID: 2, WorkspaceID: rtWS, Name: "Production A", Status: RoutingStatusActive}
	repo.policies[3] = &RoutingPolicy{ID: 3, WorkspaceID: rtWS, Name: "Production B", Status: RoutingStatusActive}

	items, total, err := uc.List(context.Background(), rtUser, rtWS, RoutingPolicyFilter{
		Query: " production ", Status: RoutingStatusActive,
	}, 1, 1)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if total != 2 || len(items) != 1 || items[0].ID != 3 {
		t.Fatalf("result total=%d items=%+v", total, items)
	}
	if _, _, err := uc.List(context.Background(), rtUser, rtWS, RoutingPolicyFilter{Status: "deleted"}, 0, 20); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("invalid status error = %v", err)
	}
}

func TestRoutingBindRejectsAPIKeyFromDifferentWorkspace(t *testing.T) {
	wsUC, wsRepo := newTestWorkspaceUsecase()
	wsRepo.roles[[2]int64{rtUser, rtWS}] = RoleAdmin
	repo := newRoutingFakeRepo()
	repo.policies[9] = &RoutingPolicy{ID: 9, WorkspaceID: rtWS}
	keys := &routingFakeKeyLookup{keys: map[int64]*APIKey{7: {ID: 7, WorkspaceID: 200}}}
	uc := NewRoutingUsecase(repo, wsUC, &routingFakeCache{}, keys, routingFakeCatalog{}, routingTestLogger())

	err := uc.Bind(context.Background(), rtUser, rtWS, 9, 7)
	if got := apierr.From(err).Code; got != apierr.ResourceNotFound {
		t.Fatalf("cross-workspace bind error = %v, want ResourceNotFound", err)
	}
	if len(repo.bindings) != 0 {
		t.Fatalf("cross-workspace key was bound: %v", repo.bindings)
	}
}

// --- tests ---

func TestRoutingCreateAutoMode(t *testing.T) {
	uc, _, _ := newRoutingUC(t)
	p, err := uc.Create(context.Background(), rtUser, PolicyInput{
		WorkspaceID:   rtWS,
		Name:          "p1",
		AllowedModels: []string{"gpt-4o", "claude-sonnet-4"},
		FallbackMode:  FallbackModeAuto,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if p.FallbackMode != FallbackModeAuto {
		t.Fatalf("mode = %q, want auto", p.FallbackMode)
	}
	if len(p.FallbackChains) != 0 {
		t.Fatalf("auto mode should have empty fallback_chains, got %v", p.FallbackChains)
	}
	if p.Status != RoutingStatusActive {
		t.Fatalf("default status = %q, want active", p.Status)
	}
}

func TestRoutingPolicyScopeAndPriorityAreNormalized(t *testing.T) {
	policy, err := normalizePolicy(PolicyInput{
		WorkspaceID:   rtWS,
		Name:          "workspace default",
		APIKeyScope:   RoutingAPIKeyScopeAll,
		Priority:      250,
		FallbackMode:  FallbackModeAuto,
		AllowedModels: []string{"gpt-4o"},
	})
	if err != nil {
		t.Fatalf("normalizePolicy: %v", err)
	}
	if policy.APIKeyScope != RoutingAPIKeyScopeAll || policy.Priority != 250 {
		t.Fatalf("scope/priority = %q/%d, want all/250", policy.APIKeyScope, policy.Priority)
	}

	policy, err = normalizePolicy(PolicyInput{Name: "legacy default"})
	if err != nil {
		t.Fatalf("normalizePolicy default: %v", err)
	}
	if policy.APIKeyScope != RoutingAPIKeyScopeSelected || policy.Priority != DefaultRoutingPriority {
		t.Fatalf("default scope/priority = %q/%d", policy.APIKeyScope, policy.Priority)
	}
}

func TestRoutingPolicyScopeRejectsContradictoryAssignments(t *testing.T) {
	_, err := normalizePolicy(PolicyInput{
		Name:          "all",
		APIKeyScope:   RoutingAPIKeyScopeAll,
		APIKeyIDs:     []int64{101},
		FallbackMode:  FallbackModeAuto,
		AllowedModels: []string{"gpt-4o"},
	})
	if got := apierr.From(err).Code; got != apierr.ValidationFailed {
		t.Fatalf("all with selected keys error = %v, want ValidationFailed", err)
	}

	_, err = normalizePolicy(PolicyInput{Name: "invalid", APIKeyScope: "future"})
	if got := apierr.From(err).Code; got != apierr.ValidationFailed {
		t.Fatalf("invalid scope error = %v, want ValidationFailed", err)
	}
}

func TestRoutingCreateAllowsEmptyScopeForAllModels(t *testing.T) {
	uc, _, _ := newRoutingUC(t)
	p, err := uc.Create(context.Background(), rtUser, PolicyInput{
		WorkspaceID:   rtWS,
		Name:          "p1",
		AllowedModels: nil,
		FallbackMode:  FallbackModeAuto,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if len(p.AllowedModels) != 0 {
		t.Fatalf("allowed models = %#v, want empty scope meaning all models", p.AllowedModels)
	}
}

func TestRoutingExplicitAllowsMultipleChainsWhenScopeMeansAllModels(t *testing.T) {
	uc, _, _ := newRoutingUC(t)
	p, err := uc.Create(context.Background(), rtUser, PolicyInput{
		WorkspaceID:           rtWS,
		Name:                  "all-model-fallbacks",
		AllowedModels:         nil,
		FallbackMode:          FallbackModeExplicit,
		FallbackChainsPresent: true,
		FallbackChains: []FallbackChain{
			{PrimaryModel: "gpt-4o", FallbackModels: []string{"gpt-4o-mini"}},
			{PrimaryModel: "gpt-mini", FallbackModels: []string{"gpt-nano"}},
		},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if len(p.AllowedModels) != 0 || len(p.FallbackChains) != 2 {
		t.Fatalf("policy = %#v", p)
	}
}

func TestRoutingExplicitEmptyScopeRejectsUnknownPrimaryWithoutPanic(t *testing.T) {
	uc, _, _ := newRoutingUC(t)
	_, err := uc.Create(context.Background(), rtUser, PolicyInput{
		WorkspaceID:           rtWS,
		Name:                  "unknown-primary",
		FallbackMode:          FallbackModeExplicit,
		FallbackChainsPresent: true,
		FallbackChains: []FallbackChain{{
			PrimaryModel: "missing-primary", FallbackModels: []string{"gpt-4o-mini"},
		}},
	})
	if err == nil || apierr.From(err).Code != apierr.RoutingFallbackInvalid {
		t.Fatalf("error = %v, want RoutingFallbackInvalid", err)
	}
}

func TestRoutingCreateRejectsModelWithoutProtocolMetadata(t *testing.T) {
	uc, _, _ := newRoutingUC(t)
	_, err := uc.Create(context.Background(), rtUser, PolicyInput{
		WorkspaceID:   rtWS,
		Name:          "unknown-model-policy",
		AllowedModels: []string{"unknown-model"},
		FallbackMode:  FallbackModeAuto,
	})
	if err == nil {
		t.Fatal("expected unknown model to be rejected")
	}
	if got := apierr.From(err).Code; got != apierr.ValidationFailed {
		t.Fatalf("error code = %v, want ValidationFailed", got)
	}
}

func TestRoutingExplicitFallbackDoesNotGrantDirectModelAccess(t *testing.T) {
	uc, _, _ := newRoutingUC(t)
	p, err := uc.Create(context.Background(), rtUser, PolicyInput{
		WorkspaceID:   rtWS,
		Name:          "p1",
		AllowedModels: []string{"gpt-4o"},
		FallbackMode:  FallbackModeExplicit,
		FallbackChains: []FallbackChain{{
			PrimaryModel:   "gpt-4o",
			FallbackModels: []string{"gpt-4o-mini"},
		}},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if len(p.AllowedModels) != 1 || p.AllowedModels[0] != "gpt-4o" {
		t.Fatalf("allowed models = %#v, fallback must not be added", p.AllowedModels)
	}
	if len(p.FallbackChains) != 1 || p.FallbackChains[0].PrimaryModel != "gpt-4o" ||
		len(p.FallbackChains[0].FallbackModels) != 1 || p.FallbackChains[0].FallbackModels[0] != "gpt-4o-mini" {
		t.Fatalf("fallback chains = %#v", p.FallbackChains)
	}
}

func TestRoutingExplicitRequiresFallbackChains(t *testing.T) {
	uc, _, _ := newRoutingUC(t)
	_, err := uc.Create(context.Background(), rtUser, PolicyInput{
		WorkspaceID:   rtWS,
		Name:          "p1",
		AllowedModels: []string{"gpt-4o"},
		FallbackMode:  FallbackModeExplicit,
	})
	if err == nil {
		t.Fatal("expected error: explicit mode needs fallback_chains")
	}
	if apierr.From(err).Code != apierr.RoutingFallbackInvalid {
		t.Fatalf("code = %d, want RoutingFallbackInvalid", apierr.From(err).Code)
	}
}

func TestRoutingExplicitFallbackChainValidation(t *testing.T) {
	tests := []struct {
		name   string
		chains []FallbackChain
	}{
		{name: "primary must be directly allowed", chains: []FallbackChain{{PrimaryModel: "gpt-other", FallbackModels: []string{"gpt-mini"}}}},
		{name: "primary unique", chains: []FallbackChain{{PrimaryModel: "gpt-4o", FallbackModels: []string{"gpt-mini"}}, {PrimaryModel: "gpt-4o", FallbackModels: []string{"gpt-nano"}}}},
		{name: "fallback cannot repeat", chains: []FallbackChain{{PrimaryModel: "gpt-4o", FallbackModels: []string{"gpt-mini", "gpt-mini"}}}},
		{name: "fallback cannot equal primary", chains: []FallbackChain{{PrimaryModel: "gpt-4o", FallbackModels: []string{"gpt-4o"}}}},
		{name: "chain is limited to seven", chains: []FallbackChain{{PrimaryModel: "gpt-4o", FallbackModels: []string{"gpt-1", "gpt-2", "gpt-3", "gpt-4", "gpt-5", "gpt-6", "gpt-7", "gpt-8"}}}},
		{name: "fallback must share a protocol", chains: []FallbackChain{{PrimaryModel: "gpt-4o", FallbackModels: []string{"claude-sonnet-4"}}}},
		{name: "fallback must be registered", chains: []FallbackChain{{PrimaryModel: "gpt-4o", FallbackModels: []string{"missing-model"}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			uc, _, _ := newRoutingUC(t)
			_, err := uc.Create(context.Background(), rtUser, PolicyInput{
				WorkspaceID: rtWS, Name: "p1", AllowedModels: []string{"gpt-4o"},
				FallbackMode: FallbackModeExplicit, FallbackChains: tt.chains,
			})
			if got := apierr.From(err).Code; got != apierr.RoutingFallbackInvalid {
				t.Fatalf("error = %v, code = %d, want RoutingFallbackInvalid", err, got)
			}
		})
	}
}

func TestRoutingExplicitPreservesIndependentChains(t *testing.T) {
	uc, _, _ := newRoutingUC(t)
	p, err := uc.Create(context.Background(), rtUser, PolicyInput{
		WorkspaceID: rtWS, Name: "p1", AllowedModels: []string{"gpt-a", "gpt-d"},
		FallbackMode: FallbackModeExplicit,
		FallbackChains: []FallbackChain{
			{PrimaryModel: "gpt-a", FallbackModels: []string{"gpt-b", "gpt-c"}},
			{PrimaryModel: "gpt-d", FallbackModels: []string{"gpt-e"}},
		},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if len(p.FallbackChains) != 2 || p.FallbackChains[0].FallbackModels[1] != "gpt-c" || p.FallbackChains[1].FallbackModels[0] != "gpt-e" {
		t.Fatalf("fallback chains = %#v", p.FallbackChains)
	}
}

func TestRoutingExplicitAcceptsLegacyFallbackModelsDuringTransition(t *testing.T) {
	uc, _, _ := newRoutingUC(t)
	p, err := uc.Create(context.Background(), rtUser, PolicyInput{
		WorkspaceID: rtWS, Name: "legacy", AllowedModels: []string{"gpt-a", "gpt-b"},
		FallbackMode: FallbackModeExplicit, LegacyFallbackModels: []string{"gpt-a", "gpt-b"},
	})
	if err != nil {
		t.Fatalf("Create legacy request: %v", err)
	}
	want := []FallbackChain{{PrimaryModel: "gpt-a", FallbackModels: []string{"gpt-b"}}}
	if len(p.FallbackChains) != 1 || p.FallbackChains[0].PrimaryModel != want[0].PrimaryModel ||
		len(p.FallbackChains[0].FallbackModels) != 1 || p.FallbackChains[0].FallbackModels[0] != want[0].FallbackModels[0] {
		t.Fatalf("fallback chains = %#v, want %#v", p.FallbackChains, want)
	}
}

func TestRoutingExplicitRejectsCanonicalAndLegacyFallbackFieldsTogether(t *testing.T) {
	uc, _, _ := newRoutingUC(t)
	_, err := uc.Create(context.Background(), rtUser, PolicyInput{
		WorkspaceID:   rtWS,
		Name:          "ambiguous fallback",
		AllowedModels: []string{"gpt-a"},
		FallbackMode:  FallbackModeExplicit,
		FallbackChains: []FallbackChain{{
			PrimaryModel:   "gpt-a",
			FallbackModels: []string{"gpt-b"},
		}},
		FallbackChainsPresent: true,
		LegacyFallbackModels:  []string{"gpt-c"},
	})
	if err == nil {
		t.Fatal("expected ambiguous canonical and legacy fallback fields to be rejected")
	}
}

func TestRoutingBindRehydratesKey(t *testing.T) {
	uc, repo, cache := newRoutingUC(t)
	p, err := uc.Create(context.Background(), rtUser, PolicyInput{
		WorkspaceID:   rtWS,
		Name:          "p1",
		AllowedModels: []string{"gpt-4o"},
		FallbackMode:  FallbackModeAuto,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	const keyID = int64(555)
	if err := uc.Bind(context.Background(), rtUser, rtWS, p.ID, keyID); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	if repo.bindings[keyID] != p.ID {
		t.Fatalf("binding not persisted")
	}
	if len(cache.hydrated) != 1 || cache.hydrated[0] != keyID {
		t.Fatalf("expected key %d re-hydrated, got %v", keyID, cache.hydrated)
	}
}

func TestRoutingUpdateRehydratesWorkspaceBecausePriorityCanChangeWinner(t *testing.T) {
	uc, _, cache := newRoutingUC(t)
	p, _ := uc.Create(context.Background(), rtUser, PolicyInput{
		WorkspaceID:   rtWS,
		Name:          "p1",
		AllowedModels: []string{"gpt-4o"},
		FallbackMode:  FallbackModeAuto,
	})
	_ = uc.Bind(context.Background(), rtUser, rtWS, p.ID, 555)
	_ = uc.Bind(context.Background(), rtUser, rtWS, p.ID, 666)
	cache.hydrated = nil // reset after binds
	cache.workspaceHydrated = nil

	_, err := uc.Update(context.Background(), rtUser, PolicyInput{
		WorkspaceID:   rtWS,
		PolicyID:      p.ID,
		Name:          "p1-updated",
		AllowedModels: []string{"gpt-4o", "claude-sonnet-4"},
		FallbackMode:  FallbackModeAuto,
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if len(cache.workspaceHydrated) != 1 || cache.workspaceHydrated[0] != rtWS {
		t.Fatalf("expected workspace %d re-hydrated after update, got %v", rtWS, cache.workspaceHydrated)
	}
}

func TestRoutingCreateReportsWorkspaceRefreshFailureAfterSaving(t *testing.T) {
	uc, repo, cache := newRoutingUC(t)
	cache.workspaceErr = errors.New("redis unavailable")

	_, err := uc.Create(context.Background(), rtUser, PolicyInput{
		WorkspaceID:   rtWS,
		Name:          "workspace default",
		APIKeyScope:   RoutingAPIKeyScopeAll,
		Priority:      300,
		AllowedModels: []string{"gpt-4o"},
		FallbackMode:  FallbackModeAuto,
	})
	if got := apierr.From(err).Code; got != apierr.InternalError {
		t.Fatalf("Create refresh error = %v, want InternalError", err)
	}
	if len(repo.policies) != 1 {
		t.Fatalf("saved policies = %d, want 1 so the client can safely retry refresh", len(repo.policies))
	}
	if len(cache.workspaceHydrated) != 1 || cache.workspaceHydrated[0] != rtWS {
		t.Fatalf("workspace refreshes = %v, want [%d]", cache.workspaceHydrated, rtWS)
	}
}

func TestRoutingUpdatePreservesAssignmentFieldsForLegacyClient(t *testing.T) {
	uc, repo, _ := newRoutingUC(t)
	created, err := uc.Create(context.Background(), rtUser, PolicyInput{
		WorkspaceID:   rtWS,
		Name:          "selected",
		APIKeyScope:   RoutingAPIKeyScopeSelected,
		APIKeyIDs:     []int64{555},
		Priority:      450,
		AllowedModels: []string{"gpt-4o"},
		FallbackMode:  FallbackModeAuto,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	updated, err := uc.Update(context.Background(), rtUser, PolicyInput{
		WorkspaceID:   rtWS,
		PolicyID:      created.ID,
		Name:          "legacy update",
		AllowedModels: []string{"gpt-4o"},
		FallbackMode:  FallbackModeAuto,
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.APIKeyScope != RoutingAPIKeyScopeSelected || updated.Priority != 450 {
		t.Fatalf("scope/priority = %q/%d, want selected/450", updated.APIKeyScope, updated.Priority)
	}
	if repo.bindings[555] != created.ID {
		t.Fatalf("legacy update lost binding: %v", repo.bindings)
	}
}

func TestRoutingUpdateMapsConcurrentDeleteToRuleNotFound(t *testing.T) {
	uc, repo, _ := newRoutingUC(t)
	repo.policies[9] = &RoutingPolicy{
		ID: 9, WorkspaceID: rtWS, Name: "existing", Status: RoutingStatusActive,
		APIKeyScope: RoutingAPIKeyScopeSelected, Priority: 100,
		FallbackMode: FallbackModeAuto, Version: 1,
	}
	repo.updateNil = true

	_, err := uc.Update(context.Background(), rtUser, PolicyInput{
		WorkspaceID: rtWS, PolicyID: 9, Name: "updated",
		AllowedModels: []string{"gpt-4o"}, FallbackMode: FallbackModeAuto,
	})
	if got := apierr.From(err).Code; got != apierr.RuleNotFound {
		t.Fatalf("Update concurrent delete error = %v, want RuleNotFound", err)
	}
}

func TestRoutingLegacyUnbindWithoutPolicyIDRemovesSelectedAssignment(t *testing.T) {
	uc, repo, cache := newRoutingUC(t)
	repo.policies[9] = &RoutingPolicy{ID: 9, WorkspaceID: rtWS, APIKeyScope: RoutingAPIKeyScopeSelected}
	repo.bindings[555] = 9

	if err := uc.Unbind(context.Background(), rtUser, rtWS, 0, 555); err != nil {
		t.Fatalf("Unbind: %v", err)
	}
	if _, ok := repo.bindings[555]; ok {
		t.Fatalf("legacy unbind retained assignment: %v", repo.bindings)
	}
	if len(cache.hydrated) != 1 || cache.hydrated[0] != 555 {
		t.Fatalf("hydrated keys = %v, want [555]", cache.hydrated)
	}
}
