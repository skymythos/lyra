package service

import (
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// LogsService exposes request-log handlers (§8).
type LogsService struct {
	uc *biz.LogsUsecase
}

// NewLogsService constructs the logs service.
func NewLogsService(uc *biz.LogsUsecase) *LogsService {
	return &LogsService{uc: uc}
}

type logItemView struct {
	ID                     string            `json:"id"`
	Time                   string            `json:"time"`
	ClientIP               *string           `json:"client_ip"`
	IsStream               *bool             `json:"is_stream"`
	RequestPath            *string           `json:"request_path"`
	RoutingTrace           *biz.RoutingTrace `json:"route_trace"`
	MemberName             string            `json:"member_name"`
	MemberID               string            `json:"member_id,omitempty"`
	APIKeyName             string            `json:"api_key_name"`
	APIKeyID               string            `json:"api_key_id,omitempty"`
	Model                  string            `json:"model"`
	ResponseModel          string            `json:"response_model,omitempty"`
	FirstTokenMs           int               `json:"first_token_ms"`
	DurationMs             int               `json:"duration_ms"`
	OriginalCostUsd        *float64          `json:"original_cost_usd"`
	DiscountedCostUsd      float64           `json:"discounted_cost_usd"`
	CostUsd                float64           `json:"cost_usd"`
	OriginalCostUSDExact   *string           `json:"original_cost_usd_exact,omitempty"`
	DiscountedCostUSDExact string            `json:"discounted_cost_usd_exact,omitempty"`
	CostUSDExact           string            `json:"cost_usd_exact,omitempty"`
	Settled                bool              `json:"settled"`
	BillingStatus          string            `json:"billing_status"`
	OK                     bool              `json:"ok"`
	ErrorCode              *string           `json:"error_code"`
	IsFallback             bool              `json:"is_fallback"`
	Tokens                 map[string]int    `json:"tokens"`
}

func toLogItemView(it *biz.LogItem) logItemView {
	discountedCostUsd := money.CentsToUSD(it.CostUsdCents)
	if exact, err := strconv.ParseFloat(it.CostUSD, 64); err == nil {
		discountedCostUsd = exact
	}
	v := logItemView{
		ID:                     it.RequestID,
		Time:                   it.Time.UTC().Format(time.RFC3339),
		ClientIP:               it.ClientIP,
		IsStream:               it.IsStream,
		RequestPath:            it.RequestPath,
		RoutingTrace:           it.RoutingTrace,
		MemberName:             it.MemberName,
		APIKeyName:             it.APIKeyName,
		Model:                  it.Model,
		ResponseModel:          it.ResponseModel,
		FirstTokenMs:           it.FirstTokenMs,
		DurationMs:             it.DurationMs,
		DiscountedCostUsd:      discountedCostUsd,
		CostUsd:                discountedCostUsd,
		OriginalCostUSDExact:   it.OriginalCostUSD,
		DiscountedCostUSDExact: it.CostUSD,
		CostUSDExact:           it.CostUSD,
		Settled:                it.Settled,
		BillingStatus:          it.BillingStatus,
		OK:                     it.OK,
		IsFallback:             it.IsFallback,
		Tokens: map[string]int{
			"input": it.InputTokens, "output": it.OutputTokens,
			"cached": it.CachedTokens, "reasoning": it.ReasoningTokens,
			"cache_write_5m": it.CacheWrite5mTokens, "cache_write_1h": it.CacheWrite1hTokens,
		},
	}
	if !it.OK {
		originalCostUsd := 0.0
		v.OriginalCostUsd = &originalCostUsd
	} else if it.OriginalCostUSD != nil {
		if originalCostUsd, err := strconv.ParseFloat(*it.OriginalCostUSD, 64); err == nil {
			v.OriginalCostUsd = &originalCostUsd
		}
	} else if it.OriginalCostUsdCents != nil {
		originalCostUsd := money.CentsToUSD(*it.OriginalCostUsdCents)
		v.OriginalCostUsd = &originalCostUsd
	}
	if it.ErrorCode != "" {
		v.ErrorCode = &it.ErrorCode
	}
	if it.MemberID != 0 {
		v.MemberID = idcodec.Encode(idcodec.PrefixMember, it.MemberID)
	}
	if it.APIKeyID != 0 {
		v.APIKeyID = idcodec.Encode(idcodec.PrefixAPIKey, it.APIKeyID)
	}
	return v
}

// List handles GET /api/v1/logs/list (§8.1).
func (s *LogsService) List(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	scope, scopeErr := analyticsScopeFromQuery(q.Get)
	if scopeErr != nil {
		return fail(ctx, scopeErr)
	}
	from, to, terr := biz.ResolveLogTime(q.Get("time"), q.Get("from"), q.Get("to"))
	if terr != nil {
		return fail(ctx, terr)
	}
	f := biz.LogFilter{
		Scope:    scope.Scope,
		Query:    q.Get("q"),
		Status:   q.Get("status"),
		From:     from,
		To:       to,
		Model:    q.Get("model"),
		MemberID: scope.MemberID,
	}
	if enc := q.Get("key_id"); enc != "" {
		if id, e := idcodec.Decode(idcodec.PrefixAPIKey, enc); e == nil {
			f.APIKeyID = &id
		}
	}
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 20))
	items, total, err := s.uc.List(ctx, userID, wsID, f, page.Offset(), page.Limit())
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]logItemView, 0, len(items))
	for _, it := range items {
		views = append(views, toLogItemView(it))
	}
	ctx.Response().Header().Set("X-Data-Freshness", "30s")
	return success(ctx, pagination.NewPage(views, total, page))
}

