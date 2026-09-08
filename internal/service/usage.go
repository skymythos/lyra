package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// UsageService exposes usage analytics handlers (§7.1-7.6).
type UsageService struct {
	uc     *biz.UsageUsecase
	guards *biz.GuardsUsecase
}

type usageSplitRowView struct {
	ID                 string  `json:"id"`
	Label              string  `json:"label"`
	Subtitle           string  `json:"subtitle,omitempty"`
	CostUsd            float64 `json:"cost_usd"`
	CostUsdExact       string  `json:"cost_usd_exact"`
	Requests           int64   `json:"requests"`
	InputTokens        int64   `json:"input_tokens"`
	OutputTokens       int64   `json:"output_tokens"`
	CachedTokens       int64   `json:"cached_tokens"`
	CacheWrite5mTokens int64   `json:"cache_write_5m_tokens"`
	CacheWrite1hTokens int64   `json:"cache_write_1h_tokens"`
	SharePct           float64 `json:"share_pct"`
}

func usageSplitResponse(rows []usageSplitRowView, totalCost float64, totalCostExact string, total int64, page pagination.Params, explicitPage bool) map[string]any {
	response := map[string]any{"rows": rows, "total_cost_usd": totalCost, "total_cost_usd_exact": totalCostExact}
	if explicitPage {
		response["total"] = total
		response["page"] = page.Page
		response["page_size"] = page.PageSize
		response["has_next"] = int64(page.Page*page.PageSize) < total
	}
	return response
}

// NewUsageService constructs the usage service.
func NewUsageService(uc *biz.UsageUsecase, guards *biz.GuardsUsecase) *UsageService {
	return &UsageService{uc: uc, guards: guards}
}

func (s *UsageService) resolve(ctx transporthttp.Context) (int64, int64, biz.UsageRange, error) {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return 0, 0, biz.UsageRange{}, err
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return 0, 0, biz.UsageRange{}, err
	}
	q := ctx.Query()
	rng, err := biz.ResolveRange(q.Get("range"), q.Get("from"), q.Get("to"))
	if err != nil {
		return 0, 0, biz.UsageRange{}, err
	}
	scope, err := analyticsScopeFromQuery(q.Get)
	if err != nil {
		return 0, 0, biz.UsageRange{}, err
	}
	rng.Scope = scope
	return userID, wsID, rng, nil
}

func freshnessHeader(ctx transporthttp.Context) {
	ctx.Response().Header().Set("X-Data-Freshness", "realtime")
}

// Summary handles GET /api/v1/usage/summary (§7.1).
func (s *UsageService) Summary(ctx transporthttp.Context) error {
	userID, wsID, rng, err := s.resolve(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	sum, err := s.uc.Summary(ctx, userID, wsID, rng)
	if err != nil {
		return fail(ctx, err)
	}
	freshnessHeader(ctx)
	return success(ctx, map[string]any{
		"requests":               sum.Requests,
		"input_tokens":           sum.InputTokens,
		"output_tokens":          sum.OutputTokens,
		"cost_usd":               sum.CostUSD,
		"cost_usd_exact":         sum.CostUSDExact,
		"fallback_request_count": sum.FallbackRequestCount,
		"range": map[string]any{
			"from": sum.From.UTC().Format(time.RFC3339),
			"to":   sum.To.UTC().Format(time.RFC3339),
		},
	})
}

// Trend handles GET /api/v1/usage/trend (§7.2).
func (s *UsageService) Trend(ctx transporthttp.Context) error {
	userID, wsID, rng, err := s.resolve(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	points, unit, err := s.uc.Trend(ctx, userID, wsID, rng, q.Get("bucket"), q.Get("metric"))
	if err != nil {
		return fail(ctx, err)
	}
	type pt struct {
		Ts         string  `json:"ts"`
		Value      float64 `json:"value"`
		ValueExact string  `json:"value_exact,omitempty"`
	}
	out := make([]pt, 0, len(points))
	for _, p := range points {
		out = append(out, pt{Ts: p.Ts.UTC().Format(time.RFC3339), Value: p.Value, ValueExact: p.ValueExact})
	}
	freshnessHeader(ctx)
	return success(ctx, map[string]any{"points": out, "unit": unit})
}

// Split handles GET /api/v1/usage/split (§7.3).
func (s *UsageService) Split(ctx transporthttp.Context) error {
	userID, wsID, rng, err := s.resolve(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	groupBy := q.Get("group_by")
	explicitPage := q.Get("page") != "" || q.Get("page_size") != ""
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), pagination.DefaultPageSize))
	query, offset, limit := "", 0, atoiDefault(q.Get("top"), 20)
	if explicitPage {
		query, offset, limit = q.Get("q"), page.Offset(), page.Limit()
	}
	rows, totalCost, totalCostExact, total, err := s.uc.Split(ctx, userID, wsID, rng, groupBy, query, offset, limit)
	if err != nil {
		return fail(ctx, err)
	}
	out := make([]usageSplitRowView, 0, len(rows))
	for _, r := range rows {
		share := 0.0
		if totalCost > 0 {
			share = r.CostUSD / totalCost * 100
		}
		id := r.ID
		label := r.Label
		// Encode member/key ids to external form for the frontend.
		if groupBy == "member" {
			if raw := parseInt(r.ID); raw != 0 {
				id = idcodec.Encode(idcodec.PrefixMember, raw)
				label = id
			}
		} else if groupBy == "key" {
			if raw := parseInt(r.ID); raw != 0 {
				id = idcodec.Encode(idcodec.PrefixAPIKey, raw)
				label = id
			}
		}
		subtitle := r.Subtitle
		if subtitle == r.ID || subtitle == label {
			subtitle = ""
		}
		out = append(out, usageSplitRowView{
			ID: id, Label: label, Subtitle: subtitle, CostUsd: r.CostUSD, CostUsdExact: r.CostUSDExact,
			Requests: r.Requests, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens,
			CachedTokens: r.CachedTokens, CacheWrite5mTokens: r.CacheWrite5mTokens,
			CacheWrite1hTokens: r.CacheWrite1hTokens, SharePct: share,
		})
	}
	freshnessHeader(ctx)
	return success(ctx, usageSplitResponse(out, totalCost, totalCostExact, total, page, explicitPage))
}

