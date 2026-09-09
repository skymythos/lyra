package biz

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
)

type webSearchRegistryRepoStub struct {
	row *SystemConfig
}

func (r *webSearchRegistryRepoStub) Get(_ context.Context, key string) (*SystemConfig, error) {
	if r.row == nil || r.row.Key != key {
		return nil, nil
	}
	copy := *r.row
	copy.Value = append(json.RawMessage(nil), r.row.Value...)
	return &copy, nil
}

func (r *webSearchRegistryRepoStub) List(context.Context) ([]SystemConfig, error) {
	if r.row == nil {
		return nil, nil
	}
	return []SystemConfig{*r.row}, nil
}

func (r *webSearchRegistryRepoStub) Upsert(_ context.Context, key string, value json.RawMessage, _ *int64) error {
	r.row = &SystemConfig{Key: key, Value: append(json.RawMessage(nil), value...)}
	return nil
}

type webSearchProjectorStub struct {
	registry WebSearchRegistry
	calls    int
}

func (p *webSearchProjectorStub) ProjectWebSearchRegistry(_ context.Context, registry WebSearchRegistry) (int64, error) {
	p.registry = registry
	p.calls++
	return int64(p.calls), nil
}

func webSearchRegistryFixture() WebSearchRegistry {
	return WebSearchRegistry{SchemaVersion: WebSearchRegistrySchemaVersion, Providers: map[string]WebSearchProviderConfig{
		WebSearchProviderFirecrawl:  {Enabled: true, BaseURL: "https://api.firecrawl.dev", APIKey: "firecrawl-secret", TimeoutMS: 10000, Priority: 10},
		WebSearchProviderExa:        {Enabled: true, BaseURL: "https://api.exa.ai", APIKey: "exa-secret", TimeoutMS: 12000, Priority: 20},
		WebSearchProviderPerplexity: {Enabled: true, BaseURL: "https://api.perplexity.ai", APIKey: "perplexity-secret", TimeoutMS: 15000, Priority: 30},
		WebSearchProviderAliyunWebSearch: {
			Enabled: true, BaseURL: "https://cloud-iqs.aliyuncs.com", EngineType: "LiteAdvanced",
			APIKey: "aliyun-secret", TimeoutMS: 20000, Priority: 40,
		},
	}}
}

func newSystemConfigUsecaseForWebSearchTest(repo *webSearchRegistryRepoStub) (*SystemConfigUsecase, *configcrypt.Manager) {
	crypt := configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	return NewSystemConfigUsecase(repo, crypt, live.New(nil), nil, nil, log.DefaultLogger), crypt
}

func TestSystemConfigWebSearchEncryptsMasksAndPreservesEmptySecrets(t *testing.T) {
	repo := &webSearchRegistryRepoStub{}
	uc, crypt := newSystemConfigUsecaseForWebSearchTest(repo)
	registry := webSearchRegistryFixture()
	raw, _ := json.Marshal(registry)
	if err := uc.Set(context.Background(), SystemConfigKeyWebSearch, raw, nil); err != nil {
		t.Fatal(err)
	}
	if repo.row == nil || strings.Contains(string(repo.row.Value), "firecrawl-secret") || !strings.Contains(string(repo.row.Value), configcrypt.EncMarker) {
		t.Fatalf("stored registry leaked or missed ciphertext: %s", repo.row.Value)
	}
	masked, err := uc.GetMasked(context.Background(), SystemConfigKeyWebSearch)
	if err != nil || !strings.Contains(string(masked.Value), `"api_key":"***"`) || strings.Contains(string(masked.Value), "firecrawl-secret") {
		t.Fatalf("masked=%s err=%v", masked.Value, err)
	}

	for kind, provider := range registry.Providers {
		provider.APIKey = ""
		if kind == WebSearchProviderExa {
			provider.APIKey = configcrypt.MaskedValue
		}
		registry.Providers[kind] = provider
	}
	raw, _ = json.Marshal(registry)
	if err := uc.Set(context.Background(), SystemConfigKeyWebSearch, raw, nil); err != nil {
		t.Fatal(err)
	}
	var stored WebSearchRegistry
	if err := json.Unmarshal(repo.row.Value, &stored); err != nil {
		t.Fatal(err)
	}
	for kind, provider := range stored.Providers {
		plain, err := crypt.Decrypt(provider.APIKey)
		if err != nil || plain == "" {
			t.Fatalf("provider %s secret was not preserved: %q %v", kind, plain, err)
		}
	}
}

