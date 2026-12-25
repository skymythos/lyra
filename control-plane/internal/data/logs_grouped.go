package data

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"gorm.io/gorm"
)

const lyraReportOK = "er.status IN ('completed', 'degraded')"

const lyraLogUsageMatch = `
	ur.lyra_execution_id = er.execution_id
	AND ur.api_key_id = er.api_key_id
	AND ur.user_id IS NOT DISTINCT FROM er.actor_user_id
	AND (ur.lyra_parent_request_id IS NULL OR ur.lyra_parent_request_id = er.parent_request_id)`

var groupedLogsSQL = `
	WITH candidates AS (
		? UNION ALL ?
	), page AS (
		SELECT request_id, ts, api_key_id, execution_id
		FROM candidates
		ORDER BY ts DESC, request_id DESC, api_key_id DESC, execution_id DESC NULLS LAST
		LIMIT ? OFFSET ?
	), costs AS (?)
	SELECT ` + logListProjection + `,
		totals.total,
		p.request_id::text AS grouped_request_id,
		p.ts AS grouped_time,
		p.api_key_id AS grouped_api_key_id,
		p.execution_id,
		er.actor_user_id AS execution_user_id,
		er.model AS execution_model,
		er.mode AS execution_mode,
		er.status AS execution_status,
		er.attempt_count AS execution_attempt_count,
		er.finished_at AS execution_finished_at,
		er.duration_ms AS execution_duration_ms,
		er.input_tokens AS execution_input_tokens,
		er.output_tokens AS execution_output_tokens,
		er.total_tokens AS execution_total_tokens,
		` + lyraReportOK + ` AS execution_ok,
		COALESCE(costs.cost, 0)::text AS execution_cost
	FROM (SELECT COUNT(*) AS total FROM candidates) AS totals
	LEFT JOIN page AS p ON true
	LEFT JOIN usage_records AS ur ON p.execution_id IS NULL
		AND (ur.api_key_id, ur.ts, ur.request_id) = (p.api_key_id, p.ts, p.request_id)
	LEFT JOIN lyra_execution_reports AS er ON er.execution_id = p.execution_id
	LEFT JOIN costs ON costs.execution_id = p.execution_id
	LEFT JOIN api_keys AS ak ON ak.id = p.api_key_id
	LEFT JOIN users AS u ON u.id = COALESCE(ur.user_id, er.actor_user_id)
	ORDER BY p.ts DESC, p.request_id DESC, p.api_key_id DESC, p.execution_id DESC NULLS LAST`

type groupedLogRow struct {
	Log                   logRow `gorm:"embedded"`
	Total                 int64
	GroupedRequestID      *string
	GroupedTime           time.Time
	GroupedAPIKeyID       int64
	ExecutionID           *string
	ExecutionUserID       *int64
	ExecutionModel        string
	ExecutionMode         string
	ExecutionStatus       string
	ExecutionAttemptCount int
	ExecutionFinishedAt   *time.Time
	ExecutionDurationMs   int
	ExecutionInputTokens  int
	ExecutionOutputTokens int
	ExecutionTotalTokens  int
	ExecutionOK           bool
	ExecutionCost         string
}

func (r *logsRepo) listGrouped(ctx context.Context, scope biz.UserScope, f biz.LogFilter, offset, limit int) ([]*biz.LogItem, int64, error) {
	db := r.data.analyticsDB().WithContext(ctx)
	userID := logsUserFilter(scope, f.UserID)

	reports := filterLogsByUser(db.Table("lyra_execution_reports AS er"), "er.actor_user_id", userID)
	matchingReport := reports.Session(&gorm.Session{}).Select("1").Where(lyraLogUsageMatch)
	usage := logUsageQuery(db, usageRecordsTable, "ur.request_id, ur.ts, ur.api_key_id, NULL::varchar AS execution_id")
	usage = filterLogUsageList(usage, userID, f).Where("NOT EXISTS (?)", matchingReport)

	children := db.Table(usageRecordsTable + " AS ur").Select("1").Where(lyraLogUsageMatch)
	reports = reports.Select("er.parent_request_id AS request_id, er.started_at AS ts, er.api_key_id, er.execution_id").
		Joins("LEFT JOIN users AS u ON u.id = er.actor_user_id")
	reports = filterLyraReportList(reports, children, f)

	costs := db.Table("page").Select("page.execution_id, SUM(ur.cost_usd) AS cost").
		Joins("JOIN lyra_execution_reports AS er ON er.execution_id = page.execution_id").
		Joins("JOIN usage_records AS ur ON " + lyraLogUsageMatch).
		Where("(ur.settled OR ur.tool_billing_status = 'settled')").Group("page.execution_id")

	var rows []groupedLogRow
	if err := db.Raw(groupedLogsSQL, usage, reports, limit, offset, costs).Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]*biz.LogItem, 0, len(rows))
	var total int64
	for i := range rows {
		row := &rows[i]
		total = row.Total
		if row.GroupedRequestID == nil {
			continue
		}
		if row.ExecutionID != nil {
			out = append(out, row.executionLogItem())
			continue
		}
		item, err := toLogItem(&row.Log)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, item)
	}
	return out, total, nil
}