// ModelMetrics handles GET /api/v1/usage/model_metrics (§7.4).
func (s *UsageService) ModelMetrics(ctx transporthttp.Context) error {
	userID, wsID, rng, err := s.resolve(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	result, err := s.uc.ModelMetrics(ctx, userID, wsID, rng)
	if err != nil {
		return fail(ctx, err)
	}
	type modelHealthView struct {
		ObservedRequests   int64    `json:"observed_requests"`
		EligibleRequests   int64    `json:"eligible_requests"`
		SuccessfulRequests int64    `json:"successful_requests"`
		SuccessRatePercent *float64 `json:"success_rate_percent"`
		FallbackRequests   int64    `json:"fallback_requests"`
		FirstOutputMsP50   *float64 `json:"first_output_ms_p50"`
		FirstOutputMsP95   *float64 `json:"first_output_ms_p95"`
		FullMsP50          *float64 `json:"full_ms_p50"`
		FullMsP95          *float64 `json:"full_ms_p95"`
	}
	type metricView struct {
		Model              string           `json:"model"`
		Requests           int64            `json:"requests"`
		FirstTokenMsP50    float64          `json:"first_token_ms_p50"`
		FirstTokenMsP95    float64          `json:"first_token_ms_p95"`
		FullP50Ms          float64          `json:"full_p50_ms"`
		FullP95Ms          float64          `json:"full_p95_ms"`
		SuccessRatePercent float64          `json:"success_rate_percent"`
		InputTokens        int64            `json:"input_tokens"`
		OutputTokens       int64            `json:"output_tokens"`
		CachedTokens       int64            `json:"cached_tokens"`
		CacheWrite5mTokens int64            `json:"cache_write_5m_tokens"`
		CacheWrite1hTokens int64            `json:"cache_write_1h_tokens"`
		CostUsd            float64          `json:"cost_usd"`
		CostUsdExact       string           `json:"cost_usd_exact"`
		Health             *modelHealthView `json:"health"`
	}
	out := make([]metricView, 0, len(result.Items))
	for _, m := range result.Items {
		var health *modelHealthView
		if m.Health != nil {
			health = &modelHealthView{
				ObservedRequests: m.Health.ObservedRequests, EligibleRequests: m.Health.EligibleRequests,
				SuccessfulRequests: m.Health.SuccessfulRequests, SuccessRatePercent: m.Health.SuccessRatePercent,
				FallbackRequests: m.Health.FallbackRequests, FirstOutputMsP50: m.Health.FirstOutputMsP50,
				FirstOutputMsP95: m.Health.FirstOutputMsP95, FullMsP50: m.Health.FullMsP50, FullMsP95: m.Health.FullMsP95,
			}
		}
		out = append(out, metricView{
			Model:              m.Model,
			Requests:           m.Requests,
			FirstTokenMsP50:    m.FirstTokenMsP50,
			FirstTokenMsP95:    m.FirstTokenMsP95,
			FullP50Ms:          m.FullP50Ms,
			FullP95Ms:          m.FullP95Ms,
			SuccessRatePercent: m.SuccessRatePercent,
			InputTokens:        m.InputTokens,
			OutputTokens:       m.OutputTokens,
			CachedTokens:       m.CachedTokens,
			CacheWrite5mTokens: m.CacheWrite5mTokens,
			CacheWrite1hTokens: m.CacheWrite1hTokens,
			CostUsd:            m.CostUSD,
			CostUsdExact:       m.CostUSDExact,
			Health:             health,
		})
	}
	freshnessHeader(ctx)
	return success(ctx, map[string]any{
		"items": out, "data_status": result.DataStatus, "usage_data_status": result.UsageDataStatus,
		"health_data_status": result.HealthDataStatus, "health_scope": result.HealthScope,
		"observed_from": result.ObservedFrom, "observed_to": result.ObservedTo,
	})
}

// Guards handles GET /api/v1/usage/guards (§7.5).
func (s *UsageService) Guards(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	res, err := s.guards.Get(ctx, userID, wsID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toGuardsView(res))
}

// UpdateGuards handles POST /api/v1/usage/guards/update (§7.6).
func (s *UsageService) UpdateGuards(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	// Track presence of premium_models via a probe struct so we can tell
	// "not sent" (leave alone) from "sent as []" (clear the list).
	var probe struct {
		WorkspaceID              string          `json:"workspace_id"`
		MonthlyBudgetUsd         json.RawMessage `json:"monthly_budget_usd"`
		PremiumModelGuardEnabled *bool           `json:"premium_model_guard_enabled"`
		PremiumModels            json.RawMessage `json:"premium_models"`
		BillingWindow            string          `json:"billing_window"`
	}
	if err := bindJSON(ctx, &probe); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, probe.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	in := biz.UpdateGuardsInput{
		PremiumModelGuardEnabled: probe.PremiumModelGuardEnabled,
		BillingWindow:            probe.BillingWindow,
	}
	setBudget, budgetCents, berr := parseMonthlyBudgetUpdate(probe.MonthlyBudgetUsd)
	if berr != nil {
		return fail(ctx, berr)
	}
	in.SetMonthlyBudget = setBudget
	in.MonthlyBudgetUsdCents = budgetCents
	if len(probe.PremiumModels) > 0 && string(probe.PremiumModels) != "null" {
		in.SetPremiumModels = true
		_ = json.Unmarshal(probe.PremiumModels, &in.PremiumModels)
	}
	res, err := s.guards.Update(ctx, userID, wsID, in)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toGuardsView(res))
}