func TestSystemConfigWebSearchValidatesKindsHostsAndTypedLimits(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*WebSearchRegistry)
	}{
		{name: "unknown kind", mutate: func(r *WebSearchRegistry) { r.Providers["openai_chat"] = r.Providers[WebSearchProviderFirecrawl] }},
		{name: "missing kind", mutate: func(r *WebSearchRegistry) { delete(r.Providers, WebSearchProviderExa) }},
		{name: "firecrawl host", mutate: func(r *WebSearchRegistry) {
			p := r.Providers[WebSearchProviderFirecrawl]
			p.BaseURL = "https://evil.example"
			r.Providers[WebSearchProviderFirecrawl] = p
		}},
		{name: "aliyun old opensearch endpoint", mutate: func(r *WebSearchRegistry) {
			p := r.Providers[WebSearchProviderAliyunWebSearch]
			p.BaseURL = "https://tenant.opensearch.aliyuncs.com/v3/openapi/workspaces/default/web-search/ops-web-search-001"
			r.Providers[WebSearchProviderAliyunWebSearch] = p
		}},
		{name: "aliyun path", mutate: func(r *WebSearchRegistry) {
			p := r.Providers[WebSearchProviderAliyunWebSearch]
			p.BaseURL = "https://cloud-iqs.aliyuncs.com/search"
			r.Providers[WebSearchProviderAliyunWebSearch] = p
		}},
		{name: "aliyun host suffix spoof", mutate: func(r *WebSearchRegistry) {
			p := r.Providers[WebSearchProviderAliyunWebSearch]
			p.BaseURL = "https://cloud-iqs.aliyuncs.com.evil.example"
			r.Providers[WebSearchProviderAliyunWebSearch] = p
		}},
		{name: "aliyun engine type", mutate: func(r *WebSearchRegistry) {
			p := r.Providers[WebSearchProviderAliyunWebSearch]
			p.EngineType = "Deep"
			r.Providers[WebSearchProviderAliyunWebSearch] = p
		}},
		{name: "engine type on another provider", mutate: func(r *WebSearchRegistry) {
			p := r.Providers[WebSearchProviderExa]
			p.EngineType = "Generic"
			r.Providers[WebSearchProviderExa] = p
		}},
		{name: "enabled empty key", mutate: func(r *WebSearchRegistry) {
			p := r.Providers[WebSearchProviderPerplexity]
			p.APIKey = ""
			r.Providers[WebSearchProviderPerplexity] = p
		}},
		{name: "timeout", mutate: func(r *WebSearchRegistry) {
			p := r.Providers[WebSearchProviderExa]
			p.TimeoutMS = 0
			r.Providers[WebSearchProviderExa] = p
		}},
		{name: "explicit port", mutate: func(r *WebSearchRegistry) {
			p := r.Providers[WebSearchProviderFirecrawl]
			p.BaseURL = "https://api.firecrawl.dev:443"
			r.Providers[WebSearchProviderFirecrawl] = p
		}},
		{name: "zero priority", mutate: func(r *WebSearchRegistry) {
			p := r.Providers[WebSearchProviderExa]
			p.Priority = 0
			r.Providers[WebSearchProviderExa] = p
		}},
		{name: "duplicate priority", mutate: func(r *WebSearchRegistry) {
			p := r.Providers[WebSearchProviderExa]
			p.Priority = r.Providers[WebSearchProviderFirecrawl].Priority
			r.Providers[WebSearchProviderExa] = p
		}},
		{name: "schema", mutate: func(r *WebSearchRegistry) { r.SchemaVersion = 3 }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := &webSearchRegistryRepoStub{}
			uc, _ := newSystemConfigUsecaseForWebSearchTest(repo)
			registry := webSearchRegistryFixture()
			tt.mutate(&registry)
			raw, _ := json.Marshal(registry)
			if err := uc.Set(context.Background(), SystemConfigKeyWebSearch, raw, nil); err == nil {
				t.Fatalf("accepted invalid registry: %s", raw)
			}
		})
	}
}

func TestWebSearchRegistryRejectsLegacySchema(t *testing.T) {
	registry := webSearchRegistryFixture()
	registry.SchemaVersion = 1
	aliyun := registry.Providers[WebSearchProviderAliyunWebSearch]
	aliyun.EngineType = ""
	registry.Providers[WebSearchProviderAliyunWebSearch] = aliyun

	if _, err := normalizeWebSearchRegistry(registry); err == nil {
		t.Fatal("legacy schema accepted")
	}
}

func TestWebSearchRuntimeProvidersExcludeDisabledSecrets(t *testing.T) {
	registry := webSearchRegistryFixture()
	disabled := registry.Providers[WebSearchProviderExa]
	disabled.Enabled = false
	registry.Providers[WebSearchProviderExa] = disabled

	providers := registry.RuntimeProviders()
	if len(providers) != 3 {
		t.Fatalf("providers=%#v", providers)
	}
	for _, provider := range providers {
		if provider.Kind == WebSearchProviderExa || provider.APIKey == "exa-secret" {
			t.Fatalf("disabled provider leaked into runtime projection: %#v", providers)
		}
	}
}

func TestWebSearchRegistryRefreshProjectsDecryptedCanonicalProviders(t *testing.T) {
	repo := &webSearchRegistryRepoStub{}
	systemUC, crypt := newSystemConfigUsecaseForWebSearchTest(repo)
	registry := webSearchRegistryFixture()
	raw, _ := json.Marshal(registry)
	if err := systemUC.Set(context.Background(), SystemConfigKeyWebSearch, raw, nil); err != nil {
		t.Fatal(err)
	}
	projector := &webSearchProjectorStub{}
	uc := NewWebSearchRegistryUsecase(repo, crypt, projector)
	if generation, err := uc.RefreshProjection(context.Background()); err != nil || generation != 1 {
		t.Fatalf("RefreshProjection() = (%d, %v)", generation, err)
	}
	providers := projector.registry.RuntimeProviders()
	if len(providers) != 4 || providers[0].Kind != WebSearchProviderFirecrawl || providers[0].APIKey != "firecrawl-secret" || providers[0].TimeoutMS != 10000 {
		t.Fatalf("projected providers=%#v", providers)
	}
	masked, err := uc.GetMasked(context.Background())
	if err != nil || masked.Providers[WebSearchProviderAliyunWebSearch].APIKey != configcrypt.MaskedValue {
		t.Fatalf("masked registry=%#v err=%v", masked, err)
	}
}
