package data

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type usageRepo struct {
	data *Data
	log  *log.Helper
}

// NewUsageRepo builds the usage analytics repository (reads via analytics pool).
func NewUsageRepo(data *Data, logger log.Logger) biz.UsageRepo {
	return &usageRepo{data: data, log: log.NewHelper(logger)}
}

func usageScope(alias string, userScope biz.UserScope) (string, []any) {
	prefix := ""
	if alias != "" {
		prefix = alias + "."
	}
	// Preview executions are billable facts and remain visible in call logs,
	// but production KPI queries exclude them by default. The exact JSONB
	// containment check is safe for ordinary records with empty breakdowns.
	production := " AND NOT (COALESCE(" + prefix + "billing_breakdown, '{}'::jsonb) @> '{\"preview\":true}'::jsonb)"
	if userScope.AllUsers {
		return " AND (" + prefix + "settled = true OR " + prefix + "tool_billing_status = 'settled')" + production, nil
	}
	return " AND (" + prefix + "settled = true OR " + prefix + "tool_billing_status = 'settled') AND " + prefix + "user_id = ?" + production, []any{userScope.ActorUserID}
}

func (r *usageRepo) Summary(ctx context.Context, userScope biz.UserScope, rng biz.UsageRange) (*biz.UsageSummary, error) {
	var row struct {
		Requests             int64
		InputTokens          int64
		CacheWriteTokens     int64
		OutputTokens         int64
		CostUsdCents         int64
		CostUSD              float64
		CostUSDExact         string
		FallbackRequestCount int64
	}
	db := r.data.analyticsDB().WithContext(ctx)
	table, err := r.data.analyticsUsageTable(ctx)
	if err != nil {
		return nil, err
	}
	scope, scopeArgs := usageScope("", userScope)
	query := fmt.Sprintf(`
		SELECT
			COUNT(*)                                   AS requests,
			COALESCE(SUM(input_tokens),0)              AS input_tokens,
			COALESCE(SUM(cache_write_tokens),0)        AS cache_write_tokens,
			COALESCE(SUM(output_tokens),0)             AS output_tokens,
			COALESCE(SUM(cost_usd_cents),0)            AS cost_usd_cents,
			COALESCE(SUM(cost_usd),0)::double precision AS cost_usd,
			COALESCE(SUM(cost_usd),0)::text             AS cost_usd_exact,
			COUNT(*) FILTER (WHERE is_fallback)        AS fallback_request_count
		FROM %s
		WHERE ts >= ? AND ts < ?%s`, table, scope)
	args := append([]any{rng.From, rng.To}, scopeArgs...)
	err = db.Raw(query, args...).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	return &biz.UsageSummary{
		Requests:             row.Requests,
		InputTokens:          row.InputTokens,
		CacheWriteTokens:     row.CacheWriteTokens,
		OutputTokens:         row.OutputTokens,
		CostUsdCents:         row.CostUsdCents,
		CostUSD:              row.CostUSD,
		CostUSDExact:         row.CostUSDExact,
		FallbackRequestCount: row.FallbackRequestCount,
		From:                 rng.From,
		To:                   rng.To,
	}, nil
}

