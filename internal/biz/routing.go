package biz

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// RoutingPolicy is a biz view of a routing_rules row: an allowed-model set plus
// a fallback strategy. A workspace can own multiple policies; each is bound to
// all current/future workspace keys or a selected key set. A key has at most
// one selected policy but can match many all policies; Priority and stable
// specificity/id tie-breaks select one.
type RoutingPolicy struct {
	ID             int64
	WorkspaceID    int64
	Name           string
	Status         string          // active | paused
	APIKeyScope    string          // all | selected
	Priority       int             // larger value wins
	AllowedModels  []string        // usable model slugs
	FallbackMode   string          // auto | explicit
	FallbackChains []FallbackChain // primary model -> ordered fallback models, explicit mode only
	BoundAPIKeyIDs []int64         // current API key bindings, exposed to management UI
	Version        int
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// FallbackChain belongs to one directly allowed primary model. Its fallback
// models are not added to AllowedModels and therefore cannot be requested
// directly unless they are independently present in that list.
type FallbackChain struct {
	PrimaryModel   string   `json:"primary_model"`
	FallbackModels []string `json:"fallback_models"`
}

// Legal enum values.
const (
	RoutingStatusActive        = "active"
	RoutingStatusPaused        = "paused"
	RoutingAPIKeyScopeAll      = "all"
	RoutingAPIKeyScopeSelected = "selected"
	DefaultRoutingPriority     = 100
	MaxRoutingPriority         = 1000

	FallbackModeAuto     = "auto"
	FallbackModeExplicit = "explicit"
)

// RoutingPolicyRepo persists routing policies and their api-key bindings.
type RoutingPolicyRepo interface {
	// Get returns a policy by id scoped to workspaceID, or (nil, nil) if none.
	Get(ctx context.Context, workspaceID, policyID int64) (*RoutingPolicy, error)
	// ListByWorkspace returns filtered policies owned by a workspace. limit=0
	// preserves the legacy unpaged read.
	ListByWorkspace(ctx context.Context, workspaceID int64, filter RoutingPolicyFilter, offset, limit int) ([]*RoutingPolicy, int64, error)
	// Create inserts a new policy.
	Create(ctx context.Context, p *RoutingPolicy, apiKeyIDs []int64) (*RoutingPolicy, error)
	// Update replaces a policy's mutable fields and bumps version.
	Update(ctx context.Context, p *RoutingPolicy, apiKeyIDs []int64) (*RoutingPolicy, error)
	// SetStatus flips active↔paused. Returns the updated row.
	SetStatus(ctx context.Context, workspaceID, policyID int64, status string) (*RoutingPolicy, error)
	// Delete removes the policy and all its bindings. Idempotent.
	Delete(ctx context.Context, workspaceID, policyID int64) error

	// Bind assigns one selected-scope policy to an API key, replacing its prior
	// selected policy when present.
	Bind(ctx context.Context, workspaceID, policyID, apiKeyID int64) error
	// Unbind removes one policy/key assignment. policyID=0 preserves the legacy
	// endpoint semantics and removes whichever selected assignment the key has.
	// The legacy path is retained for rolling Website/Platform deployments.
	Unbind(ctx context.Context, workspaceID, policyID, apiKeyID int64) error
	// GetPolicyForAPIKey resolves the highest-priority active candidate matching
	// the key's workspace and scope, or (nil, nil).
	GetPolicyForAPIKey(ctx context.Context, apiKeyID int64) (*RoutingPolicy, error)
	// ListAPIKeysForPolicy returns the api key ids bound to a policy — used to
	// re-hydrate every affected key after a policy mutation.
	ListAPIKeysForPolicy(ctx context.Context, workspaceID, policyID int64) ([]int64, error)
}

// RoutingPolicyFilter carries management-list filters.
type RoutingPolicyFilter struct {
	Query  string
	Status string
}

// RoutingUsecase serves the routing-policy surface. Policy mutations re-hydrate
// the bound api keys' :cfg HASH (allowed_models / fallback_mode /
// fallback_chains) via the apikey cache writer — there is no workspace-level
// routing snapshot.
type RoutingUsecase struct {
	repo    RoutingPolicyRepo
	ws      *WorkspaceUsecase
	cache   APIKeyCacheWriter
	keys    APIKeyContextLookup
	catalog CatalogRepo
	log     *log.Helper
}

// NewRoutingUsecase constructs the routing usecase.
func NewRoutingUsecase(repo RoutingPolicyRepo, ws *WorkspaceUsecase, cache APIKeyCacheWriter, keys APIKeyContextLookup, catalog CatalogRepo, logger log.Logger) *RoutingUsecase {
	return &RoutingUsecase{repo: repo, ws: ws, cache: cache, keys: keys, catalog: catalog, log: log.NewHelper(logger)}
}

// List returns the workspace's filtered policies.
func (uc *RoutingUsecase) List(ctx context.Context, userID, workspaceID int64, filter RoutingPolicyFilter, offset, limit int) ([]*RoutingPolicy, int64, error) {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return nil, 0, err
	}
	filter.Query = strings.TrimSpace(filter.Query)
	if filter.Status == "all" {
		filter.Status = ""
	}
	switch filter.Status {
	case "", RoutingStatusActive, RoutingStatusPaused:
	default:
		return nil, 0, apierr.New(apierr.ValidationFailed, "invalid status")
	}
	policies, total, err := uc.repo.ListByWorkspace(ctx, workspaceID, filter, offset, limit)
	if err != nil {
		return nil, 0, err
	}
	for _, policy := range policies {
		if err := uc.attachBoundAPIKeyIDs(ctx, policy); err != nil {
			return nil, 0, err
		}
	}
	return policies, total, nil
}

