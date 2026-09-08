package service

import (
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	kratoshttp "github.com/go-kratos/kratos/v2/transport/http"
)

type ModelToolBindingService struct{ uc *biz.ModelToolBindingUsecase }

func NewModelToolBindingService(uc *biz.ModelToolBindingUsecase) *ModelToolBindingService {
	return &ModelToolBindingService{uc: uc}
}

type modelToolBindingRequest struct {
	ModelSlug string `json:"model_slug"`
	ToolType  string `json:"tool_type"`
	Enabled   bool   `json:"enabled"`
}

func (s *ModelToolBindingService) List(ctx kratoshttp.Context) error {
	items, err := s.uc.List(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"items": items})
}

func (s *ModelToolBindingService) Set(ctx kratoshttp.Context) error {
	var req modelToolBindingRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	item, err := s.uc.Set(ctx, req.ModelSlug, req.ToolType, req.Enabled)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"item": item})
}
