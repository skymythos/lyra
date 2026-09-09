package biz

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

const (
	ModelVisibilityPublic     = "public"
	ModelVisibilityRestricted = "restricted"

	ModelEntitlementAllow = "allow"
	ModelEntitlementDeny  = "deny"

	ModelEntitlementSourceManual     = "manual"
	ModelEntitlementSourcePlan       = "plan"
	ModelEntitlementSourceRollout    = "rollout"
	ModelEntitlementSourceExperiment = "experiment"
)

// VirtualModel is a Platform-owned product model that does not come from the
// provider catalog. Its visibility is resolved independently from routing and
// pricing so a restricted model can never become public through catalog sync.
type VirtualModel struct {
	Model             *CatalogModel
	DefaultVisibility string
}

// WorkspaceModelEntitlement is one source-specific allow or deny decision.
// Multiple sources may coexist; an active deny always wins.
type WorkspaceModelEntitlement struct {
	ID          int64
	WorkspaceID int64
	ModelSlug   string
	Effect      string
	Source      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// ModelAccessRepo persists Platform-owned virtual models and Workspace grants.
type ModelAccessRepo interface {
	ListVirtualModels(ctx context.Context) ([]*VirtualModel, error)
	GetVirtualModel(ctx context.Context, slug string) (*VirtualModel, error)
	ListEntitlements(ctx context.Context, workspaceID int64) ([]WorkspaceModelEntitlement, error)
	WorkspaceExists(ctx context.Context, workspaceID int64) (bool, error)
	UpsertEntitlement(ctx context.Context, entitlement WorkspaceModelEntitlement) (*WorkspaceModelEntitlement, error)
	DeleteEntitlement(ctx context.Context, workspaceID int64, modelSlug, source string) error
}

// GatewayModelInventory is the narrow read seam used to build each API-key's
// explicit Workspace authorization projection.
type GatewayModelInventory interface {
	AuthorizedModels(context.Context, int64) ([]*CatalogModel, error)
}

// WorkspaceAPIKeyRefresher strictly rebuilds every API-key authorization
// snapshot after a Workspace entitlement changes.
type WorkspaceAPIKeyRefresher interface {
	RefreshWorkspace(ctx context.Context, workspaceID int64) error
}

// ModelAccessResolver is the single read-side policy used by discovery, Chat,
// and Gateway snapshot hydration.
type ModelAccessResolver struct {
	catalog CatalogRepo
	repo    ModelAccessRepo
	tools   ModelToolBindingRepo
}

func NewModelAccessResolver(catalog CatalogRepo, repo ModelAccessRepo, tools ModelToolBindingRepo) *ModelAccessResolver {
	return &ModelAccessResolver{catalog: catalog, repo: repo, tools: tools}
}

func (r *ModelAccessResolver) attachToolBindings(ctx context.Context, models []*CatalogModel) ([]*CatalogModel, error) {
	if r == nil || r.tools == nil {
		return nil, apierr.New(apierr.InternalError, "model tool binding resolver not configured")
	}
	bindings, err := r.tools.List(ctx)
	if err != nil {
		return nil, err
	}
	webSearch := make(map[string]struct{}, len(bindings))
	for _, binding := range bindings {
		if binding.ToolType == ChatToolWebSearch {
			webSearch[binding.ModelSlug] = struct{}{}
		}
	}
	out := make([]*CatalogModel, 0, len(models))
	for _, model := range models {
		if model == nil {
			continue
		}
		copyModel := *model
		copyModel.SupportedTools = []string{}
		if _, enabled := webSearch[model.Slug]; enabled && len(SupportedChatToolAPIProtocols(model, ChatToolWebSearch)) > 0 {
			copyModel.SupportedTools = []string{ChatToolWebSearch}
		}
		out = append(out, &copyModel)
	}
	return out, nil
}

// ResolveModelEntitlement applies the stable precedence: active deny, active
// allow, then the model's default visibility.
func ResolveModelEntitlement(defaultVisibility string, entitlements []WorkspaceModelEntitlement) bool {
	allowed := false
	for _, entitlement := range entitlements {
		switch entitlement.Effect {
		case ModelEntitlementDeny:
			return false
		case ModelEntitlementAllow:
			allowed = true
		}
	}
	if allowed {
		return true
	}
	return defaultVisibility == ModelVisibilityPublic
}

func entitlementsByModel(items []WorkspaceModelEntitlement) map[string][]WorkspaceModelEntitlement {
	out := make(map[string][]WorkspaceModelEntitlement)
	for _, item := range items {
		slug := strings.TrimSpace(item.ModelSlug)
		if slug != "" {
			out[slug] = append(out[slug], item)
		}
	}
	return out
}

// AuthorizedModels returns an explicit model inventory for Gateway snapshots.
// Provider-catalog models are public by default; Platform-owned restricted
// models require an active Workspace grant.
func (r *ModelAccessResolver) AuthorizedModels(ctx context.Context, workspaceID int64) ([]*CatalogModel, error) {
	if r == nil || r.catalog == nil || r.repo == nil || workspaceID <= 0 {
		return nil, apierr.New(apierr.InternalError, "model access resolver not configured")
	}
	entitlements, err := r.repo.ListEntitlements(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	byModel := entitlementsByModel(entitlements)
	models, err := r.catalog.List(ctx, ModelFilter{Statuses: []string{"live", "preview", "beta"}})
	if err != nil {
		return nil, err
	}
	out := make([]*CatalogModel, 0, len(models)+1)
	seen := make(map[string]struct{}, len(models)+1)
	for _, model := range models {
		if model == nil || strings.TrimSpace(model.Slug) == "" || !ResolveModelEntitlement(ModelVisibilityPublic, byModel[model.Slug]) {
			continue
		}
		out = append(out, model)
		seen[model.Slug] = struct{}{}
	}
	virtual, err := r.repo.ListVirtualModels(ctx)
	if err != nil {
		return nil, err
	}
	for _, item := range virtual {
		if item == nil || item.Model == nil || !modelRuntimeStatus(item.Model.Status) {
			continue
		}
		if _, duplicate := seen[item.Model.Slug]; duplicate {
			continue
		}
		if ResolveModelEntitlement(item.DefaultVisibility, byModel[item.Model.Slug]) {
			out = append(out, item.Model)
		}
	}
	return r.attachToolBindings(ctx, out)
}

// AuthorizedVirtualModels returns only the virtual-model portion that may be
// merged into an authenticated Workspace catalog. An empty status filter keeps
// every runtime status so an explicitly granted preview model remains visible.
func (r *ModelAccessResolver) AuthorizedVirtualModels(ctx context.Context, workspaceID int64, filter ModelFilter) ([]*CatalogModel, error) {
	if r == nil || r.repo == nil || workspaceID <= 0 {
		return nil, apierr.New(apierr.InternalError, "model access resolver not configured")
	}
	entitlements, err := r.repo.ListEntitlements(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	byModel := entitlementsByModel(entitlements)
	virtual, err := r.repo.ListVirtualModels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*CatalogModel, 0, len(virtual))
	for _, item := range virtual {
		if item == nil || item.Model == nil || !modelRuntimeStatus(item.Model.Status) {
			continue
		}
		if !ResolveModelEntitlement(item.DefaultVisibility, byModel[item.Model.Slug]) || !MatchesModelFilter(item.Model, filter) {
			continue
		}
		out = append(out, item.Model)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].PublishTimestamp > out[j].PublishTimestamp
	})
	return out, nil
}