// Get returns one policy by id.
func (uc *RoutingUsecase) Get(ctx context.Context, userID, workspaceID, policyID int64) (*RoutingPolicy, error) {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	policy, err := uc.repo.Get(ctx, workspaceID, policyID)
	if err != nil || policy == nil {
		return policy, err
	}
	if err := uc.attachBoundAPIKeyIDs(ctx, policy); err != nil {
		return nil, err
	}
	return policy, nil
}

func (uc *RoutingUsecase) attachBoundAPIKeyIDs(ctx context.Context, policy *RoutingPolicy) error {
	ids, err := uc.repo.ListAPIKeysForPolicy(ctx, policy.WorkspaceID, policy.ID)
	if err != nil {
		return err
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	policy.BoundAPIKeyIDs = ids
	return nil
}

// PolicyInput carries a create/update request.
type PolicyInput struct {
	WorkspaceID    int64
	PolicyID       int64 // 0 on create
	Name           string
	Status         string
	APIKeyScope    string
	APIKeyIDs      []int64
	Priority       int
	AllowedModels  []string
	FallbackMode   string
	FallbackChains []FallbackChain
	// FallbackChainsPresent distinguishes an omitted canonical field (where the
	// rolling legacy fallback_models adapter may run) from an explicitly empty
	// canonical field, which must fail closed in explicit mode.
	FallbackChainsPresent bool
	// LegacyFallbackModels is accepted only during the rolling API transition.
	// Canonical responses and persisted new writes never expose this field.
	LegacyFallbackModels []string
}

// Create inserts a new policy after validation.
func (uc *RoutingUsecase) Create(ctx context.Context, userID int64, in PolicyInput) (*RoutingPolicy, error) {
	if _, err := uc.ws.requireManager(ctx, userID, in.WorkspaceID); err != nil {
		return nil, err
	}
	p, err := normalizePolicy(in)
	if err != nil {
		return nil, err
	}
	if err := uc.validatePolicyModels(ctx, p); err != nil {
		return nil, err
	}
	if err := uc.validateAPIKeyAssignments(ctx, in.WorkspaceID, p.APIKeyScope, in.APIKeyIDs); err != nil {
		return nil, err
	}
	p.ID = newID()
	p.Version = 1
	p.CreatedAt = time.Now()
	p.UpdatedAt = p.CreatedAt
	saved, err := uc.repo.Create(ctx, p, in.APIKeyIDs)
	if err != nil {
		return nil, err
	}
	saved.BoundAPIKeyIDs = dedupeInt64(in.APIKeyIDs)
	if err := uc.refreshWorkspace(ctx, in.WorkspaceID); err != nil {
		return nil, err
	}
	return saved, nil
}

// Update replaces a policy's fields, then re-hydrates every bound api key so the
// new allowed_models / fallback lands in their :cfg.
func (uc *RoutingUsecase) Update(ctx context.Context, userID int64, in PolicyInput) (*RoutingPolicy, error) {
	if _, err := uc.ws.requireManager(ctx, userID, in.WorkspaceID); err != nil {
		return nil, err
	}
	existing, err := uc.repo.Get(ctx, in.WorkspaceID, in.PolicyID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, apierr.New(apierr.RuleNotFound, "routing policy not found")
	}
	if in.APIKeyScope == "" {
		in.APIKeyScope = existing.APIKeyScope
	}
	if in.Priority == 0 {
		in.Priority = existing.Priority
	}
	if in.APIKeyIDs == nil {
		in.APIKeyIDs, err = uc.repo.ListAPIKeysForPolicy(ctx, existing.WorkspaceID, existing.ID)
		if err != nil {
			return nil, err
		}
	}
	p, err := normalizePolicy(in)
	if err != nil {
		return nil, err
	}
	if err := uc.validatePolicyModels(ctx, p); err != nil {
		return nil, err
	}
	if err := uc.validateAPIKeyAssignments(ctx, in.WorkspaceID, p.APIKeyScope, in.APIKeyIDs); err != nil {
		return nil, err
	}
	p.ID = existing.ID
	p.Version = existing.Version + 1
	p.CreatedAt = existing.CreatedAt
	p.UpdatedAt = time.Now()
	saved, err := uc.repo.Update(ctx, p, in.APIKeyIDs)
	if err != nil {
		return nil, err
	}
	if saved == nil {
		return nil, apierr.New(apierr.RuleNotFound, "routing policy not found")
	}
	saved.BoundAPIKeyIDs = dedupeInt64(in.APIKeyIDs)
	if err := uc.refreshWorkspace(ctx, in.WorkspaceID); err != nil {
		return nil, err
	}
	return saved, nil
}

func (uc *RoutingUsecase) validatePolicyModels(ctx context.Context, policy *RoutingPolicy) error {
	if uc.catalog == nil {
		return apierr.New(apierr.InternalError, "model catalog is unavailable")
	}
	loaded := make(map[string]*CatalogModel, len(policy.AllowedModels))
	for _, slug := range policy.AllowedModels {
		model, err := uc.catalog.Get(ctx, slug)
		if err != nil {
			return err
		}
		if model == nil {
			return apierr.New(apierr.ValidationFailed, "routing model not found").
				WithDetails(map[string]any{"model_slug": slug})
		}
		if len(model.APIProtocols) == 0 {
			return apierr.New(apierr.RoutingFallbackInvalid, "routing model has no supported api protocol").
				WithDetails(map[string]any{"model_slug": slug})
		}
		loaded[strings.ToLower(slug)] = model
	}
	for _, chain := range policy.FallbackChains {
		primary, err := uc.loadRoutingModel(ctx, loaded, chain.PrimaryModel, "routing primary model not found")
		if err != nil {
			return err
		}
		for _, slug := range chain.FallbackModels {
			key := strings.ToLower(slug)
			fallback := loaded[key]
			if fallback == nil {
				fallback, err = uc.loadRoutingModel(ctx, loaded, slug, "fallback model not found")
				if err != nil {
					return err
				}
			}
			if len(fallback.APIProtocols) == 0 || !protocolsIntersect(primary.APIProtocols, fallback.APIProtocols) {
				return apierr.New(apierr.RoutingFallbackInvalid, "fallback model must share an api protocol with primary model").
					WithDetails(map[string]any{"model_slug": slug, "primary_model": chain.PrimaryModel})
			}
		}
	}
	return nil
}

func (uc *RoutingUsecase) loadRoutingModel(ctx context.Context, loaded map[string]*CatalogModel, slug, message string) (*CatalogModel, error) {
	key := strings.ToLower(strings.TrimSpace(slug))
	if model := loaded[key]; model != nil {
		return model, nil
	}
	model, err := uc.catalog.Get(ctx, slug)
	if err != nil {
		return nil, err
	}
	if model == nil {
		return nil, apierr.New(apierr.RoutingFallbackInvalid, message).
			WithDetails(map[string]any{"model_slug": slug})
	}
	if len(model.APIProtocols) == 0 {
		return nil, apierr.New(apierr.RoutingFallbackInvalid, "routing model has no supported api protocol").
			WithDetails(map[string]any{"model_slug": slug})
	}
	loaded[key] = model
	return model, nil
}

func protocolsIntersect(left, right []string) bool {
	set := make(map[string]struct{}, len(left))
	for _, protocol := range left {
		protocol = strings.ToLower(strings.TrimSpace(protocol))
		if protocol != "" {
			set[protocol] = struct{}{}
		}
	}
	for _, protocol := range right {
		protocol = strings.ToLower(strings.TrimSpace(protocol))
		if protocol == "" {
			continue
		}
		if _, ok := set[protocol]; ok {
			return true
		}
	}
	return false
}

// SetStatus flips a policy on/off, then re-hydrates the bound api keys.
func (uc *RoutingUsecase) SetStatus(ctx context.Context, userID, workspaceID, policyID int64, status string) (*RoutingPolicy, error) {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	if status != RoutingStatusActive && status != RoutingStatusPaused {
		return nil, apierr.New(apierr.ValidationFailed, "invalid status")
	}
	current, err := uc.repo.Get(ctx, workspaceID, policyID)
	if err != nil {
		return nil, err
	}
	if current == nil {
		return nil, apierr.New(apierr.RuleNotFound, "routing policy not found")
	}
	if current.Status == status {
		return current, nil
	}
	updated, err := uc.repo.SetStatus(ctx, workspaceID, policyID, status)
	if err != nil {
		return nil, err
	}
	if err := uc.refreshWorkspace(ctx, workspaceID); err != nil {
		return nil, err
	}
	return updated, nil
}

// Delete removes a policy and all its bindings, then re-hydrates the formerly
// bound api keys so they fall back to the workspace-default allowed_models.
func (uc *RoutingUsecase) Delete(ctx context.Context, userID, workspaceID, policyID int64) error {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return err
	}
	policy, err := uc.repo.Get(ctx, workspaceID, policyID)
	if err != nil {
		return err
	}
	if policy == nil {
		return apierr.New(apierr.RuleNotFound, "routing policy not found")
	}
	if err := uc.repo.Delete(ctx, workspaceID, policyID); err != nil {
		return err
	}
	return uc.refreshWorkspace(ctx, workspaceID)
}