func filterLyraReportList(reports, children *gorm.DB, f biz.LogFilter) *gorm.DB {
	reports = reports.Where("er.started_at >= ? AND er.started_at < ?", f.From, f.To)
	if f.APIKeyID != nil {
		reports = reports.Where("er.api_key_id = ?", *f.APIKeyID)
	}
	switch f.Status {
	case "ok":
		reports = reports.Where(lyraReportOK)
	case "fail":
		reports = reports.Where("er.status IN ('failed', 'cancelled')")
	}
	if f.Model != "" {
		matchingModel := children.Session(&gorm.Session{}).Where("ur.model = ?", f.Model)
		reports = reports.Where("(er.model = ? OR EXISTS (?))", f.Model, matchingModel)
	}
	if like := logSearchPattern(f.Query); like != "" {
		matchingQuery := children.Session(&gorm.Session{}).
			Joins("LEFT JOIN users AS u ON u.id = ur.user_id").
			Where("("+logUsageSearch+")", like, like, like, like, like, like)
		reports = reports.Where(`(
			LOWER(er.execution_id) LIKE ?
			OR er.parent_request_id::text LIKE ?
			OR LOWER(er.model) LIKE ?
			OR LOWER(COALESCE(u.name, '')) LIKE ?
			OR EXISTS (?)
		)`, like, like, like, like, matchingQuery)
	}
	return reports
}

func (row *groupedLogRow) executionLogItem() *biz.LogItem {
	return &biz.LogItem{
		RequestID:           *row.GroupedRequestID,
		Time:                row.GroupedTime,
		LyraExecutionID:     row.ExecutionID,
		LyraParentRequestID: row.GroupedRequestID,
		LyraExecution: &biz.LogLyraExecution{
			ExecutionID:  *row.ExecutionID,
			AttemptCount: row.ExecutionAttemptCount,
			Model:        row.ExecutionModel,
			Mode:         row.ExecutionMode,
			Status:       row.ExecutionStatus,
			StartedAt:    row.GroupedTime,
			FinishedAt:   row.ExecutionFinishedAt,
			InputTokens:  row.ExecutionInputTokens,
			OutputTokens: row.ExecutionOutputTokens,
			TotalTokens:  row.ExecutionTotalTokens,
			CostUSD:      row.ExecutionCost,
		},
		UserName:      row.Log.UserName,
		UserID:        derefInt64OrZero(row.ExecutionUserID),
		APIKeyName:    row.Log.APIKeyName,
		APIKeyID:      row.GroupedAPIKeyID,
		Model:         row.ExecutionModel,
		DurationMs:    row.ExecutionDurationMs,
		CostUSD:       row.ExecutionCost,
		BillingStatus: "not_applicable",
		OK:            row.ExecutionOK,
		InputTokens:   row.ExecutionInputTokens,
		OutputTokens:  row.ExecutionOutputTokens,
	}
}