// AuthorizedVirtualModel resolves one virtual model under the same Workspace
// entitlement boundary used by the combined list. A nil result deliberately
// does not reveal whether the model exists or is merely unauthorized.
func (r *ModelAccessResolver) AuthorizedVirtualModel(ctx context.Context, workspaceID int64, slug string) (*CatalogModel, error) {
	if r == nil || r.repo == nil || workspaceID <= 0 {
		return nil, apierr.New(apierr.InternalError, "model access resolver not configured")
	}
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return nil, nil
	}
	item, err := r.repo.GetVirtualModel(ctx, slug)
	if err != nil || item == nil || item.Model == nil || !modelRuntimeStatus(item.Model.Status) {
		return nil, err
	}
	entitlements, err := r.repo.ListEntitlements(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if !ResolveModelEntitlement(item.DefaultVisibility, entitlementsByModel(entitlements)[slug]) {
		return nil, nil
	}
	return item.Model, nil
}

func modelRuntimeStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "live", "preview", "beta":
		return true
	default:
		return false
	}
}

func virtualChatCapable(model *CatalogModel) bool {
	if model == nil || !modelRuntimeStatus(model.Status) {
		return false
	}
	hasText := false
	for _, modality := range model.ModalityOutput {
		switch strings.ToLower(strings.TrimSpace(modality)) {
		case "text":
			hasText = true
		case "":
		default:
			return false
		}
	}
	if !hasText {
		return false
	}
	for _, protocol := range model.APIProtocols {
		if protocol == APIProtocolOpenAIChatCompletions {
			return true
		}
	}
	return false
}