func (r *usageRepo) Trend(ctx context.Context, userScope biz.UserScope, rng biz.UsageRange, bucket, metric string) ([]biz.TrendPoint, error) {
	db := r.data.analyticsDB().WithContext(ctx)
	table, err := r.data.analyticsUsageTable(ctx)
	if err != nil {
		return nil, err
	}
	trunc := map[string]string{"hour": "hour", "day": "day", "week": "week"}[bucket]
	if trunc == "" {
		trunc = "day"
	}
	var valueExpr, exactValueExpr string
	switch metric {
	case "cost_usd":
		valueExpr = "COALESCE(SUM(cost_usd),0)::double precision"
		exactValueExpr = "COALESCE(SUM(cost_usd),0)::text"
	case "requests":
		valueExpr = "COUNT(*)"
	case "input_tokens":
		valueExpr = "COALESCE(SUM(input_tokens),0)"
	case "output_tokens":
		valueExpr = "COALESCE(SUM(output_tokens),0)"
	default:
		valueExpr = "COUNT(*)"
	}
	if exactValueExpr == "" {
		exactValueExpr = "NULL::text"
	}
	// date_trunc bucket key is safe (validated); metric expr is from a fixed set.
	scope, scopeArgs := usageScope("", userScope)
	q := fmt.Sprintf(`
		SELECT date_trunc('%s', ts AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' AS ts,
			%s AS value, %s AS value_exact
		FROM %s
		WHERE ts >= ? AND ts < ?%s
		GROUP BY 1 ORDER BY 1`, trunc, valueExpr, exactValueExpr, table, scope)
	var rows []struct {
		Ts         time.Time
		Value      float64
		ValueExact string
	}
	args := append([]any{rng.From, rng.To}, scopeArgs...)
	if err := db.Raw(q, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]biz.TrendPoint, 0, len(rows))
	for _, row := range rows {
		out = append(out, biz.TrendPoint{Ts: row.Ts, Value: row.Value, ValueExact: row.ValueExact})
	}
	return out, nil
}