// Bind binds an api key to a policy and re-hydrates that key.
func (uc *RoutingUsecase) Bind(ctx context.Context, userID, workspaceID, policyID, apiKeyID int64) error {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return err
	}
	p, err := uc.repo.Get(ctx, workspaceID, policyID)
	if err != nil {
		return err
	}
	if p == nil {
		return apierr.New(apierr.RuleNotFound, "routing policy not found")
	}
	if p.APIKeyScope != "" && p.APIKeyScope != RoutingAPIKeyScopeSelected {
		return apierr.New(apierr.ValidationFailed, "all-scope policy does not accept explicit bindings")
	}
	if err := uc.assertAPIKeyWorkspace(ctx, workspaceID, apiKeyID); err != nil {
		return err
	}
	if err := uc.repo.Bind(ctx, workspaceID, policyID, apiKeyID); err != nil {
		return err
	}
	uc.cache.OnAPIKeyChange(ctx, apiKeyID)
	return nil
}

// Unbind removes an api key's policy binding and re-hydrates that key.
func (uc *RoutingUsecase) Unbind(ctx context.Context, userID, workspaceID, policyID, apiKeyID int64) error {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return err
	}
	if err := uc.assertAPIKeyWorkspace(ctx, workspaceID, apiKeyID); err != nil {
		return err
	}
	if err := uc.repo.Unbind(ctx, workspaceID, policyID, apiKeyID); err != nil {
		return err
	}
	uc.cache.OnAPIKeyChange(ctx, apiKeyID)
	return nil
}

