package biz

import (
	"context"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/outboundurl"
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
	repo         ProviderUpstreamRepo
	cache        APIKeyCacheWriter
	log          *log.Helper
	allowedHosts string
}

// NewProviderUpstreamUsecase constructs the provider-upstream usecase.
func NewProviderUpstreamUsecase(repo ProviderUpstreamRepo, cache APIKeyCacheWriter, dataConf *conf.Data, logger log.Logger) *ProviderUpstreamUsecase {
	allowedHosts := ""
	if dataConf != nil {
		allowedHosts = dataConf.ProviderUpstreamAllowedHosts
	}
	return &ProviderUpstreamUsecase{repo: repo, cache: cache, log: log.NewHelper(logger), allowedHosts: allowedHosts}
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
	if err := ValidateProviderUpstreamBaseURL(in.BaseURL, uc.allowedHosts); err != nil {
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

func ValidateProviderUpstreamBaseURL(raw, allowedHosts string) error {
	if _, err := outboundurl.ValidateAllowedPublicHTTPS(raw, allowedHosts); err != nil {
		return apierr.New(apierr.ValidationFailed, "base_url is not an allowed public HTTPS origin").WithCause(err)
	}
	return nil
}

// List returns all provider upstreams.
func (uc *ProviderUpstreamUsecase) List(ctx context.Context) ([]ProviderUpstream, error) {
	return uc.repo.List(ctx)
}