func parseMonthlyBudgetUpdate(raw json.RawMessage) (bool, *int64, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return false, nil, nil
	}
	if bytes.Equal(raw, []byte("null")) {
		return true, nil, nil
	}
	cents, err := parseRequiredUSDCents(raw, "monthly_budget_usd", true)
	if err != nil {
		return false, nil, apierr.New(apierr.ValidationFailed, err.Error()+" or null")
	}
	return true, &cents, nil
}

func parseNotificationCadenceUpdate(raw json.RawMessage, field string, maximum int) (bool, *int, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return false, nil, nil
	}
	if bytes.Equal(raw, []byte("null")) {
		return true, nil, nil
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil || value < 1 || value > maximum {
		return false, nil, apierr.New(apierr.ValidationFailed,
			fmt.Sprintf("%s must be an integer between 1 and %d or null", field, maximum))
	}
	return true, &value, nil
}

func toGuardsView(r *biz.GuardsReadResult) map[string]any {
	view := map[string]any{
		"month_spend_usd":                    money.CentsToUSD(r.MonthSpendUsdCents),
		"premium_model_guard_enabled":        r.Guards.PremiumModelGuardEnabled,
		"billing_window":                     r.Guards.BillingWindow,
		"premium_models":                     r.Guards.PremiumModels,
		"estimated_days_to_budget_exhaust":   r.EstimatedDaysToBudgetExhaust,
		"monthly_budget_notification_stages": []int{80, 100},
	}
	if r.Guards.MonthlyBudgetUsdCents != nil {
		view["monthly_budget_usd"] = money.CentsToUSD(*r.Guards.MonthlyBudgetUsdCents)
	} else {
		view["monthly_budget_usd"] = nil
	}
	return view
}

func parseInt(s string) int64 {
	var n int64
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int64(c-'0')
	}
	return n
}
