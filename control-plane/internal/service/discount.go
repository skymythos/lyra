package service

import (
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// DiscountService exposes the internal admin handlers for per-workspace,
// per-model/family pricing discounts (workspace-specific). Gated by the internal API
// token filter on the internal HTTP server.
type DiscountService struct {
	uc *biz.DiscountUsecase
}

// NewDiscountService constructs the discount admin service.
func NewDiscountService(uc *biz.DiscountUsecase) *DiscountService {
	return &DiscountService{uc: uc}
}

type discountRuleView struct {
	TargetType         string        `json:"target_type"`
	TargetKey          string        `json:"target_key"`
	DiscountOffPercent money.Decimal `json:"discount_off_percent"`
}

type discountSetRequest struct {
	WorkspaceID        string         `json:"workspace_id"`
	TargetType         string         `json:"target_type"`
	TargetKey          string         `json:"target_key"`
	DiscountOffPercent *money.Decimal `json:"discount_off_percent"`
}

func decodeDiscountWorkspace(enc string) (int64, error) {
	wsID, err := idcodec.Decode(idcodec.PrefixWorkspace, enc)
	if err != nil {
		return 0, apierr.New(apierr.ValidationFailed, "invalid workspace_id")
	}
	return wsID, nil
}

// Set handles POST /inner/api/v1/admin/discounts/set.
func (s *DiscountService) Set(ctx transporthttp.Context) error {
	var req discountSetRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, err := decodeDiscountWorkspace(req.WorkspaceID)
	if err != nil {
		return fail(ctx, err)
	}
	if req.DiscountOffPercent == nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "discount_off_percent is required"))
	}
	if err := s.uc.Set(ctx, biz.DiscountRule{
		WorkspaceID:        wsID,
		TargetType:         req.TargetType,
		TargetKey:          req.TargetKey,
		DiscountOffPercent: *req.DiscountOffPercent,
	}); err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"ok": true})
}

// List handles POST /inner/api/v1/admin/discounts/list.
func (s *DiscountService) List(ctx transporthttp.Context) error {
	var req struct {
		WorkspaceID string `json:"workspace_id"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, err := decodeDiscountWorkspace(req.WorkspaceID)
	if err != nil {
		return fail(ctx, err)
	}
	rules, err := s.uc.List(ctx, wsID)
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]discountRuleView, 0, len(rules))
	for _, r := range rules {
		views = append(views, discountRuleView{TargetType: r.TargetType, TargetKey: r.TargetKey, DiscountOffPercent: r.DiscountOffPercent})
	}
	return success(ctx, map[string]any{"workspace_id": req.WorkspaceID, "rules": views})
}

// Delete handles POST /inner/api/v1/admin/discounts/delete.
func (s *DiscountService) Delete(ctx transporthttp.Context) error {
	var req struct {
		WorkspaceID string `json:"workspace_id"`
		TargetType  string `json:"target_type"`
		TargetKey   string `json:"target_key"`
	}
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, err := decodeDiscountWorkspace(req.WorkspaceID)
	if err != nil {
		return fail(ctx, err)
	}
	if err := s.uc.Delete(ctx, wsID, req.TargetType, req.TargetKey); err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"ok": true})
}
