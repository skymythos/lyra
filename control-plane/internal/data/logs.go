package data

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/gorm"
)

type logsRepo struct {
	data *Data
	log  *log.Helper
}

// NewLogsRepo builds the call-log repository over the unified retained Usage
// table. Member queries are scoped by user_id; administrators can query all users.
func NewLogsRepo(data *Data, logger log.Logger) biz.LogsRepo {
	return &logsRepo{data: data, log: log.NewHelper(logger)}
}

// logRow is the read projection used by Call Logs. Display names are joined at
// query time so the physical Usage parents remain the only per-request facts.
type logRow struct {
	RequestID            string
	Ts                   time.Time
	ClientIP             *string
	IsStream             *bool
	RequestPath          *string
	LyraExecutionID      *string
	LyraParentRequestID  *string
	RouteTrace           []byte
	UserName             string
	UserID               *int64
	APIKeyName           string
	APIKeyID             int64
	Model                string
	ResponseModel        *string
	FirstTokenMs         int
	DurationMs           int
	OriginalCostUsdCents *int64
	CostUsdCents         int64
	OriginalCostUSD      *string
	CostUSD              string
	Settled              bool
	BillingStatus        string
	OK                   bool `gorm:"column:ok"`
	ErrorCode            *string
	IsFallback           bool
	InputTokens          int
	OutputTokens         int
	CachedTokens         int
	ReasoningTokens      int
	CacheWrite5mTokens   int `gorm:"column:cache_write_5m_tokens"`
	CacheWrite1hTokens   int `gorm:"column:cache_write_1h_tokens"`
	CacheWriteTokens     int `gorm:"column:cache_write_tokens"`
	CacheWrite30mTokens  int `gorm:"column:cache_write_30m_tokens"`
	CacheWrite12hTokens  int `gorm:"column:cache_write_12h_tokens"`
	BillingBreakdown     []byte
	UpstreamRequestID    *string
	Family               string
	ProviderUsage        []byte
	ToolFacts            []byte
	ToolSuccessfulCalls  int64
	ToolOriginalCostUSD  *string
	ToolCostUSD          string
	ToolBillingBreakdown []byte
	ToolBillingStatus    string
	ToolBillingSettledAt *time.Time
}

// derefInt64OrZero coalesces a nullable scan value for display projections.
func derefInt64OrZero(value *int64) int64 {
	if value == nil {
		return 0
	}
	return *value
}

const logProjection = `
	ur.request_id,
	ur.ts,
	ur.client_ip,
	ur.is_stream,
	ur.request_path,
	ur.lyra_execution_id,
	ur.lyra_parent_request_id::text AS lyra_parent_request_id,
	ur.route_trace,
	COALESCE(u.name, '') AS user_name,
	ur.user_id,
	COALESCE(ak.name, '') AS api_key_name,
	ur.api_key_id,
	ur.model,
	ur.response_model,
	ur.first_token_ms,
	ur.duration_ms,
	ur.original_cost_usd_cents,
	ur.cost_usd_cents,
	ur.original_cost_usd::text AS original_cost_usd,
	ur.cost_usd::text AS cost_usd,
	ur.settled,
	ur.billing_status,
	ur.ok,
	ur.error_code,
	ur.is_fallback,
	ur.input_tokens,
	ur.output_tokens,
	ur.cached_tokens,
	ur.reasoning_tokens,
	ur.cache_write_5m_tokens,
	ur.cache_write_1h_tokens,
	ur.cache_write_tokens,
	ur.billing_breakdown,
	ur.upstream_request_id`

const logDetailProjection = logProjection + `,
	ur.family,
	ur.cache_write_30m_tokens,
	ur.cache_write_12h_tokens,
	ur.provider_usage,
	ur.tool_facts,
	ur.tool_successful_calls,
	ur.tool_original_cost_usd::text AS tool_original_cost_usd,
	ur.tool_cost_usd::text AS tool_cost_usd,
	ur.tool_billing_breakdown,
	ur.tool_billing_status,
	ur.tool_billing_settled_at`