func (uc *RoutingUsecase) assertAPIKeyWorkspace(ctx context.Context, workspaceID, apiKeyID int64) error {
	if uc.keys == nil {
		return apierr.New(apierr.InternalError, "api key lookup is unavailable")
	}
	key, err := uc.keys.LookupByID(ctx, apiKeyID)
	if err != nil {
		return err
	}
	if key == nil || key.WorkspaceID != workspaceID {
		return apierr.New(apierr.ResourceNotFound, "api key not found")
	}
	return nil
}

func (uc *RoutingUsecase) validateAPIKeyAssignments(ctx context.Context, workspaceID int64, scope string, apiKeyIDs []int64) error {
	if scope == RoutingAPIKeyScopeAll {
		if len(apiKeyIDs) != 0 {
			return apierr.New(apierr.ValidationFailed, "all api key scope cannot include api_key_ids")
		}
		return nil
	}
	for _, apiKeyID := range dedupeInt64(apiKeyIDs) {
		if err := uc.assertAPIKeyWorkspace(ctx, workspaceID, apiKeyID); err != nil {
			return err
		}
	}
	return nil
}

func (uc *RoutingUsecase) refreshWorkspace(ctx context.Context, workspaceID int64) error {
	if err := uc.cache.RefreshWorkspace(ctx, workspaceID); err != nil {
		uc.log.Errorw("msg", "routing policy saved but gateway cfg refresh failed", "workspace_id", workspaceID, "err", err)
		return apierr.New(apierr.InternalError, "routing policy saved but gateway configuration refresh failed")
	}
	return nil
}

