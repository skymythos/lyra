package service

import (
	"bytes"
	"encoding/json"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// RoutingService exposes the routing-policy CRUD + api-key binding surface.
// A workspace owns many policies; each api key binds to at most one policy.
// The compiled policy (allowed_models + fallback) is pushed into the bound api
// keys' rl:apikey:{id}:cfg HASH — there is no workspace-level snapshot.
type RoutingService struct {
	uc      *biz.RoutingUsecase
	metrics *biz.RoutingMetricsUsecase
}

// NewRoutingService constructs the routing service.
func NewRoutingService(uc *biz.RoutingUsecase, metrics *biz.RoutingMetricsUsecase) *RoutingService {
	return &RoutingService{uc: uc, metrics: metrics}
}

type policyView struct {
	ID             string              `json:"id"`
	WorkspaceID    string              `json:"workspace_id"`
	Name           string              `json:"name"`
	Status         string              `json:"status"`
	APIKeyScope    string              `json:"api_key_scope"`
	Priority       int                 `json:"priority"`
	AllowedModels  []string            `json:"allowed_models"`
	FallbackMode   string              `json:"fallback_mode"`
	FallbackChains []biz.FallbackChain `json:"fallback_chains"`
	BoundAPIKeyIDs []string            `json:"bound_api_key_ids"`
	Version        int                 `json:"version"`
	UpdatedAt      string              `json:"updated_at"`
}

func toPolicyView(p *biz.RoutingPolicy) policyView {
	allowed := p.AllowedModels
	if allowed == nil {
		allowed = []string{}
	}
	fallbackChains := p.FallbackChains
	if fallbackChains == nil {
		fallbackChains = []biz.FallbackChain{}
	}
	boundAPIKeyIDs := make([]string, 0, len(p.BoundAPIKeyIDs))
	for _, apiKeyID := range p.BoundAPIKeyIDs {
		boundAPIKeyIDs = append(boundAPIKeyIDs, idcodec.Encode(idcodec.PrefixAPIKey, apiKeyID))
	}
	return policyView{
		ID:             idcodec.Encode(idcodec.PrefixRoutingRule, p.ID),
		WorkspaceID:    idcodec.Encode(idcodec.PrefixWorkspace, p.WorkspaceID),
		Name:           p.Name,
		Status:         p.Status,
		APIKeyScope:    p.APIKeyScope,
		Priority:       p.Priority,
		AllowedModels:  allowed,
		FallbackMode:   p.FallbackMode,
		FallbackChains: fallbackChains,
		BoundAPIKeyIDs: boundAPIKeyIDs,
		Version:        p.Version,
		UpdatedAt:      p.UpdatedAt.UTC().Format(time.RFC3339),
	}
}

func routingListResponse(views []policyView, total int64, page pagination.Params, explicitPage bool) any {
	if explicitPage {
		return pagination.NewPage(views, total, page)
	}
	return map[string]any{"items": views}
}

// List handles GET /api/v1/routing/policy/list.
func (s *RoutingService) List(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	explicitPage := q.Get("page") != "" || q.Get("page_size") != ""
	offset, limit := 0, 0
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), pagination.DefaultPageSize))
	if explicitPage {
		offset, limit = page.Offset(), page.Limit()
	}
	policies, total, err := s.uc.List(ctx, userID, wsID, biz.RoutingPolicyFilter{
		Query: q.Get("q"), Status: q.Get("status"),
	}, offset, limit)
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]policyView, 0, len(policies))
	for _, p := range policies {
		views = append(views, toPolicyView(p))
	}
	return success(ctx, routingListResponse(views, total, page, explicitPage))
}

// Get handles GET /api/v1/routing/policy/get.
func (s *RoutingService) Get(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	pid, derr := idcodec.Decode(idcodec.PrefixRoutingRule, ctx.Query().Get("policy_id"))
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid policy_id"))
	}
	p, err := s.uc.Get(ctx, userID, wsID, pid)
	if err != nil {
		return fail(ctx, err)
	}
	if p == nil {
		return success(ctx, map[string]any{"policy": nil})
	}
	return success(ctx, map[string]any{"policy": toPolicyView(p)})
}