func (r *usageRepo) Split(ctx context.Context, userScope biz.UserScope, rng biz.UsageRange, groupBy, query string, offset, limit int) ([]biz.SplitRow, float64, string, int64, error) {
	db := r.data.analyticsDB().WithContext(ctx)
	table, err := r.data.analyticsUsageTable(ctx)
	if err != nil {
		return nil, 0, "", 0, err
	}
	type groupSpec struct {
		idExpr       string
		subtitleExpr string
		joins        string
		queryExpr    string
	}
	specs := map[string]groupSpec{
		"member": {
			idExpr:       "ur.user_id::text",
			subtitleExpr: "COALESCE(NULLIF(u.name, ''), u.email, ur.user_id::text)",
			joins:        " LEFT JOIN users AS u ON u.id = ur.user_id",
			queryExpr:    "LOWER(CONCAT_WS(' ', u.name, u.email, ur.user_id::text)) LIKE ?",
		},
		"key": {
			idExpr:       "ur.api_key_id::text",
			subtitleExpr: "COALESCE(NULLIF(ak.name, ''), ur.api_key_id::text)",
			joins:        " LEFT JOIN api_keys AS ak ON ak.id = ur.api_key_id",
			queryExpr:    "LOWER(CONCAT_WS(' ', ak.name, ur.api_key_id::text)) LIKE ?",
		},
		"model": {
			idExpr:       "ur.model",
			subtitleExpr: "''",
			queryExpr:    "LOWER(ur.model) LIKE ?",
		},
	}
	spec := specs[groupBy]
	if spec.idExpr == "" {
		spec = specs["model"]
	}
	scope, scopeArgs := usageScope("ur", userScope)
	where := " WHERE ur.ts >= ? AND ur.ts < ?" + scope
	args := append([]any{rng.From, rng.To}, scopeArgs...)
	query = strings.TrimSpace(query)
	if query != "" {
		where += " AND " + spec.queryExpr
		args = append(args, "%"+strings.ToLower(query)+"%")
	}
	countQuery := fmt.Sprintf(`SELECT COUNT(DISTINCT %s) FROM %s AS ur%s%s`, spec.idExpr, table, spec.joins, where)
	var total int64
	if err := db.Raw(countQuery, args...).Scan(&total).Error; err != nil {
		return nil, 0, "", 0, err
	}
	rowQuery := fmt.Sprintf(`
		SELECT %s AS id,
		       %s AS subtitle,
		       COALESCE(SUM(ur.input_tokens),0) AS input_tokens,
		       COALESCE(SUM(ur.output_tokens),0) AS output_tokens,
		       COALESCE(SUM(ur.cached_tokens),0) AS cached_tokens,
		       COALESCE(SUM(ur.cache_write_5m_tokens),0) AS cache_write_5m_tokens,
		       COALESCE(SUM(ur.cache_write_1h_tokens),0) AS cache_write_1h_tokens,
		       COALESCE(SUM(ur.cache_write_tokens),0) AS cache_write_tokens,
		       COALESCE(SUM(ur.cache_write_30m_tokens),0) AS cache_write_30m_tokens,
		       COALESCE(SUM(ur.cache_write_12h_tokens),0) AS cache_write_12h_tokens,
		       COALESCE(SUM(ur.cost_usd_cents),0) AS cost_usd_cents,
		       COALESCE(SUM(ur.cost_usd),0)::double precision AS cost_usd,
		       COALESCE(SUM(ur.cost_usd),0)::text AS cost_usd_exact,
		       COUNT(*) AS requests
		FROM %s AS ur%s%s
		GROUP BY 1, 2 ORDER BY cost_usd_cents DESC, id ASC
		LIMIT ? OFFSET ?`,
		spec.idExpr, spec.subtitleExpr, table, spec.joins, where,
	)
	var rows []struct {
		ID                  string
		Subtitle            string
		InputTokens         int64
		OutputTokens        int64
		CachedTokens        int64
		CacheWrite5mTokens  int64 `gorm:"column:cache_write_5m_tokens"`
		CacheWrite1hTokens  int64 `gorm:"column:cache_write_1h_tokens"`
		CacheWriteTokens    int64 `gorm:"column:cache_write_tokens"`
		CacheWrite30mTokens int64 `gorm:"column:cache_write_30m_tokens"`
		CacheWrite12hTokens int64 `gorm:"column:cache_write_12h_tokens"`
		CostUsdCents        int64
		CostUSD             float64
		CostUSDExact        string
		Requests            int64
	}
	rowArgs := append(append([]any{}, args...), limit, offset)
	if err := db.Raw(rowQuery, rowArgs...).Scan(&rows).Error; err != nil {
		return nil, 0, "", 0, err
	}
	var totals struct {
		CostUSD      float64
		CostUSDExact string
	}
	totalScope, totalScopeArgs := usageScope("", userScope)
	totalQuery := fmt.Sprintf(`
		SELECT COALESCE(SUM(cost_usd),0)::double precision AS cost_usd,
		       COALESCE(SUM(cost_usd),0)::text AS cost_usd_exact FROM %s
		WHERE ts >= ? AND ts < ?%s`, table, totalScope)
	totalArgs := append([]any{rng.From, rng.To}, totalScopeArgs...)
	if err := db.Raw(totalQuery, totalArgs...).Scan(&totals).Error; err != nil {
		return nil, 0, "", 0, err
	}
	out := make([]biz.SplitRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, biz.SplitRow{
			ID:                  row.ID,
			Label:               row.ID,
			Subtitle:            row.Subtitle,
			InputTokens:         row.InputTokens,
			OutputTokens:        row.OutputTokens,
			CachedTokens:        row.CachedTokens,
			CacheWrite5mTokens:  row.CacheWrite5mTokens,
			CacheWrite1hTokens:  row.CacheWrite1hTokens,
			CacheWriteTokens:    row.CacheWriteTokens,
			CacheWrite30mTokens: row.CacheWrite30mTokens,
			CacheWrite12hTokens: row.CacheWrite12hTokens,
			CostUsdCents:        row.CostUsdCents,
			CostUSD:             row.CostUSD,
			CostUSDExact:        row.CostUSDExact,
			Requests:            row.Requests,
		})
	}
	return out, totals.CostUSD, totals.CostUSDExact, total, nil
}