// Detail handles GET /api/v1/logs/detail (§8.2).
func (s *LogsService) Detail(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	requestID := ctx.Query().Get("request_id")
	if requestID == "" {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "request_id is required"))
	}
	scope, scopeErr := analyticsScopeFromQuery(ctx.Query().Get)
	if scopeErr != nil {
		return fail(ctx, scopeErr)
	}
	d, err := s.uc.Detail(ctx, userID, wsID, requestID, scope)
	if err != nil {
		return fail(ctx, err)
	}
	view := toLogItemView(&d.LogItem)
	requestSnippet, responseSnippet := d.RequestSnippet, d.ResponseSnippet
	requestHeaders := d.RequestHeaders
	if requestHeaders == nil {
		requestHeaders = map[string]string{}
	}
	resp := map[string]any{
		"id":                  view.ID,
		"time":                view.Time,
		"client_ip":           view.ClientIP,
		"is_stream":           view.IsStream,
		"request_path":        view.RequestPath,
		"member_name":         view.MemberName,
		"member_id":           view.MemberID,
		"api_key_name":        view.APIKeyName,
		"api_key_id":          view.APIKeyID,
		"model":               view.Model,
		"response_model":      view.ResponseModel,
		"first_token_ms":      view.FirstTokenMs,
		"duration_ms":         view.DurationMs,
		"original_cost_usd":   view.OriginalCostUsd,
		"discounted_cost_usd": view.DiscountedCostUsd,
		"cost_usd":            view.CostUsd,
		"settled":             view.Settled,
		"billing_status":      view.BillingStatus,
		"ok":                  view.OK,
		"error_code":          view.ErrorCode,
		"is_fallback":         view.IsFallback,
		"tokens":              view.Tokens,
		"request_snippet":     requestSnippet,
		"response_snippet":    responseSnippet,
		"request_headers":     requestHeaders,
		"upstream_request_id": d.UpstreamRequestID,
		"family":              d.Family,
		"error_reason":        emptyToNil(d.ErrorReason),
		"route_trace":         view.RoutingTrace,
		"billing":             d.Billing,
		"provider_usage":      d.ProviderUsage,
		"provider_usage_json": providerUsageJSONString(d.ProviderUsage),
		"tool_facts":          d.ToolFacts,
		"tool_billing":        toToolBillingDetailView(d.ToolBilling),
	}
	return success(ctx, resp)
}

func toToolBillingDetailView(detail *biz.ToolBillingDetail) any {
	if detail == nil {
		return nil
	}
	return map[string]any{
		"status":                  detail.Status,
		"successful_calls":        detail.SuccessfulCalls,
		"original_cost_usd_exact": detail.OriginalCostUSD,
		"cost_usd_exact":          detail.CostUSD,
		"settled_at":              detail.SettledAt,
		"billing":                 detail.Billing,
	}
}

func providerUsageJSONString(raw []byte) *string {
	if len(raw) == 0 {
		return nil
	}
	value := string(raw)
	return &value
}

func emptyToNil(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
