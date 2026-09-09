package biz

import (
	"context"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type providerUpstreamTestRepo struct {
	upserted ProviderUpstream
	current  *ProviderUpstream
}

func (r *providerUpstreamTestRepo) Get(context.Context, string) (*ProviderUpstream, error) {
	return r.current, nil
}

func TestProviderUpstreamSetRejectsUnsafeBaseURL(t *testing.T) {
	uc := NewProviderUpstreamUsecase(&providerUpstreamTestRepo{}, nil, &conf.Data{ProviderUpstreamAllowedHosts: "1.1.1.1"}, log.NewStdLogger(nil))
	for _, raw := range []string{
		"http://api.example.com",
		"https://127.0.0.1:8443",
		"https://169.254.169.254/latest/meta-data",
		"https://user:pass@api.example.com",
	} {
		if err := uc.Set(context.Background(), ProviderUpstream{Family: "openai", BaseURL: raw, APIKey: "secret"}); err == nil {
			t.Fatalf("Set(%q) expected error", raw)
		}
	}
}

func TestProviderUpstreamSetMaskedKeyPreservesStoredSecret(t *testing.T) {
	repo := &providerUpstreamTestRepo{current: &ProviderUpstream{Family: "openai", APIKey: "stored-secret"}}
	uc := NewProviderUpstreamUsecase(repo, nil, &conf.Data{ProviderUpstreamAllowedHosts: "1.1.1.1"}, log.NewStdLogger(nil))
	if err := uc.Set(context.Background(), ProviderUpstream{
		Family: "openai", BaseURL: "https://1.1.1.1", PreserveAPIKey: true,
	}); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if repo.upserted.APIKey != "stored-secret" {
		t.Fatalf("APIKey = %q, want preserved secret", repo.upserted.APIKey)
	}
}

func (r *providerUpstreamTestRepo) List(context.Context) ([]ProviderUpstream, error) {
	return nil, nil
}

func (r *providerUpstreamTestRepo) Upsert(_ context.Context, up ProviderUpstream) error {
	r.upserted = up
	return nil
}

type providerUpstreamTestCache struct {
	hydrateAllCalls int
}

func (*providerUpstreamTestCache) OnAPIKeyChange(context.Context, int64)         {}
func (*providerUpstreamTestCache) OnWorkspaceChange(context.Context, int64)      {}
func (*providerUpstreamTestCache) RefreshWorkspace(context.Context, int64) error { return nil }
func (*providerUpstreamTestCache) HydrateBySecretHash(context.Context, string) (int64, bool, error) {
	return 0, false, nil
}
func (*providerUpstreamTestCache) DeleteByHashes(context.Context, int64, []string) {}
func (c *providerUpstreamTestCache) HydrateAll(context.Context) (int, error) {
	c.hydrateAllCalls++
	return 1, nil
}

func TestProviderUpstreamSetRefreshesGatewaySnapshots(t *testing.T) {
	repo := &providerUpstreamTestRepo{}
	cache := &providerUpstreamTestCache{}
	uc := NewProviderUpstreamUsecase(repo, cache, &conf.Data{ProviderUpstreamAllowedHosts: "1.1.1.1"}, log.NewStdLogger(nil))

	err := uc.Set(context.Background(), ProviderUpstream{
		Family:  " anthropic ",
		BaseURL: " https://1.1.1.1 ",
		APIKey:  " provider-secret ",
	})
	if err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if repo.upserted.Family != "anthropic" || repo.upserted.BaseURL != "https://1.1.1.1" {
		t.Fatalf("Upsert() got %+v", repo.upserted)
	}
	if cache.hydrateAllCalls != 1 {
		t.Fatalf("HydrateAll() calls = %d, want 1", cache.hydrateAllCalls)
	}
}
