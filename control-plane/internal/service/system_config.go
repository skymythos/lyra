package service

import (
	"encoding/json"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// SystemConfigService exposes online policy and file-managed settings to administrators.
// Gated by the internal API token filter — mounted by tclaw-admin.
type SystemConfigService struct {
	uc        *biz.SystemConfigUsecase
	webSearch *biz.WebSearchRegistryUsecase
	// bootstrap retains file-managed settings across policy reloads.
	bootstrap *conf.Bootstrap
}

// NewSystemConfigService constructs the admin service.
func NewSystemConfigService(uc *biz.SystemConfigUsecase, webSearch *biz.WebSearchRegistryUsecase, bc *conf.Bootstrap) *SystemConfigService {
	return &SystemConfigService{uc: uc, webSearch: webSearch, bootstrap: bc}
}

type systemConfigView struct {
	Key       string          `json:"key"`
	Value     json.RawMessage `json:"value"`
	Version   int             `json:"version"`
	UpdatedAt string          `json:"updated_at,omitempty"`
	Source    string          `json:"source"`
	ReadOnly  bool            `json:"read_only"`
}

// Set handles POST /inner/api/v1/admin/system_configs/set.
// Body: {key, value}. Sensitive fields in value are encrypted before persistence.
func (s *SystemConfigService) Set(ctx transporthttp.Context) error {
	var req struct {
		Key       string          `json:"key"`
		Value     json.RawMessage `json:"value"`
		UpdatedBy *int64          `json:"updated_by,omitempty"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if err := s.uc.Set(ctx, req.Key, req.Value, req.UpdatedBy); err != nil {
		return fail(ctx, err)
	}
	if req.Key == biz.SystemConfigKeyWebSearch && s.webSearch != nil {
		if _, err := s.webSearch.RefreshProjection(ctx); err != nil {
			return fail(ctx, err)
		}
	}
	return success(ctx, map[string]any{"ok": true, "key": req.Key})
}

// Get handles POST /inner/api/v1/admin/system_configs/get.
// Returns the masked value (sensitive fields replaced with "***").
func (s *SystemConfigService) Get(ctx transporthttp.Context) error {
	var req struct {
		Key string `json:"key"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	cfg, err := s.uc.GetMasked(ctx, req.Key)
	if err != nil {
		return fail(ctx, err)
	}
	if cfg == nil {
		return fail(ctx, apierr.New(apierr.ResourceNotFound, "system config not found"))
	}
	return success(ctx, presentSystemConfig(*cfg))
}

// List handles POST /inner/api/v1/admin/system_configs/list. Returns every
// known key with a masked value.
func (s *SystemConfigService) List(ctx transporthttp.Context) error {
	rows, err := s.uc.List(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	items := make([]systemConfigView, 0, len(rows))
	for _, r := range rows {
		items = append(items, presentSystemConfig(r))
	}
	return success(ctx, map[string]any{"items": items})
}

// Reload handles POST /inner/api/v1/admin/system_configs/reload. Reads all
// well-known rows, decrypts sensitive fields, and atomically swaps the live
// snapshot. Returns the new generation.
func (s *SystemConfigService) Reload(ctx transporthttp.Context) error {
	gen, err := s.uc.Reload(ctx, s.bootstrap)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"swapped": true, "generation": gen})
}

func presentSystemConfig(r biz.SystemConfig) systemConfigView {
	view := systemConfigView{Key: r.Key, Value: r.Value, Version: r.Version, Source: r.Source, ReadOnly: r.Source == "file"}
	if !r.UpdatedAt.IsZero() {
		view.UpdatedAt = r.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z")
	}
	return view
}
