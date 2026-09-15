package biz

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// ProviderUpstream is one upstream provider family's real base URL + API key.
// Written verbatim into every apikey's :cfg (upstream_base_url, upstream_api_key)
// so llm-gateway proxies direct without a config-sync roundtrip.
type ProviderUpstream struct {
	Family         string
	BaseURL        string
	APIKey         string
	PreserveAPIKey bool
	UpdatedAt      time.Time
}

// ProviderUpstreamRepo is the persistence port for provider upstreams.
type ProviderUpstreamRepo interface {
	Get(ctx context.Context, family string) (*ProviderUpstream, error)
	List(ctx context.Context) ([]ProviderUpstream, error)
	Upsert(ctx context.Context, up ProviderUpstream) error
}

// ProviderUpstreamLookupPort is the read-only slice used by :cfg writer.
type ProviderUpstreamLookupPort interface {
	Get(ctx context.Context, family string) (*ProviderUpstream, error)
	List(ctx context.Context) ([]ProviderUpstream, error)
}

// ProviderUpstreamUsecase administers provider upstreams (internal admin API).
type ProviderUpstreamUsecase struct {
	repo  ProviderUpstreamRepo
	cache APIKeyCacheWriter
	log   *log.Helper
}

// NewProviderUpstreamUsecase constructs the provider-upstream usecase.
func NewProviderUpstreamUsecase(repo ProviderUpstreamRepo, cache APIKeyCacheWriter, logger log.Logger) *ProviderUpstreamUsecase {
	return &ProviderUpstreamUsecase{repo: repo, cache: cache, log: log.NewHelper(logger)}
}

// Set upserts one provider upstream after validation.
func (uc *ProviderUpstreamUsecase) Set(ctx context.Context, in ProviderUpstream) error {
	in.Family = strings.TrimSpace(in.Family)
	in.BaseURL = strings.TrimSpace(in.BaseURL)
	in.APIKey = strings.TrimSpace(in.APIKey)
	if in.Family == "" {
		return apierr.New(apierr.ValidationFailed, "family is required")
	}
	if in.BaseURL == "" {
		return apierr.New(apierr.ValidationFailed, "base_url is required")
	}
	if err := ValidateProviderUpstreamBaseURL(in.BaseURL); err != nil {
		return err
	}
	if in.PreserveAPIKey {
		current, err := uc.repo.Get(ctx, in.Family)
		if err != nil {
			return err
		}
		if current == nil || current.APIKey == "" {
			return apierr.New(apierr.ValidationFailed, "api_key is required")
		}
		in.APIKey = current.APIKey
		in.PreserveAPIKey = false
	}
	if in.APIKey == "" {
		return apierr.New(apierr.ValidationFailed, "api_key is required")
	}
	if err := uc.repo.Upsert(ctx, in); err != nil {
		return err
	}
	// Every gateway snapshot embeds the provider base URL and credential. A DB
	// upsert alone therefore leaves already-hydrated keys routing to the stale
	// provider indefinitely. Rebuild them immediately; HydrateAll logs and
	// skips individual bad rows while still refreshing the healthy keys.
	if uc.cache != nil {
		if _, err := uc.cache.HydrateAll(ctx); err != nil {
			uc.log.Warnw("msg", "provider upstream saved but apikey cache refresh failed", "err", err, "family", in.Family)
		}
	}
	return nil
}

// ValidateProviderUpstreamBaseURL accepts any http(s) URL with a host. The
// admin console manages these endpoints directly, so no deployment allow-list
// or scheme restriction applies beyond a well-formed URL.
func ValidateProviderUpstreamBaseURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return apierr.New(apierr.ValidationFailed, "base_url must be an http(s) URL without credentials, query, or fragment")
	}
	return nil
}

// List returns all provider upstreams.
func (uc *ProviderUpstreamUsecase) List(ctx context.Context) ([]ProviderUpstream, error) {
	return uc.repo.List(ctx)
}