// VisibleChatModels filters the explicit authorized inventory for the Console
// Chat picker. The default is chosen after filtering so Workspace switches
// cannot retain a hidden model.
func (r *ModelAccessResolver) VisibleChatModels(ctx context.Context, workspaceID int64) ([]*CatalogModel, string, error) {
	models, err := r.AuthorizedModels(ctx, workspaceID)
	if err != nil {
		return nil, "", err
	}
	virtualModels, err := r.repo.ListVirtualModels(ctx)
	if err != nil {
		return nil, "", err
	}
	virtualBySlug := make(map[string]struct{}, len(virtualModels))
	for _, item := range virtualModels {
		if item != nil && item.Model != nil {
			virtualBySlug[item.Model.Slug] = struct{}{}
		}
	}
	out := make([]*CatalogModel, 0, len(models))
	defaultSlug := ""
	for _, model := range models {
		_, isVirtual := virtualBySlug[model.Slug]
		if (!isVirtual && !IsChatCapableModel(model)) || (isVirtual && !virtualChatCapable(model)) {
			continue
		}
		out = append(out, model)
		if defaultSlug == "" {
			defaultSlug = model.Slug
		}
		if !isVirtual && strings.EqualFold(model.Family, "Anthropic") {
			defaultSlug = model.Slug
		}
	}
	return out, defaultSlug, nil
}

