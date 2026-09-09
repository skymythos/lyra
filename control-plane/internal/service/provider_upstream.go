package service

import (
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// ProviderUpstreamService exposes internal admin handlers for
// provider_upstreams (upstream base URL + API key per family).
// Written into every apikey's :cfg by the apikeycache writer.
type ProviderUpstreamService struct {
	uc *biz.ProviderUpstreamUsecase
}

// NewProviderUpstreamService constructs the provider-upstream admin service.
func NewProviderUpstreamService(uc *biz.ProviderUpstreamUsecase) *ProviderUpstreamService {
	return &ProviderUpstreamService{uc: uc}
}

type providerUpstreamView struct {
	Family    string `json:"family"`
	BaseURL   string `json:"base_url"`
	APIKey    string `json:"api_key"`
	UpdatedAt string `json:"updated_at"`
}

type providerUpstreamSetRequest struct {
	Family  string `json:"family"`
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"`
}

// Set handles POST /inner/api/v1/admin/provider_upstreams/set.
func (s *ProviderUpstreamService) Set(ctx transporthttp.Context) error {
	var req providerUpstreamSetRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if err := s.uc.Set(ctx, biz.ProviderUpstream{
		Family: req.Family, BaseURL: req.BaseURL, APIKey: req.APIKey,
		PreserveAPIKey: req.APIKey == configcrypt.MaskedValue,
	}); err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"ok": true})
}

// List handles POST /inner/api/v1/admin/provider_upstreams/list.
// Returns every provider upstream row with api_key masked.
func (s *ProviderUpstreamService) List(ctx transporthttp.Context) error {
	rows, err := s.uc.List(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]providerUpstreamView, 0, len(rows))
	for _, r := range rows {
		views = append(views, providerUpstreamView{
			Family:    r.Family,
			BaseURL:   r.BaseURL,
			APIKey:    configcrypt.MaskedValue,
			UpdatedAt: r.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		})
	}
	return success(ctx, map[string]any{"items": views})
}
