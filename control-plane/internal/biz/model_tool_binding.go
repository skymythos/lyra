package biz

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// ModelToolBinding is the Platform-owned authorization between one concrete
// provider model and one managed tool. Missing bindings are deny-by-default.
type ModelToolBinding struct {
	ModelSlug string
	ToolType  string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type ModelToolBindingRepo interface {
	List(context.Context) ([]ModelToolBinding, error)
	IsEnabled(context.Context, string, string) (bool, error)
	SetEnabled(context.Context, string, string, bool) error
}

type ModelToolBindingView struct {
	ModelSlug             string   `json:"model_slug"`
	Family                string   `json:"family"`
	Status                string   `json:"status"`
	APIProtocols          []string `json:"api_protocols"`
	WebSearchAPIProtocols []string `json:"web_search_api_protocols"`
	ToolType              string   `json:"tool_type"`
	Eligible              bool     `json:"eligible"`
	Enabled               bool     `json:"enabled"`
}

// ModelToolBindingUsecase owns the global model/tool relationship. Provider
// adapters answer how a tool can run; this aggregate alone answers whether it
// may run for a model.
type ModelToolBindingUsecase struct {
	repo    ModelToolBindingRepo
	catalog CatalogRepo
	cache   APIKeyCacheWriter
}

func NewModelToolBindingUsecase(repo ModelToolBindingRepo, catalog CatalogRepo, cache APIKeyCacheWriter) *ModelToolBindingUsecase {
	return &ModelToolBindingUsecase{repo: repo, catalog: catalog, cache: cache}
}

func normalizeModelToolType(toolType string) (string, error) {
	toolType = strings.ToLower(strings.TrimSpace(toolType))
	if toolType != ChatToolWebSearch {
		return "", apierr.New(apierr.ValidationFailed, "unsupported model tool")
	}
	return toolType, nil
}

func (uc *ModelToolBindingUsecase) List(ctx context.Context) ([]ModelToolBindingView, error) {
	if uc == nil || uc.repo == nil || uc.catalog == nil {
		return nil, apierr.New(apierr.InternalError, "model tool binding is not configured")
	}
	models, err := uc.catalog.List(ctx, ModelFilter{Statuses: []string{"live", "preview", "beta"}})
	if err != nil {
		return nil, err
	}
	bindings, err := uc.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	enabled := make(map[string]struct{}, len(bindings))
	for _, binding := range bindings {
		if binding.ToolType == ChatToolWebSearch {
			enabled[strings.TrimSpace(binding.ModelSlug)] = struct{}{}
		}
	}
	items := make([]ModelToolBindingView, 0, len(models))
	for _, model := range models {
		if model == nil || !IsChatCapableModel(model) {
			continue
		}
		_, bound := enabled[model.Slug]
		webSearchProtocols := SupportedChatToolAPIProtocols(model, ChatToolWebSearch)
		eligible := len(webSearchProtocols) > 0
		items = append(items, ModelToolBindingView{
			ModelSlug: model.Slug, Family: model.Family, Status: model.Status,
			APIProtocols:          append([]string(nil), model.APIProtocols...),
			WebSearchAPIProtocols: webSearchProtocols, ToolType: ChatToolWebSearch,
			Eligible: eligible, Enabled: bound && eligible,
		})
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].ModelSlug < items[j].ModelSlug })
	return items, nil
}

func (uc *ModelToolBindingUsecase) Set(ctx context.Context, modelSlug, toolType string, enabled bool) (*ModelToolBindingView, error) {
	if uc == nil || uc.repo == nil || uc.catalog == nil || uc.cache == nil {
		return nil, apierr.New(apierr.InternalError, "model tool binding is not configured")
	}
	modelSlug = strings.TrimSpace(modelSlug)
	if modelSlug == "" {
		return nil, apierr.New(apierr.ValidationFailed, "model_slug is invalid")
	}
	toolType, err := normalizeModelToolType(toolType)
	if err != nil {
		return nil, err
	}
	model, err := uc.catalog.Get(ctx, modelSlug)
	if err != nil {
		return nil, err
	}
	if model == nil || !modelRuntimeStatus(model.Status) || !IsChatCapableModel(model) {
		return nil, apierr.New(apierr.ResourceNotFound, "model not found")
	}
	webSearchProtocols := SupportedChatToolAPIProtocols(model, toolType)
	eligible := len(webSearchProtocols) > 0
	if enabled && !eligible {
		return nil, apierr.New(apierr.ValidationFailed, "model has no supported WebSearch protocol")
	}
	if err := uc.repo.SetEnabled(ctx, modelSlug, toolType, enabled); err != nil {
		return nil, err
	}
	if _, err := uc.cache.HydrateAll(ctx); err != nil {
		return nil, apierr.New(apierr.InternalError, "model tool binding propagation failed").WithCause(err)
	}
	return &ModelToolBindingView{
		ModelSlug: model.Slug, Family: model.Family, Status: model.Status,
		APIProtocols:          append([]string(nil), model.APIProtocols...),
		WebSearchAPIProtocols: webSearchProtocols, ToolType: toolType,
		Eligible: eligible, Enabled: enabled && eligible,
	}, nil
}

func (uc *ModelToolBindingUsecase) IsEnabled(ctx context.Context, modelSlug, toolType string) (bool, error) {
	if uc == nil || uc.repo == nil {
		return false, apierr.New(apierr.InternalError, "model tool binding is not configured")
	}
	toolType, err := normalizeModelToolType(toolType)
	if err != nil {
		return false, err
	}
	return uc.repo.IsEnabled(ctx, strings.TrimSpace(modelSlug), toolType)
}