// Lists only need the policy summary for the badge. Keep the potentially
// 16-KiB step array on the detail endpoint so large pages stay bounded.
var logListProjection = strings.Replace(
	logProjection,
	"ur.route_trace,",
	"CASE WHEN ur.route_trace IS NULL THEN NULL ELSE jsonb_set(ur.route_trace, '{steps}', '[]'::jsonb, true) END AS route_trace,",
	1,
)

const logUsageSearch = `
	ur.request_id::text LIKE ?
	OR LOWER(COALESCE(u.name, '')) LIKE ?
	OR LOWER(ur.model) LIKE ?
	OR LOWER(COALESCE(ur.client_ip::text, '')) LIKE ?
	OR LOWER(COALESCE(ur.request_path, '')) LIKE ?
	OR LOWER(COALESCE(ur.route_trace->>'policy_name', '')) LIKE ?`

func (r *logsRepo) query(ctx context.Context, projection string) (*gorm.DB, error) {
	db := r.data.analyticsDB().WithContext(ctx)
	table, err := r.data.analyticsUsageTable(ctx)
	if err != nil {
		return nil, err
	}
	return logUsageQuery(db, table, projection), nil
}

func logUsageQuery(db *gorm.DB, table, projection string) *gorm.DB {
	return db.
		Table(table + " AS ur").
		Select(projection).
		Joins("LEFT JOIN api_keys AS ak ON ak.id = ur.api_key_id").
		Joins("LEFT JOIN users AS u ON u.id = ur.user_id")
}

func toLogItem(m *logRow) (*biz.LogItem, error) {
	it := &biz.LogItem{
		RequestID:            m.RequestID,
		Time:                 m.Ts,
		ClientIP:             m.ClientIP,
		IsStream:             m.IsStream,
		RequestPath:          m.RequestPath,
		LyraExecutionID:      m.LyraExecutionID,
		LyraParentRequestID:  m.LyraParentRequestID,
		UserName:             m.UserName,
		UserID:               derefInt64OrZero(m.UserID),
		APIKeyName:           m.APIKeyName,
		APIKeyID:             m.APIKeyID,
		Model:                m.Model,
		FirstTokenMs:         m.FirstTokenMs,
		DurationMs:           m.DurationMs,
		OriginalCostUsdCents: m.OriginalCostUsdCents,
		CostUsdCents:         m.CostUsdCents,
		OriginalCostUSD:      m.OriginalCostUSD,
		CostUSD:              m.CostUSD,
		Settled:              m.Settled,
		BillingStatus:        m.BillingStatus,
		OK:                   m.OK,
		IsFallback:           m.IsFallback,
		InputTokens:          m.InputTokens,
		OutputTokens:         m.OutputTokens,
		CachedTokens:         m.CachedTokens,
		ReasoningTokens:      m.ReasoningTokens,
		CacheWrite5mTokens:   m.CacheWrite5mTokens,
		CacheWrite1hTokens:   m.CacheWrite1hTokens,
		CacheWriteTokens:     m.CacheWriteTokens,
	}
	if len(m.RouteTrace) > 0 {
		var trace biz.RoutingTrace
		if err := json.Unmarshal(m.RouteTrace, &trace); err != nil {
			return nil, err
		}
		it.RoutingTrace = &trace
	}
	if m.ResponseModel != nil {
		it.ResponseModel = *m.ResponseModel
	}
	if m.ErrorCode != nil {
		it.ErrorCode = *m.ErrorCode
	}
	return it, nil
}

func (r *logsRepo) List(ctx context.Context, userScope biz.UserScope, f biz.LogFilter, offset, limit int) ([]*biz.LogItem, int64, error) {
	switch f.View {
	case biz.LogViewGrouped:
		return r.listGrouped(ctx, userScope, f, offset, limit)
	case biz.LogViewLyraCalls:
		return r.listLyraCalls(ctx, userScope, f.ExecutionID, offset, limit)
	}

	db, err := r.query(ctx, logListProjection)
	if err != nil {
		return nil, 0, err
	}
	db = filterLogUsageList(db, logsUserFilter(userScope, f.UserID), f)
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []logRow
	if err := db.Order("ur.ts DESC").Offset(offset).Limit(limit).Scan(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]*biz.LogItem, 0, len(rows))
	for i := range rows {
		item, err := toLogItem(&rows[i])
		if err != nil {
			return nil, 0, err
		}
		out = append(out, item)
	}
	return out, total, nil
}

