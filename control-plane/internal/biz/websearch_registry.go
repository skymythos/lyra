package biz

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
)

const (
	SystemConfigKeyWebSearch       = "web_search"
	WebSearchRegistrySchemaVersion = 2

	WebSearchProviderFirecrawl        = "firecrawl"
	WebSearchProviderExa              = "exa"
	WebSearchProviderPerplexity       = "perplexity"
	WebSearchProviderAliyunWebSearch  = "aliyun_websearch"
	WebSearchAliyunEngineGeneric      = "Generic"
	WebSearchAliyunEngineLiteAdvanced = "LiteAdvanced"
)

var webSearchProviderKinds = map[string]struct{}{
	WebSearchProviderFirecrawl:       {},
	WebSearchProviderExa:             {},
	WebSearchProviderPerplexity:      {},
	WebSearchProviderAliyunWebSearch: {},
}

type WebSearchProviderConfig struct {
	Enabled    bool   `json:"enabled"`
	BaseURL    string `json:"base_url"`
	APIKey     string `json:"api_key"`
	TimeoutMS  int    `json:"timeout_ms"`
	Priority   int    `json:"priority"`
	EngineType string `json:"engine_type,omitempty"`
}

// WebSearchRegistry is the encrypted system_configs.web_search contract.
// Provider kind is the map key so generic dotted-path masking can protect each
// secret without any array-shaped escape hatch.
type WebSearchRegistry struct {
	SchemaVersion int                                `json:"schema_version"`
	Providers     map[string]WebSearchProviderConfig `json:"providers"`
}

// WebSearchRuntimeProvider is the canonical array element projected to Redis.
type WebSearchRuntimeProvider struct {
	Kind       string `json:"kind"`
	Enabled    bool   `json:"enabled"`
	BaseURL    string `json:"base_url"`
	APIKey     string `json:"api_key"`
	TimeoutMS  int    `json:"timeout_ms"`
	Priority   int    `json:"priority"`
	EngineType string `json:"engine_type,omitempty"`
}

func (r WebSearchRegistry) RuntimeProviders() []WebSearchRuntimeProvider {
	providers := make([]WebSearchRuntimeProvider, 0, len(r.Providers))
	for kind, cfg := range r.Providers {
		if !cfg.Enabled {
			continue
		}
		providers = append(providers, WebSearchRuntimeProvider{
			Kind: kind, Enabled: cfg.Enabled, BaseURL: cfg.BaseURL, APIKey: cfg.APIKey,
			TimeoutMS: cfg.TimeoutMS, Priority: cfg.Priority, EngineType: cfg.EngineType,
		})
	}
	sort.Slice(providers, func(i, j int) bool {
		if providers[i].Priority == providers[j].Priority {
			return providers[i].Kind < providers[j].Kind
		}
		return providers[i].Priority < providers[j].Priority
	})
	return providers
}

type WebSearchRuntimeProjector interface {
	ProjectWebSearchRegistry(context.Context, WebSearchRegistry) (int64, error)
}

// WebSearchRegistryUsecase owns decrypted reads and periodic runtime
// convergence. Writes reuse SystemConfigUsecase so masking, empty-secret
// preservation and encryption have one implementation.
type WebSearchRegistryUsecase struct {
	repo      SystemConfigRepo
	crypt     *configcrypt.Manager
	projector WebSearchRuntimeProjector
}

func NewWebSearchRegistryUsecase(repo SystemConfigRepo, crypt *configcrypt.Manager, projector WebSearchRuntimeProjector) *WebSearchRegistryUsecase {
	return &WebSearchRegistryUsecase{repo: repo, crypt: crypt, projector: projector}
}

func (uc *WebSearchRegistryUsecase) GetMasked(ctx context.Context) (*WebSearchRegistry, error) {
	registry, err := uc.loadPlain(ctx)
	if err != nil {
		return nil, err
	}
	for kind, provider := range registry.Providers {
		if provider.APIKey != "" {
			provider.APIKey = configcrypt.MaskedValue
		}
		registry.Providers[kind] = provider
	}
	return &registry, nil
}

func (uc *WebSearchRegistryUsecase) RefreshProjection(ctx context.Context) (int64, error) {
	registry, err := uc.loadPlain(ctx)
	if err != nil {
		return 0, err
	}
	if uc.projector == nil {
		return 0, nil
	}
	return uc.projector.ProjectWebSearchRegistry(ctx, registry)
}