// Metrics handles GET /api/v1/routing/policy/metrics.
func (s *RoutingService) Metrics(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	workspaceID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	policyID, err := idcodec.Decode(idcodec.PrefixRoutingRule, ctx.Query().Get("policy_id"))
	if err != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid policy_id"))
	}
	query := ctx.Query()
	metrics, err := s.metrics.Get(
		ctx, userID, workspaceID, policyID,
		query.Get("range"), query.Get("from"), query.Get("to"),
	)
	if err != nil {
		return fail(ctx, err)
	}
	type pointView struct {
		Ts   string `json:"ts"`
		Hits int64  `json:"hits"`
	}
	points := make([]pointView, 0, len(metrics.Points))
	for _, point := range metrics.Points {
		points = append(points, pointView{Ts: point.Ts.UTC().Format(time.RFC3339), Hits: point.Hits})
	}
	ctx.Response().Header().Set("X-Data-Freshness", routingMetricsFreshness)
	return success(ctx, map[string]any{
		"policy_id":      idcodec.Encode(idcodec.PrefixRoutingRule, metrics.PolicyID),
		"total_hits":     metrics.TotalHits,
		"points":         points,
		"range":          metrics.Range,
		"from":           metrics.From.UTC().Format(time.RFC3339),
		"to":             metrics.To.UTC().Format(time.RFC3339),
		"bucket_seconds": int64(metrics.Bucket.Seconds()),
		"data_status":    metrics.DataStatus,
		"sampled_at":     metrics.SampledAt.UTC().Format(time.RFC3339),
	})
}

const routingMetricsFreshness = "prometheus"

type policyMutateRequest struct {
	WorkspaceID    string          `json:"workspace_id"`
	PolicyID       string          `json:"policy_id"`
	Name           string          `json:"name"`
	Status         string          `json:"status"`
	APIKeyScope    string          `json:"api_key_scope"`
	APIKeyIDs      []string        `json:"api_key_ids"`
	Priority       int             `json:"priority"`
	AllowedModels  []string        `json:"allowed_models"`
	FallbackMode   string          `json:"fallback_mode"`
	FallbackChains json.RawMessage `json:"fallback_chains"`
	FallbackModels []string        `json:"fallback_models"` // legacy request-only transition field
}

// Create handles POST /api/v1/routing/policy/create.
func (s *RoutingService) Create(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req policyMutateRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	fallbackChains, fallbackChainsPresent, err := decodeFallbackChainsInput(req.FallbackChains)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	apiKeyIDs, derr := decodeAPIKeyIDs(req.APIKeyIDs)
	if derr != nil {
		return fail(ctx, derr)
	}
	p, err := s.uc.Create(ctx, userID, biz.PolicyInput{
		WorkspaceID:           wsID,
		Name:                  req.Name,
		Status:                req.Status,
		APIKeyScope:           req.APIKeyScope,
		APIKeyIDs:             apiKeyIDs,
		Priority:              req.Priority,
		AllowedModels:         req.AllowedModels,
		FallbackMode:          req.FallbackMode,
		FallbackChains:        fallbackChains,
		FallbackChainsPresent: fallbackChainsPresent,
		LegacyFallbackModels:  req.FallbackModels,
	})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toPolicyView(p))
}

// Update handles POST /api/v1/routing/policy/update.
func (s *RoutingService) Update(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req policyMutateRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	fallbackChains, fallbackChainsPresent, err := decodeFallbackChainsInput(req.FallbackChains)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	pid, derr := idcodec.Decode(idcodec.PrefixRoutingRule, req.PolicyID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid policy_id"))
	}
	apiKeyIDs, derr := decodeAPIKeyIDs(req.APIKeyIDs)
	if derr != nil {
		return fail(ctx, derr)
	}
	p, err := s.uc.Update(ctx, userID, biz.PolicyInput{
		WorkspaceID:           wsID,
		PolicyID:              pid,
		Name:                  req.Name,
		Status:                req.Status,
		APIKeyScope:           req.APIKeyScope,
		APIKeyIDs:             apiKeyIDs,
		Priority:              req.Priority,
		AllowedModels:         req.AllowedModels,
		FallbackMode:          req.FallbackMode,
		FallbackChains:        fallbackChains,
		FallbackChainsPresent: fallbackChainsPresent,
		LegacyFallbackModels:  req.FallbackModels,
	})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toPolicyView(p))
}

