package data

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type usageAggregatorRepo struct {
	data *Data
	log  *log.Helper
}

const usageAggregationWorkspaceBatch = 1000

// NewUsageAggregatorRepo builds the aggregation repository used by the
// usage_daily_aggregator worker.
func NewUsageAggregatorRepo(data *Data, logger log.Logger) biz.UsageAggregatorRepo {
	return &usageAggregatorRepo{data: data, log: log.NewHelper(logger)}
}

// AggregateDay UPSERTs a full day from both physical Usage parents into usage_daily_agg using
// PostgreSQL's ON CONFLICT ... DO UPDATE. Grouping mirrors the PK of
// usage_daily_agg (workspace_id, day, api_key_id, member_id, model) so re-running
// the same day is idempotent — the SUMs replace the prior roll-up.
func (r *usageAggregatorRepo) WorkspaceIDsForDay(ctx context.Context, day time.Time) ([]int64, error) {
	dayStart := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	dayEnd := dayStart.Add(24 * time.Hour)
	var workspaceIDs []int64
	err := r.data.primaryDB().WithContext(ctx).Raw(`
SELECT DISTINCT workspace_id
FROM (
	SELECT workspace_id, ts, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd FROM personal_usage_records
	UNION ALL
	SELECT workspace_id, ts, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd FROM enterprise_usage_records
) AS usage
WHERE ts >= ? AND ts < ? AND (ok = true OR (usage_report_schema_version = 3 AND tool_billing_status = 'settled' AND tool_cost_usd > 0)) AND (settled = true OR tool_billing_status = 'settled')
ORDER BY workspace_id`, dayStart, dayEnd).Scan(&workspaceIDs).Error
	return workspaceIDs, err
}

func (r *usageAggregatorRepo) AggregateDay(ctx context.Context, day time.Time, workspaceIDs []int64) (int64, error) {
	if len(workspaceIDs) == 0 {
		return 0, nil
	}
	dayStart := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	dayEnd := dayStart.Add(24 * time.Hour)
	const sql = `
INSERT INTO usage_daily_agg (
	workspace_id, day, api_key_id, member_id, model,
	requests, input_tokens, output_tokens, cost_usd_cents, cost_usd, updated_at
)
SELECT
	workspace_id,
	?::date AS day,
	api_key_id,
	COALESCE(member_id, 0),
	model,
	COUNT(*)::bigint             AS requests,
	SUM(input_tokens)::bigint    AS input_tokens,
	SUM(output_tokens)::bigint   AS output_tokens,
	LEAST(SUM(cost_usd_cents), 9223372036854775807)::bigint AS cost_usd_cents,
	SUM(cost_usd)                 AS cost_usd,
	now()                        AS updated_at
FROM (
	SELECT * FROM personal_usage_records
	UNION ALL
	SELECT * FROM enterprise_usage_records
) AS usage
WHERE ts >= ? AND ts < ? AND (ok = true OR (usage_report_schema_version = 3 AND tool_billing_status = 'settled' AND tool_cost_usd > 0)) AND (settled = true OR tool_billing_status = 'settled')
  AND NOT (COALESCE(billing_breakdown, '{}'::jsonb) @> '{"preview":true}'::jsonb)
  AND workspace_id IN ?
GROUP BY workspace_id, api_key_id, COALESCE(member_id, 0), model
ON CONFLICT (workspace_id, day, api_key_id, member_id, model)
DO UPDATE SET
	requests       = EXCLUDED.requests,
	input_tokens   = EXCLUDED.input_tokens,
	output_tokens  = EXCLUDED.output_tokens,
	cost_usd_cents = EXCLUDED.cost_usd_cents,
	cost_usd       = EXCLUDED.cost_usd,
	updated_at     = EXCLUDED.updated_at
WHERE usage_daily_agg.updated_at <= EXCLUDED.updated_at
`
	var rowsAffected int64
	for start := 0; start < len(workspaceIDs); start += usageAggregationWorkspaceBatch {
		end := start + usageAggregationWorkspaceBatch
		if end > len(workspaceIDs) {
			end = len(workspaceIDs)
		}
		res := r.data.primaryDB().WithContext(ctx).Exec(sql, dayStart, dayStart, dayEnd, workspaceIDs[start:end])
		rowsAffected += res.RowsAffected
		if res.Error != nil {
			return rowsAffected, res.Error
		}
	}
	return rowsAffected, nil
}