func (uc *WebSearchRegistryUsecase) loadPlain(ctx context.Context) (WebSearchRegistry, error) {
	row, err := uc.repo.Get(ctx, SystemConfigKeyWebSearch)
	if err != nil {
		return WebSearchRegistry{}, err
	}
	if row == nil {
		return WebSearchRegistry{SchemaVersion: WebSearchRegistrySchemaVersion, Providers: map[string]WebSearchProviderConfig{}}, nil
	}
	var registry WebSearchRegistry
	if err := json.Unmarshal(row.Value, &registry); err != nil {
		return WebSearchRegistry{}, fmt.Errorf("decode web_search registry: %w", err)
	}
	for kind, provider := range registry.Providers {
		provider.APIKey, err = uc.crypt.Decrypt(provider.APIKey)
		if err != nil {
			return WebSearchRegistry{}, fmt.Errorf("decrypt web_search provider %s: %w", kind, err)
		}
		registry.Providers[kind] = provider
	}
	return normalizeWebSearchRegistry(registry)
}

func normalizeWebSearchRegistry(registry WebSearchRegistry) (WebSearchRegistry, error) {
	if registry.SchemaVersion != WebSearchRegistrySchemaVersion {
		return WebSearchRegistry{}, fmt.Errorf("schema_version must be %d", WebSearchRegistrySchemaVersion)
	}
	if registry.Providers == nil {
		return WebSearchRegistry{}, fmt.Errorf("providers is required")
	}
	if len(registry.Providers) != len(webSearchProviderKinds) {
		return WebSearchRegistry{}, fmt.Errorf("providers must contain exactly the four supported kinds")
	}
	priorities := make(map[int]string, len(registry.Providers))
	for kind, provider := range registry.Providers {
		if _, known := webSearchProviderKinds[kind]; !known {
			return WebSearchRegistry{}, fmt.Errorf("unknown provider kind: %s", kind)
		}
		if provider.Enabled && strings.TrimSpace(provider.APIKey) == "" {
			return WebSearchRegistry{}, fmt.Errorf("providers.%s.api_key is required when enabled", kind)
		}
		if provider.TimeoutMS < 1000 || provider.TimeoutMS > 60000 {
			return WebSearchRegistry{}, fmt.Errorf("providers.%s.timeout_ms must be between 1000 and 60000", kind)
		}
		if provider.Priority < 1 || provider.Priority > 1000 {
			return WebSearchRegistry{}, fmt.Errorf("providers.%s.priority must be between 1 and 1000", kind)
		}
		if other, duplicate := priorities[provider.Priority]; duplicate {
			return WebSearchRegistry{}, fmt.Errorf("providers.%s.priority duplicates providers.%s.priority", kind, other)
		}
		priorities[provider.Priority] = kind
		baseURL, err := normalizeWebSearchBaseURL(kind, provider.BaseURL)
		if err != nil {
			return WebSearchRegistry{}, fmt.Errorf("providers.%s.base_url: %w", kind, err)
		}
		provider.BaseURL = baseURL
		provider.APIKey = strings.TrimSpace(provider.APIKey)
		provider.EngineType = strings.TrimSpace(provider.EngineType)
		switch kind {
		case WebSearchProviderAliyunWebSearch:
			if provider.EngineType != WebSearchAliyunEngineGeneric && provider.EngineType != WebSearchAliyunEngineLiteAdvanced {
				return WebSearchRegistry{}, fmt.Errorf("providers.%s.engine_type must be Generic or LiteAdvanced", kind)
			}
		default:
			if provider.EngineType != "" {
				return WebSearchRegistry{}, fmt.Errorf("providers.%s.engine_type is only valid for aliyun_websearch", kind)
			}
		}
		registry.Providers[kind] = provider
	}
	return registry, nil
}

func validateWebSearchRegistry(registry WebSearchRegistry) error {
	_, err := normalizeWebSearchRegistry(registry)
	return err
}

func normalizeWebSearchBaseURL(kind, raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("must be an HTTPS URL without credentials, query or fragment")
	}
	if u.Port() != "" {
		return "", fmt.Errorf("explicit ports are not allowed")
	}
	host := strings.ToLower(u.Hostname())
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	switch kind {
	case WebSearchProviderFirecrawl:
		if host != "api.firecrawl.dev" || path != "" {
			return "", fmt.Errorf("must use https://api.firecrawl.dev")
		}
	case WebSearchProviderExa:
		if host != "api.exa.ai" || path != "" {
			return "", fmt.Errorf("must use https://api.exa.ai")
		}
	case WebSearchProviderPerplexity:
		if host != "api.perplexity.ai" || path != "" {
			return "", fmt.Errorf("must use https://api.perplexity.ai")
		}
	case WebSearchProviderAliyunWebSearch:
		if host != "cloud-iqs.aliyuncs.com" || path != "" {
			return "", fmt.Errorf("must use https://cloud-iqs.aliyuncs.com")
		}
	default:
		return "", fmt.Errorf("unknown provider kind")
	}
	u.Host = host
	return strings.TrimRight(u.String(), "/"), nil
}