var lyraCallsSQL = `
	WITH report AS (?), candidates AS (?), page AS (
		SELECT request_id, ts, api_key_id
		FROM candidates
		ORDER BY ts, request_id
		LIMIT ? OFFSET ?
	), attempts AS (
		SELECT attempt.value->>'request_id' AS request_id,
			MAX(attempt.value->>'role') AS role,
			MAX(attempt.value->>'status') AS status,
			MAX(attempt.value->>'started_at') AS started_at,
			MAX(attempt.value->>'ended_at') AS ended_at
		FROM report
		CROSS JOIN LATERAL jsonb_array_elements(
			CASE WHEN jsonb_typeof(report.report_json->'attempts') = 'array'
				THEN report.report_json->'attempts' ELSE '[]'::jsonb END
		) AS attempt(value)
		WHERE jsonb_typeof(attempt.value->'request_id') = 'string'
		GROUP BY attempt.value->>'request_id'
		HAVING COUNT(*) = 1
	)
	SELECT ` + logListProjection + `, totals.total,
		attempts.role AS attempt_role, attempts.status AS attempt_status,
		attempts.started_at AS attempt_started_at, attempts.ended_at AS attempt_ended_at
	FROM report
	CROSS JOIN (SELECT COUNT(*) AS total FROM candidates) AS totals
	LEFT JOIN page AS p ON true
	LEFT JOIN usage_records AS ur
		ON (ur.api_key_id, ur.ts, ur.request_id) = (p.api_key_id, p.ts, p.request_id)
	LEFT JOIN attempts ON attempts.request_id = ur.request_id::text
	LEFT JOIN api_keys AS ak ON ak.id = ur.api_key_id
	LEFT JOIN users AS u ON u.id = ur.user_id
	ORDER BY p.ts, p.request_id`

func (r *logsRepo) listLyraCalls(ctx context.Context, scope biz.UserScope, executionID string, offset, limit int) ([]*biz.LogItem, int64, error) {
	db := r.data.analyticsDB().WithContext(ctx)
	userID := logsUserFilter(scope, nil)
	report := db.Table("lyra_execution_reports AS er").Select("er.execution_id, er.api_key_id, er.actor_user_id, er.parent_request_id, er.report_json").
		Where("er.execution_id = ?", executionID)
	report = filterLogsByUser(report, "er.actor_user_id", userID)
	usage := db.Table(usageRecordsTable + " AS ur").Select("ur.request_id, ur.ts, ur.api_key_id").
		Joins("JOIN report AS er ON " + lyraLogUsageMatch)

	var rows []lyraCallRow
	if err := db.Raw(lyraCallsSQL, report, usage, limit, offset).Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	if len(rows) == 0 {
		return nil, 0, apierr.New(apierr.ResourceNotFound, "Lyra execution not found")
	}
	out := make([]*biz.LogItem, 0, len(rows))
	for i := range rows {
		row := &rows[i].Log
		if row.RequestID == "" {
			continue
		}
		item, err := toLogItem(row)
		if err != nil {
			return nil, 0, err
		}
		item.LyraAttempt = rows[i].lyraAttempt()
		out = append(out, item)
	}
	return out, rows[0].Total, nil
}

type lyraCallRow struct {
	Log              logRow `gorm:"embedded"`
	Total            int64
	AttemptRole      *string
	AttemptStatus    *string
	AttemptStartedAt *string
	AttemptEndedAt   *string
}

func (row *lyraCallRow) lyraAttempt() *biz.LogLyraAttempt {
	if row.AttemptRole == nil || row.AttemptStatus == nil || row.AttemptStartedAt == nil {
		return nil
	}
	switch *row.AttemptRole {
	case "panel", "researcher", "analyst", "verifier", "synthesizer", "router", "answer":
	default:
		return nil
	}
	switch *row.AttemptStatus {
	case "running", "succeeded", "failed", "cancelled":
	default:
		return nil
	}
	startedAt, err := time.Parse(time.RFC3339Nano, *row.AttemptStartedAt)
	if err != nil {
		return nil
	}
	attempt := &biz.LogLyraAttempt{Role: *row.AttemptRole, Status: *row.AttemptStatus, StartedAt: startedAt}
	if row.AttemptEndedAt != nil {
		endedAt, err := time.Parse(time.RFC3339Nano, *row.AttemptEndedAt)
		if err != nil {
			return nil
		}
		attempt.EndedAt = &endedAt
	}
	return attempt
}