func logsUserFilter(scope biz.UserScope, selected *int64) *int64 {
	if !scope.AllUsers {
		return &scope.ActorUserID
	}
	return selected
}

func filterLogsByUser(db *gorm.DB, column string, userID *int64) *gorm.DB {
	if userID != nil {
		return db.Where(column+" = ?", *userID)
	}
	return db
}

func logSearchPattern(query string) string {
	if q := strings.TrimSpace(query); q != "" {
		return "%" + strings.ToLower(q) + "%"
	}
	return ""
}

func filterLogUsageList(db *gorm.DB, userID *int64, f biz.LogFilter) *gorm.DB {
	db = db.Where("ur.ts >= ? AND ur.ts < ?", f.From, f.To)
	db = filterLogsByUser(db, "ur.user_id", userID)
	switch f.Status {
	case "ok":
		db = db.Where("ur.ok = true")
	case "fail":
		db = db.Where("ur.ok = false")
	}
	if f.APIKeyID != nil {
		db = db.Where("ur.api_key_id = ?", *f.APIKeyID)
	}
	if f.Model != "" {
		db = db.Where("ur.model = ?", f.Model)
	}
	if like := logSearchPattern(f.Query); like != "" {
		condition := logUsageSearch
		args := []any{like, like, like, like, like, like}
		if f.View == biz.LogViewGrouped {
			condition += " OR LOWER(ur.lyra_execution_id) LIKE ? OR ur.lyra_parent_request_id::text LIKE ?"
			args = append(args, like, like)
		}
		db = db.Where("("+condition+")", args...)
	}
	return db
}

func (r *logsRepo) Detail(ctx context.Context, userScope biz.UserScope, requestID string, keyID *int64) (*biz.LogDetail, error) {
	var m logRow
	query, err := r.query(ctx, logDetailProjection)
	if err != nil {
		return nil, err
	}
	requestID = strings.TrimSpace(requestID)
	query = query.Where("ur.request_id = ?", requestID)
	if !userScope.AllUsers {
		query = query.Where("ur.user_id = ?", userScope.ActorUserID)
	}
	if keyID != nil {
		query = query.Where("ur.api_key_id = ?", *keyID)
	}
	err = query.Take(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	item, err := toLogItem(&m)
	if err != nil {
		return nil, err
	}
	d := &biz.LogDetail{LogItem: *item}
	if len(m.BillingBreakdown) > 0 {
		if err := json.Unmarshal(m.BillingBreakdown, &d.Billing); err != nil {
			return nil, err
		}
	}
	if d.Billing == nil {
		d.Billing, err = r.lyraSettlementBilling(ctx, &m)
		if err != nil {
			return nil, err
		}
	}
	if m.UpstreamRequestID != nil {
		d.UpstreamRequestID = *m.UpstreamRequestID
	}
	d.Family = m.Family
	if len(m.ProviderUsage) > 0 {
		d.ProviderUsage = append([]byte(nil), m.ProviderUsage...)
	}
	if len(m.ToolFacts) > 0 {
		d.ToolFacts = append([]byte(nil), m.ToolFacts...)
	}
	if m.ToolBillingStatus != "" && m.ToolBillingStatus != "not_applicable" {
		d.ToolBilling = &biz.ToolBillingDetail{
			Status: m.ToolBillingStatus, SuccessfulCalls: m.ToolSuccessfulCalls,
			CostUSD: m.ToolCostUSD, SettledAt: m.ToolBillingSettledAt,
		}
		if m.ToolOriginalCostUSD != nil {
			d.ToolBilling.OriginalCostUSD = *m.ToolOriginalCostUSD
		}
		if len(m.ToolBillingBreakdown) > 0 {
			if err := json.Unmarshal(m.ToolBillingBreakdown, &d.ToolBilling.Billing); err != nil {
				return nil, err
			}
		}
	}
	d.LyraContent = r.lyraContent(ctx, &m)
	return d, nil
}