func (r *usageRepo) ModelMetrics(ctx context.Context, userScope biz.UserScope, rng biz.UsageRange) ([]biz.ModelMetric, error) {
	db := r.data.analyticsDB().WithContext(ctx)
	table, err := r.data.analyticsUsageTable(ctx)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Model               string
		Requests            int64
		FirstTokenP50       float64
		FirstTokenP95       float64
		FullP50             float64
		FullP95             float64
		SuccessRate         float64
		InputTokens         int64
		OutputTokens        int64
		CachedTokens        int64
		CacheWrite5mTokens  int64 `gorm:"column:cache_write_5m_tokens"`
		CacheWrite1hTokens  int64 `gorm:"column:cache_write_1h_tokens"`
		CacheWriteTokens    int64 `gorm:"column:cache_write_tokens"`
		CacheWrite30mTokens int64 `gorm:"column:cache_write_30m_tokens"`
		CacheWrite12hTokens int64 `gorm:"column:cache_write_12h_tokens"`
		CostUsdCents        int64
		CostUSD             float64
		CostUSDExact        string
	}
	scope, scopeArgs := usageScope("", userScope)
	query := fmt.Sprintf(`
		SELECT
			model,
			COUNT(*)                                                        AS requests,
			percentile_cont(0.5)  WITHIN GROUP (ORDER BY first_token_ms)    AS first_token_p50,
			percentile_cont(0.95) WITHIN GROUP (ORDER BY first_token_ms)    AS first_token_p95,
			percentile_cont(0.5)  WITHIN GROUP (ORDER BY duration_ms)       AS full_p50,
			percentile_cont(0.95) WITHIN GROUP (ORDER BY duration_ms)       AS full_p95,
			AVG(CASE WHEN ok THEN 1.0 ELSE 0.0 END) * 100                   AS success_rate,
			COALESCE(SUM(input_tokens),0)                                   AS input_tokens,
			COALESCE(SUM(output_tokens),0)                                  AS output_tokens,
			COALESCE(SUM(cached_tokens),0)                                  AS cached_tokens,
			COALESCE(SUM(cache_write_5m_tokens),0)                           AS cache_write_5m_tokens,
			COALESCE(SUM(cache_write_1h_tokens),0)                           AS cache_write_1h_tokens,
			COALESCE(SUM(cache_write_tokens),0)                              AS cache_write_tokens,
			COALESCE(SUM(cache_write_30m_tokens),0) AS cache_write_30m_tokens,
			COALESCE(SUM(cache_write_12h_tokens),0) AS cache_write_12h_tokens,
			COALESCE(SUM(cost_usd_cents),0)                                 AS cost_usd_cents,
			COALESCE(SUM(cost_usd),0)::double precision                     AS cost_usd,
			COALESCE(SUM(cost_usd),0)::text                                 AS cost_usd_exact
		FROM %s
		WHERE ts >= ? AND ts < ?%s
		GROUP BY model
		ORDER BY cost_usd DESC`, table, scope)
	args := append([]any{rng.From, rng.To}, scopeArgs...)
	err = db.Raw(query, args...).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make([]biz.ModelMetric, 0, len(rows))
	for _, row := range rows {
		out = append(out, biz.ModelMetric{
			Model:               row.Model,
			Requests:            row.Requests,
			FirstTokenMsP50:     row.FirstTokenP50,
			FirstTokenMsP95:     row.FirstTokenP95,
			FullP50Ms:           row.FullP50,
			FullP95Ms:           row.FullP95,
			SuccessRatePercent:  row.SuccessRate,
			InputTokens:         row.InputTokens,
			OutputTokens:        row.OutputTokens,
			CachedTokens:        row.CachedTokens,
			CacheWrite5mTokens:  row.CacheWrite5mTokens,
			CacheWrite1hTokens:  row.CacheWrite1hTokens,
			CacheWriteTokens:    row.CacheWriteTokens,
			CacheWrite30mTokens: row.CacheWrite30mTokens,
			CacheWrite12hTokens: row.CacheWrite12hTokens,
			CostUsdCents:        row.CostUsdCents,
			CostUSD:             row.CostUSD,
			CostUSDExact:        row.CostUSDExact,
		})
	}
	return out, nil
}