// normalizePolicy validates and normalizes a create/update input.
func normalizePolicy(in PolicyInput) (*RoutingPolicy, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, apierr.New(apierr.ValidationFailed, "name is required")
	}
	status := in.Status
	if status == "" {
		status = RoutingStatusActive
	}
	if status != RoutingStatusActive && status != RoutingStatusPaused {
		return nil, apierr.New(apierr.ValidationFailed, "invalid status")
	}
	scope := strings.ToLower(strings.TrimSpace(in.APIKeyScope))
	if scope == "" {
		scope = RoutingAPIKeyScopeSelected
	}
	if scope != RoutingAPIKeyScopeAll && scope != RoutingAPIKeyScopeSelected {
		return nil, apierr.New(apierr.ValidationFailed, "invalid api_key_scope")
	}
	if scope == RoutingAPIKeyScopeAll && len(in.APIKeyIDs) > 0 {
		return nil, apierr.New(apierr.ValidationFailed, "all api key scope cannot include api_key_ids")
	}
	priority := in.Priority
	if priority == 0 {
		priority = DefaultRoutingPriority
	}
	if priority < 1 || priority > MaxRoutingPriority {
		return nil, apierr.New(apierr.ValidationFailed, "priority must be between 1 and 1000")
	}
	allowed := dedupeNonEmpty(in.AllowedModels)
	mode := in.FallbackMode
	if mode == "" {
		mode = FallbackModeAuto
	}
	var fallbackChains []FallbackChain
	switch mode {
	case FallbackModeAuto:
		// auto: gateway picks randomly among allowed_models; no explicit chains.
		fallbackChains = nil
	case FallbackModeExplicit:
		if in.FallbackChainsPresent && len(in.LegacyFallbackModels) > 0 {
			return nil, apierr.New(apierr.RoutingFallbackInvalid, "fallback_chains and fallback_models cannot be used together")
		}
		var err error
		chains := in.FallbackChains
		if !in.FallbackChainsPresent && len(in.LegacyFallbackModels) > 0 {
			chains = legacyFallbackChains(allowed, in.LegacyFallbackModels)
		}
		fallbackChains, err = normalizeFallbackChains(chains, allowed)
		if err != nil {
			return nil, err
		}
	default:
		return nil, apierr.New(apierr.ValidationFailed, "invalid fallback_mode")
	}
	return &RoutingPolicy{
		WorkspaceID:    in.WorkspaceID,
		Name:           name,
		Status:         status,
		APIKeyScope:    scope,
		Priority:       priority,
		AllowedModels:  allowed,
		FallbackMode:   mode,
		FallbackChains: fallbackChains,
	}, nil
}

