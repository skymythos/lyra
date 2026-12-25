package service

import (
	"net/url"
	"strconv"
	"strings"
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

type lyraLogSummary struct {
	ExecutionID  string  `json:"execution_id"`
	AttemptCount int     `json:"attempt_count"`
	Model        string  `json:"model"`
	Mode         string  `json:"mode"`
	Status       string  `json:"status"`
	StartedAt    string  `json:"started_at"`
	FinishedAt   *string `json:"finished_at"`
	InputTokens  int     `json:"input_tokens"`
	OutputTokens int     `json:"output_tokens"`
	TotalTokens  int     `json:"total_tokens"`
	CostUSD      string  `json:"cost_usd"`
}

type lyraLogAttempt struct {
	Role      string  `json:"role"`
	Status    string  `json:"status"`
	StartedAt string  `json:"started_at"`
	EndedAt   *string `json:"ended_at,omitempty"`
}

type logItemView struct {
	ID                   string            `json:"id"`
	Time                 string            `json:"time"`
	ClientIP             *string           `json:"client_ip"`
	IsStream             *bool             `json:"is_stream"`
	RequestPath          *string           `json:"request_path"`
	LyraExecutionID      *string           `json:"lyra_execution_id,omitempty"`
	LyraParentRequestID  *string           `json:"lyra_parent_request_id,omitempty"`
	LyraExecution        *lyraLogSummary   `json:"lyra_execution,omitempty"`
	LyraAttempt          *lyraLogAttempt   `json:"lyra_attempt,omitempty"`
	RoutingTrace         *biz.RoutingTrace `json:"route_trace"`
	UserName             string            `json:"user_name"`
	UserID               string            `json:"user_id,omitempty"`
	APIKeyName           string            `json:"api_key_name"`
	APIKeyID             string            `json:"api_key_id,omitempty"`
	Model                string            `json:"model"`
	ResponseModel        string            `json:"response_model,omitempty"`
	FirstTokenMs         int               `json:"first_token_ms"`
	DurationMs           int               `json:"duration_ms"`
	OriginalCostUsd      *float64          `json:"original_cost_usd"`
	CostUsd              float64           `json:"cost_usd"`
	OriginalCostUSDExact *string           `json:"original_cost_usd_exact,omitempty"`
	CostUSDExact         string            `json:"cost_usd_exact,omitempty"`
	Settled              bool              `json:"settled"`
	BillingStatus        string            `json:"billing_status"`
	OK                   bool              `json:"ok"`
	ErrorCode            *string           `json:"error_code"`
	IsFallback           bool              `json:"is_fallback"`
	Tokens               map[string]int    `json:"tokens"`
}

func toLogItemView(it *biz.LogItem) logItemView {
	costUsd := money.CentsToUSD(it.CostUsdCents)
	if exact, err := strconv.ParseFloat(it.CostUSD, 64); err == nil {
		costUsd = exact
	}
	v := logItemView{
		ID:                   it.RequestID,
		Time:                 it.Time.UTC().Format(time.RFC3339),
		ClientIP:             it.ClientIP,
		IsStream:             it.IsStream,
		RequestPath:          it.RequestPath,
		LyraExecutionID:      it.LyraExecutionID,
		LyraParentRequestID:  it.LyraParentRequestID,
		RoutingTrace:         it.RoutingTrace,
		UserName:             it.UserName,
		APIKeyName:           it.APIKeyName,
		Model:                it.Model,
		ResponseModel:        it.ResponseModel,
		FirstTokenMs:         it.FirstTokenMs,
		DurationMs:           it.DurationMs,
		CostUsd:              costUsd,
		OriginalCostUSDExact: it.OriginalCostUSD,
		CostUSDExact:         it.CostUSD,
		Settled:              it.Settled,
		BillingStatus:        it.BillingStatus,
		OK:                   it.OK,
		IsFallback:           it.IsFallback,
		Tokens: map[string]int{
			"input": it.InputTokens, "output": it.OutputTokens,
			"cached": it.CachedTokens, "reasoning": it.ReasoningTokens,
			"cache_write_5m": it.CacheWrite5mTokens, "cache_write_1h": it.CacheWrite1hTokens,
			"cache_write": it.CacheWriteTokens,
		},
	}
	if execution := it.LyraExecution; execution != nil {
		v.Time = it.Time.UTC().Format(time.RFC3339Nano)
		v.LyraExecution = &lyraLogSummary{
			ExecutionID:  execution.ExecutionID,
			AttemptCount: execution.AttemptCount,
			Model:        execution.Model,
			Mode:         execution.Mode,
			Status:       execution.Status,
			StartedAt:    execution.StartedAt.UTC().Format(time.RFC3339Nano),
			InputTokens:  execution.InputTokens,
			OutputTokens: execution.OutputTokens,
			TotalTokens:  execution.TotalTokens,
			CostUSD:      execution.CostUSD,
		}
		if execution.FinishedAt != nil {
			finishedAt := execution.FinishedAt.UTC().Format(time.RFC3339Nano)
			v.LyraExecution.FinishedAt = &finishedAt
		}
	} else if it.LyraExecutionID != nil && *it.LyraExecutionID != "" {
		v.OriginalCostUSDExact = nil
	} else if !it.OK {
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
	if attempt := it.LyraAttempt; attempt != nil {
		v.LyraAttempt = &lyraLogAttempt{
			Role: attempt.Role, Status: attempt.Status,
			StartedAt: attempt.StartedAt.UTC().Format(time.RFC3339Nano),
		}
		if attempt.EndedAt != nil {
			endedAt := attempt.EndedAt.UTC().Format(time.RFC3339Nano)
			v.LyraAttempt.EndedAt = &endedAt
		}
	}
	if it.ErrorCode != "" {
		v.ErrorCode = &it.ErrorCode
	}
	if it.UserID != 0 {
		v.UserID = idcodec.Encode(idcodec.PrefixUser, it.UserID)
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
	q := ctx.Query()
	f, err := logListFilter(q)
	if err != nil {
		return fail(ctx, err)
	}
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 20))
	items, total, err := s.uc.List(ctx, userID, f, page.Offset(), page.Limit())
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

func logListFilter(q url.Values) (biz.LogFilter, error) {
	view := q.Get("view")
	switch view {
	case "", biz.LogViewGrouped:
	case biz.LogViewLyraCalls:
		executionID := strings.TrimSpace(q.Get("execution_id"))
		if executionID == "" {
			return biz.LogFilter{}, apierr.New(apierr.ValidationFailed, "execution_id is required")
		}
		return biz.LogFilter{View: view, ExecutionID: executionID}, nil
	default:
		return biz.LogFilter{}, apierr.New(apierr.ValidationFailed, "invalid log view")
	}

	from, to, err := biz.ResolveLogTime(q.Get("time"), q.Get("from"), q.Get("to"))
	if err != nil {
		return biz.LogFilter{}, err
	}
	f := biz.LogFilter{
		View:   view,
		Query:  q.Get("q"),
		Status: q.Get("status"),
		From:   from,
		To:     to,
		Model:  q.Get("model"),
	}
	if view == "" {
		if enc := q.Get("key_id"); enc != "" {
			if id, err := idcodec.Decode(idcodec.PrefixAPIKey, enc); err == nil {
				f.APIKeyID = &id
			}
		}
		return f, nil
	}
	f.APIKeyID, err = optionalLogID(q, "key_id", idcodec.PrefixAPIKey)
	if err != nil {
		return biz.LogFilter{}, err
	}
	f.UserID, err = optionalLogID(q, "user_id", idcodec.PrefixUser)
	return f, err
}

func optionalLogID(q url.Values, field, prefix string) (*int64, error) {
	encoded := q.Get(field)
	if encoded == "" {
		return nil, nil
	}
	id, err := idcodec.Decode(prefix, encoded)
	if err != nil || id <= 0 {
		return nil, apierr.New(apierr.ValidationFailed, "invalid "+field)
	}
	return &id, nil
}

// Detail handles GET /api/v1/logs/detail (§8.2).
func (s *LogsService) Detail(ctx transporthttp.Context) error {
	ctx.Response().Header().Set("Cache-Control", "private, no-store")
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	requestID := q.Get("request_id")
	if requestID == "" {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "request_id is required"))
	}
	keyID, err := optionalLogID(q, "key_id", idcodec.PrefixAPIKey)
	if err != nil {
		return fail(ctx, err)
	}
	d, err := s.uc.Detail(ctx, userID, requestID, keyID)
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
		"id":                     view.ID,
		"time":                   view.Time,
		"client_ip":              view.ClientIP,
		"is_stream":              view.IsStream,
		"request_path":           view.RequestPath,
		"lyra_execution_id":      view.LyraExecutionID,
		"lyra_parent_request_id": view.LyraParentRequestID,
		"user_name":              view.UserName,
		"user_id":                view.UserID,
		"api_key_name":           view.APIKeyName,
		"api_key_id":             view.APIKeyID,
		"model":                  view.Model,
		"response_model":         view.ResponseModel,
		"first_token_ms":         view.FirstTokenMs,
		"duration_ms":            view.DurationMs,
		"original_cost_usd":      view.OriginalCostUsd,
		"cost_usd":               view.CostUsd,
		"cost_usd_exact":         view.CostUSDExact,
		"settled":                view.Settled,
		"billing_status":         view.BillingStatus,
		"ok":                     view.OK,
		"error_code":             view.ErrorCode,
		"is_fallback":            view.IsFallback,
		"tokens":                 view.Tokens,
		"request_snippet":        requestSnippet,
		"response_snippet":       responseSnippet,
		"request_headers":        requestHeaders,
		"upstream_request_id":    d.UpstreamRequestID,
		"family":                 d.Family,
		"error_reason":           emptyToNil(d.ErrorReason),
		"route_trace":            view.RoutingTrace,
		"billing":                d.Billing,
		"provider_usage":         d.ProviderUsage,
		"provider_usage_json":    providerUsageJSONString(d.ProviderUsage),
		"tool_facts":             d.ToolFacts,
		"tool_billing":           toToolBillingDetailView(d.ToolBilling),
	}
	if d.LyraContent != nil {
		resp["lyra_content"] = d.LyraContent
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