func decodeAPIKeyIDs(encoded []string) ([]int64, error) {
	if encoded == nil {
		return nil, nil
	}
	ids := make([]int64, 0, len(encoded))
	seen := make(map[int64]struct{}, len(encoded))
	for _, value := range encoded {
		id, err := idcodec.Decode(idcodec.PrefixAPIKey, value)
		if err != nil {
			return nil, apierr.New(apierr.ValidationFailed, "invalid api_key_ids")
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids, nil
}

func decodeOptionalRoutingPolicyID(encoded string) (int64, error) {
	if encoded == "" {
		return 0, nil
	}
	id, err := idcodec.Decode(idcodec.PrefixRoutingRule, encoded)
	if err != nil {
		return 0, apierr.New(apierr.ValidationFailed, "invalid policy_id")
	}
	return id, nil
}

func decodeFallbackChainsInput(raw json.RawMessage) ([]biz.FallbackChain, bool, error) {
	if raw == nil {
		return nil, false, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, true, apierr.New(apierr.RoutingFallbackInvalid, "fallback_chains must be an array")
	}
	var chains []biz.FallbackChain
	if err := json.Unmarshal(trimmed, &chains); err != nil {
		return nil, true, apierr.New(apierr.RoutingFallbackInvalid, "fallback_chains must be an array")
	}
	return chains, true, nil
}

type policyStatusRequest struct {
	WorkspaceID string `json:"workspace_id"`
	PolicyID    string `json:"policy_id"`
	Status      string `json:"status"`
}

// SetStatus handles POST /api/v1/routing/policy/set_status.
func (s *RoutingService) SetStatus(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req policyStatusRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	pid, derr := idcodec.Decode(idcodec.PrefixRoutingRule, req.PolicyID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid policy_id"))
	}
	p, err := s.uc.SetStatus(ctx, userID, wsID, pid, req.Status)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toPolicyView(p))
}

type policyRefRequest struct {
	WorkspaceID string `json:"workspace_id"`
	PolicyID    string `json:"policy_id"`
}

// Delete handles POST /api/v1/routing/policy/delete.
func (s *RoutingService) Delete(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req policyRefRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	pid, derr := idcodec.Decode(idcodec.PrefixRoutingRule, req.PolicyID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid policy_id"))
	}
	if err := s.uc.Delete(ctx, userID, wsID, pid); err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"ok": true})
}

type bindRequest struct {
	WorkspaceID string `json:"workspace_id"`
	PolicyID    string `json:"policy_id"`
	APIKeyID    string `json:"api_key_id"`
}

// Bind handles POST /api/v1/routing/policy/bind.
func (s *RoutingService) Bind(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req bindRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	pid, derr := idcodec.Decode(idcodec.PrefixRoutingRule, req.PolicyID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid policy_id"))
	}
	keyID, derr := idcodec.Decode(idcodec.PrefixAPIKey, req.APIKeyID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid api_key_id"))
	}
	if err := s.uc.Bind(ctx, userID, wsID, pid, keyID); err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"ok": true})
}

type unbindRequest struct {
	WorkspaceID string `json:"workspace_id"`
	PolicyID    string `json:"policy_id"`
	APIKeyID    string `json:"api_key_id"`
}

// Unbind handles POST /api/v1/routing/policy/unbind.
func (s *RoutingService) Unbind(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req unbindRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	keyID, derr := idcodec.Decode(idcodec.PrefixAPIKey, req.APIKeyID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid api_key_id"))
	}
	pid, derr := decodeOptionalRoutingPolicyID(req.PolicyID)
	if derr != nil {
		return fail(ctx, derr)
	}
	if err := s.uc.Unbind(ctx, userID, wsID, pid, keyID); err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"ok": true})
}