func dedupeInt64(in []int64) []int64 {
	seen := make(map[int64]struct{}, len(in))
	out := make([]int64, 0, len(in))
	for _, value := range in {
		if value == 0 {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

const maxFallbackModelsPerChain = 7

func legacyFallbackChains(allowed, legacy []string) []FallbackChain {
	if len(allowed) == 0 {
		return nil
	}
	primary := allowed[0]
	seen := make(map[string]struct{}, len(legacy))
	models := make([]string, 0, len(legacy))
	for _, raw := range legacy {
		model := strings.TrimSpace(raw)
		key := strings.ToLower(model)
		if model == "" || strings.EqualFold(model, primary) {
			continue
		}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		models = append(models, model)
	}
	if len(models) == 0 {
		return nil
	}
	return []FallbackChain{{PrimaryModel: primary, FallbackModels: models}}
}

func normalizeFallbackChains(in []FallbackChain, allowed []string) ([]FallbackChain, error) {
	if len(in) == 0 {
		return nil, apierr.New(apierr.RoutingFallbackInvalid, "fallback_chains required for explicit mode")
	}
	allowedSet := make(map[string]string, len(allowed))
	for _, model := range allowed {
		allowedSet[strings.ToLower(model)] = model
	}
	seenPrimary := make(map[string]struct{}, len(in))
	out := make([]FallbackChain, 0, len(in))
	for _, raw := range in {
		primary := strings.TrimSpace(raw.PrimaryModel)
		primaryKey := strings.ToLower(primary)
		if primary == "" {
			return nil, apierr.New(apierr.RoutingFallbackInvalid, "fallback chain primary_model is required")
		}
		canonicalPrimary, ok := allowedSet[primaryKey]
		if len(allowedSet) > 0 && !ok {
			return nil, apierr.New(apierr.RoutingFallbackInvalid, "fallback chain primary_model must be in allowed_models")
		}
		if ok {
			primary = canonicalPrimary
		}
		if _, exists := seenPrimary[primaryKey]; exists {
			return nil, apierr.New(apierr.RoutingFallbackInvalid, "fallback chain primary_model must be unique")
		}
		seenPrimary[primaryKey] = struct{}{}
		if len(raw.FallbackModels) == 0 {
			return nil, apierr.New(apierr.RoutingFallbackInvalid, "fallback chain must not be empty")
		}
		if len(raw.FallbackModels) > maxFallbackModelsPerChain {
			return nil, apierr.New(apierr.RoutingFallbackInvalid, "fallback chain exceeds maximum length")
		}
		seenFallback := make(map[string]struct{}, len(raw.FallbackModels))
		models := make([]string, 0, len(raw.FallbackModels))
		for _, rawModel := range raw.FallbackModels {
			model := strings.TrimSpace(rawModel)
			key := strings.ToLower(model)
			if model == "" {
				return nil, apierr.New(apierr.RoutingFallbackInvalid, "fallback model is required")
			}
			if key == primaryKey {
				return nil, apierr.New(apierr.RoutingFallbackInvalid, "fallback model cannot equal primary_model")
			}
			if _, exists := seenFallback[key]; exists {
				return nil, apierr.New(apierr.RoutingFallbackInvalid, "fallback model must be unique within a chain")
			}
			seenFallback[key] = struct{}{}
			models = append(models, model)
		}
		out = append(out, FallbackChain{PrimaryModel: primary, FallbackModels: models})
	}
	return out, nil
}

// dedupeNonEmpty trims, drops empties, and de-duplicates while preserving order.
func dedupeNonEmpty(in []string) []string {
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		key := strings.ToLower(s)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, s)
	}
	return out
}