func (r *ModelAccessResolver) IsAuthorized(ctx context.Context, workspaceID int64, modelSlug string) (bool, error) {
	modelSlug = strings.TrimSpace(modelSlug)
	if modelSlug == "" {
		return false, nil
	}
	models, err := r.AuthorizedModels(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	for _, model := range models {
		if model != nil && model.Slug == modelSlug {
			return true, nil
		}
	}
	return false, nil
}

func (r *ModelAccessResolver) SupportsTool(ctx context.Context, modelSlug, toolType string) (bool, error) {
	if r == nil || r.tools == nil || r.catalog == nil {
		return false, apierr.New(apierr.InternalError, "model tool binding resolver not configured")
	}
	toolType, err := normalizeModelToolType(toolType)
	if err != nil {
		return false, err
	}
	modelSlug = strings.TrimSpace(modelSlug)
	enabled, err := r.tools.IsEnabled(ctx, modelSlug, toolType)
	if err != nil || !enabled {
		return false, err
	}
	model, err := r.catalog.Get(ctx, modelSlug)
	if err != nil || model == nil {
		return false, err
	}
	return len(SupportedChatToolAPIProtocols(model, toolType)) > 0, nil
}

// ModelEntitlementUsecase owns internal-admin mutations. A persisted change is
// not reported successful until all API-key snapshots have been refreshed.
type ModelEntitlementUsecase struct {
	repo  ModelAccessRepo
	cache WorkspaceAPIKeyRefresher
	log   *log.Helper
}

func NewModelEntitlementUsecase(repo ModelAccessRepo, cache WorkspaceAPIKeyRefresher, logger log.Logger) *ModelEntitlementUsecase {
	return &ModelEntitlementUsecase{repo: repo, cache: cache, log: log.NewHelper(logger)}
}

func (uc *ModelEntitlementUsecase) requireWorkspace(ctx context.Context, workspaceID int64) error {
	if workspaceID <= 0 {
		return apierr.New(apierr.ValidationFailed, "workspace_id is required")
	}
	exists, err := uc.repo.WorkspaceExists(ctx, workspaceID)
	if err != nil {
		return err
	}
	if !exists {
		return apierr.New(apierr.ResourceNotFound, "workspace not found")
	}
	return nil
}

func (uc *ModelEntitlementUsecase) List(ctx context.Context, workspaceID int64) ([]WorkspaceModelEntitlement, error) {
	if err := uc.requireWorkspace(ctx, workspaceID); err != nil {
		return nil, err
	}
	items, err := uc.repo.ListEntitlements(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].ModelSlug != items[j].ModelSlug {
			return items[i].ModelSlug < items[j].ModelSlug
		}
		return items[i].Source < items[j].Source
	})
	return items, nil
}

func (uc *ModelEntitlementUsecase) Set(ctx context.Context, item WorkspaceModelEntitlement) (*WorkspaceModelEntitlement, error) {
	item.ModelSlug = strings.TrimSpace(item.ModelSlug)
	item.Effect = strings.ToLower(strings.TrimSpace(item.Effect))
	item.Source = strings.ToLower(strings.TrimSpace(item.Source))
	if err := uc.requireWorkspace(ctx, item.WorkspaceID); err != nil {
		return nil, err
	}
	virtual, err := uc.repo.GetVirtualModel(ctx, item.ModelSlug)
	if err != nil {
		return nil, err
	}
	if virtual == nil || virtual.DefaultVisibility != ModelVisibilityRestricted {
		return nil, apierr.New(apierr.ValidationFailed, "model is not a restricted virtual model")
	}
	if item.Effect != ModelEntitlementAllow && item.Effect != ModelEntitlementDeny {
		return nil, apierr.New(apierr.ValidationFailed, "effect must be allow or deny")
	}
	switch item.Source {
	case ModelEntitlementSourceManual, ModelEntitlementSourcePlan, ModelEntitlementSourceRollout, ModelEntitlementSourceExperiment:
	default:
		return nil, apierr.New(apierr.ValidationFailed, "invalid entitlement source")
	}
	stored, err := uc.repo.UpsertEntitlement(ctx, item)
	if err != nil {
		return nil, err
	}
	if uc.cache == nil {
		return nil, apierr.New(apierr.InternalError, "api key cache refresher not configured")
	}
	if err := uc.cache.RefreshWorkspace(ctx, item.WorkspaceID); err != nil {
		return nil, err
	}
	return stored, nil
}

func (uc *ModelEntitlementUsecase) Delete(ctx context.Context, workspaceID int64, modelSlug, source string) error {
	modelSlug = strings.TrimSpace(modelSlug)
	source = strings.ToLower(strings.TrimSpace(source))
	if workspaceID <= 0 || modelSlug == "" || source == "" {
		return apierr.New(apierr.ValidationFailed, "workspace_id, model_slug and source are required")
	}
	if err := uc.requireWorkspace(ctx, workspaceID); err != nil {
		return err
	}
	if err := uc.repo.DeleteEntitlement(ctx, workspaceID, modelSlug, source); err != nil {
		return err
	}
	if uc.cache == nil {
		return apierr.New(apierr.InternalError, "api key cache refresher not configured")
	}
	return uc.cache.RefreshWorkspace(ctx, workspaceID)
}
