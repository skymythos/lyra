package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// onConflictDoNothing returns the ON CONFLICT DO NOTHING clause for idempotent
// inserts (used by Usage settlement).
func onConflictDoNothing() clause.Expression {
	return clause.OnConflict{DoNothing: true}
}

type gatewayRepo struct {
	data  *Data
	cache *APIKeyCacheWriter
	log   *log.Helper
}

// NewGatewayRepo builds the synchronous usage repository.
func NewGatewayRepo(data *Data, cache *APIKeyCacheWriter, logger log.Logger) biz.GatewayRepo {
	return &gatewayRepo{data: data, cache: cache, log: log.NewHelper(logger)}
}

// ReportUsage records usage and settles its supply reservation in one
// PostgreSQL transaction before the internal endpoint acknowledges it.
func (r *gatewayRepo) ReportUsage(ctx context.Context, in *biz.GatewayReportInput) error {
	if in == nil {
		return fmt.Errorf("usage report is required")
	}
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if in.UnpriceableReason != "" {
			fact := &biz.GatewayUnpriceableSupplyUsage{Report: *in, Reason: in.UnpriceableReason}
			if err := recordUnpriceableSupplyUsageTx(tx, fact); err != nil {
				return err
			}
			*in = fact.Report
			return nil
		}
		if in.SupplyReservationID != "" {
			if err := settleSupplyUsageCost(tx, in); err != nil {
				var reportErr *biz.GatewayReportError
				if errors.As(err, &reportErr) && reviewReasonAllowed(reportErr.Code) {
					fact := &biz.GatewayUnpriceableSupplyUsage{Report: *in, Reason: reportErr.Code}
					if err := recordUnpriceableSupplyUsageTx(tx, fact); err != nil {
						return err
					}
					*in = fact.Report
					return nil
				}
				return err
			}
		}
		_, _, err := settleUsageWithResult(tx, in)
		if err != nil {
			return err
		}
		if in.SupplyReservationID != "" && in.DeliveryStatus != "unknown" {
			return resolveSupplyUsageReviewFactsTx(tx, in.SupplyReservationID)
		}
		return nil
	})
	if err != nil || in.APIKeyID <= 0 || r.cache == nil || r.cache.cache == nil {
		return err
	}
	return r.refreshSettledSpend(ctx, in.APIKeyID, in.Ts)
}

// ReportUsageBatch gives every report an independent transaction and result.
func (r *gatewayRepo) ReportUsageBatch(ctx context.Context, reports []*biz.GatewayReportInput) []error {
	errs := make([]error, len(reports))
	for i := range reports {
		errs[i] = r.ReportUsage(ctx, reports[i])
	}
	return errs
}

func (r *gatewayRepo) refreshSettledSpend(ctx context.Context, apiKeyID int64, ts time.Time) error {
	timezones, err := r.cache.currentSpendTimezones(ctx, apiKeyID)
	if err != nil {
		return err
	}
	for _, timezone := range timezones {
		start, end, err := platformDayBounds(ts, timezone)
		if err != nil {
			return err
		}
		cents, err := r.settledSpendCents(ctx, usageRecordsTable, apiKeyID, start, end)
		if err != nil {
			return err
		}
		r.cache.SetSpendCentsAtLeast(ctx, apiKeyID, cents, start, timezone)
	}
	return nil
}

func (r *gatewayRepo) settledSpendCents(ctx context.Context, table string, apikeyID int64, start, end time.Time) (int64, error) {
	if table != usageRecordsTable {
		return 0, fmt.Errorf("invalid usage table")
	}
	var cents int64
	query := fmt.Sprintf(`
		SELECT LEAST(TRUNC(COALESCE(SUM(cost_usd), 0) * 100), 9223372036854775807)::bigint
		FROM %s
		WHERE api_key_id = ? AND ts >= ? AND ts < ? AND ok
		  AND (settled OR tool_billing_status = 'settled')`, table)
	if err := r.data.primaryDB().WithContext(ctx).
		Raw(query, apikeyID, start, end).
		Scan(&cents).Error; err != nil {
		return 0, err
	}
	return cents, nil
}

func platformDayBounds(ts time.Time, timezone string) (time.Time, time.Time, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	local := ts.In(loc)
	year, month, day := local.Date()
	start := time.Date(year, month, day, 0, 0, 0, 0, loc)
	return start.UTC(), start.AddDate(0, 0, 1).UTC(), nil
}

func settleUsageWithResult(tx *gorm.DB, in *biz.GatewayReportInput) (bool, string, error) {
	rec, err := usageRecordFromReport(in)
	if err != nil {
		return false, "", err
	}
	table := usageRecordsTable
	claimed, err := claimUsageSettlement(tx, in)
	if err != nil {
		return false, "", err
	}
	if !claimed {
		if in.SupplyReservationID != "" && rec.Settled {
			confirmed, err := confirmUnknownSupplyUsage(tx, table, in, rec)
			if err != nil {
				return false, table, err
			}
			if confirmed {
				return true, table, nil
			}
		}
		// Financial idempotency is global to the API key/request pair and
		// intentionally independent of the caller-supplied usage timestamp.
		if in.SupplyReservationID != "" {
			return false, table, requireExistingUsageMatches(tx, table, in, rec)
		}
		if in.ReportSchemaVersion >= 3 {
			return false, table, requireExistingUsageMatches(tx, table, in, rec)
		}
		if in.OK {
			applied, err := settleExistingPendingToolCharge(tx, table, in)
			return applied, table, err
		}
		return false, table, requireExistingUsageMatches(tx, table, in, rec)
	}
	// The API key/request identity deduplicates inserts in the ordinary usage table.
	insert := tx.Table(table).Clauses(onConflictDoNothing())
	res := insert.Create(rec)
	if res.Error != nil {
		return false, "", res.Error
	}
	if res.RowsAffected == 0 {
		// A duplicate is safe to acknowledge only when the existing row reached
		// its terminal state. Never silently acknowledge a report over an
		// incomplete record left by an old writer or manual recovery.
		if in.ReportSchemaVersion >= 3 && in.ToolBillingStatus == "waiting_bill" {
			return false, table, requireExistingRequestRecorded(tx, table, in)
		}
		return false, table, requireExistingUsageSettled(tx, table, in)
	}
	if in.SupplyReservationID == "" && !in.OK && in.ToolBillingStatus != "waiting_bill" {
		if err := markUsageSettled(tx, table, in); err != nil {
			return false, "", err
		}
	}
	return true, table, nil
}

func confirmUnknownSupplyUsage(tx *gorm.DB, table string, in *biz.GatewayReportInput, rec *UsageRecord) (bool, error) {
	var existing UsageRecord
	err := tx.Table(table).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("api_key_id = ? AND request_id = ?", in.APIKeyID, in.RequestID).
		Take(&existing).Error
	if err != nil {
		return false, err
	}
	if existing.Settled || existing.BillingFailureReason == nil || *existing.BillingFailureReason != "supply_outcome_unconfirmed" {
		return false, nil
	}
	if existing.UpstreamRequestID != nil && !sameOptionalString(existing.UpstreamRequestID, rec.UpstreamRequestID) {
		return false, apierr.New(apierr.Conflict, "usage confirmation upstream_request_id does not match")
	}
	if !sameUnknownConfirmationIdentity(&existing, rec) {
		return false, apierr.New(apierr.Conflict, "usage confirmation identity does not match")
	}
	columns := []string{
		"resource_status", "delivery_status", "upstream_request_id", "first_token_ms", "duration_ms", "input_tokens", "output_tokens",
		"cached_tokens", "reasoning_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens", "cache_write_tokens",
		"cache_write_30m_tokens", "cache_write_12h_tokens",
		"original_cost_usd_cents", "cost_usd_cents", "original_cost_usd", "cost_usd",
		"billing_breakdown", "billing_failure_reason", "billing_status", "settled", "ok", "error_code", "provider_usage",
	}
	if reviewMayFillResponseModel(&existing, rec) {
		columns = append(columns, "response_model")
	}
	if existing.ErrorCode != nil && reviewReasonAllowed(*existing.ErrorCode) {
		columns = append(columns, "tool_facts", "tool_pricing_snapshot", "tool_successful_calls", "tool_original_cost_usd", "tool_cost_usd", "tool_cost_usd_cents", "tool_billing_breakdown", "tool_billing_status", "tool_billing_settled_at")
	}
	result := tx.Table(table).
		Where("api_key_id = ? AND ts = ? AND request_id = ? AND settled = false AND billing_failure_reason = ?", existing.APIKeyID, existing.Ts, existing.RequestID, "supply_outcome_unconfirmed").
		Select(columns).Updates(rec)
	if result.Error != nil {
		return false, result.Error
	}
	if result.RowsAffected != 1 {
		return false, apierr.New(apierr.Conflict, "usage confirmation state changed")
	}
	return true, nil
}

func sameUnknownConfirmationIdentity(a, b *UsageRecord) bool {
	stable := sameOptionalInt(a.UsageReportSchemaVersion, b.UsageReportSchemaVersion) &&
		sameOptionalString(a.LyraExecutionID, b.LyraExecutionID) && sameOptionalString(a.LyraParentRequestID, b.LyraParentRequestID) &&
		sameOptionalString(a.ClientIP, b.ClientIP) && sameOptionalBool(a.IsStream, b.IsStream) &&
		sameOptionalString(a.RequestPath, b.RequestPath) && sameJSONValue(a.RouteTrace, b.RouteTrace) &&
		sameOptionalInt64(a.UserID, b.UserID) && a.Model == b.Model && (sameOptionalString(a.ResponseModel, b.ResponseModel) || reviewMayFillResponseModel(a, b)) &&
		a.Family == b.Family && a.Vendor == b.Vendor && a.IsFallback == b.IsFallback
	if !stable {
		return false
	}
	if a.ErrorCode != nil && *a.ErrorCode == biz.SupplyUpstreamRequestIDUntrusted &&
		(!b.OK || (b.ResourceStatus != nil && !sameOptionalString(a.ResourceStatus, b.ResourceStatus))) {
		return false
	}
	if a.ErrorCode != nil && reviewReasonAllowed(*a.ErrorCode) {
		return true
	}
	return sameJSONValue(a.ToolFacts, b.ToolFacts) && sameJSONValue(a.ToolPricingSnapshot, b.ToolPricingSnapshot) &&
		a.ToolSuccessfulCalls == b.ToolSuccessfulCalls && sameOptionalAmount(a.ToolOriginalCostUSD, b.ToolOriginalCostUSD) &&
		sameUsageAmount(a.ToolCostUSD, b.ToolCostUSD) && sameJSONValue(a.ToolBillingBreakdown, b.ToolBillingBreakdown) &&
		a.ToolBillingStatus == b.ToolBillingStatus
}

func reviewMayFillResponseModel(existing, incoming *UsageRecord) bool {
	return existing.ResponseModel == nil && incoming.ResponseModel != nil &&
		existing.ErrorCode != nil && reviewReasonAllowed(*existing.ErrorCode)
}

func requireExistingUsageMatches(tx *gorm.DB, table string, in *biz.GatewayReportInput, expected *UsageRecord) error {
	var existing UsageRecord
	if err := tx.Table(table).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("api_key_id = ? AND request_id = ?", in.APIKeyID, in.RequestID).
		Take(&existing).Error; err != nil {
		return err
	}
	if !sameTerminalUsageFacts(&existing, expected) {
		return apierr.New(apierr.Conflict, "usage report conflicts with the terminal record")
	}
	applyCanonicalUsageResult(in, &existing)
	return nil
}

func sameTerminalUsageFacts(a, b *UsageRecord) bool {
	return sameOptionalInt(a.UsageReportSchemaVersion, b.UsageReportSchemaVersion) &&
		sameOptionalString(a.LyraExecutionID, b.LyraExecutionID) && sameOptionalString(a.LyraParentRequestID, b.LyraParentRequestID) &&
		sameOptionalString(a.ResourceStatus, b.ResourceStatus) && sameOptionalString(a.DeliveryStatus, b.DeliveryStatus) &&
		sameOptionalString(a.UpstreamRequestID, b.UpstreamRequestID) && sameOptionalString(a.ClientIP, b.ClientIP) &&
		sameOptionalBool(a.IsStream, b.IsStream) && sameOptionalString(a.RequestPath, b.RequestPath) &&
		sameJSONValue(a.RouteTrace, b.RouteTrace) && sameOptionalInt64(a.UserID, b.UserID) && a.Model == b.Model &&
		sameOptionalString(a.ResponseModel, b.ResponseModel) && a.Family == b.Family && a.Vendor == b.Vendor &&
		a.FirstTokenMs == b.FirstTokenMs && a.DurationMs == b.DurationMs && a.InputTokens == b.InputTokens &&
		a.OutputTokens == b.OutputTokens && a.CachedTokens == b.CachedTokens && a.ReasoningTokens == b.ReasoningTokens &&
		a.CacheWrite5mTokens == b.CacheWrite5mTokens && a.CacheWrite1hTokens == b.CacheWrite1hTokens && a.CacheWriteTokens == b.CacheWriteTokens &&
		a.CacheWrite30mTokens == b.CacheWrite30mTokens && a.CacheWrite12hTokens == b.CacheWrite12hTokens &&
		sameOptionalAmount(a.OriginalCostUSD, b.OriginalCostUSD) && sameUsageAmount(a.CostUSD, b.CostUSD) &&
		sameJSONValue(a.BillingBreakdown, b.BillingBreakdown) && a.IsFallback == b.IsFallback && a.OK == b.OK &&
		sameOptionalString(a.ErrorCode, b.ErrorCode) && sameJSONValue(a.ProviderUsage, b.ProviderUsage) &&
		sameJSONValue(a.ToolFacts, b.ToolFacts) && sameJSONValue(a.ToolPricingSnapshot, b.ToolPricingSnapshot) &&
		a.ToolSuccessfulCalls == b.ToolSuccessfulCalls && sameOptionalAmount(a.ToolOriginalCostUSD, b.ToolOriginalCostUSD) &&
		sameUsageAmount(a.ToolCostUSD, b.ToolCostUSD) && sameJSONValue(a.ToolBillingBreakdown, b.ToolBillingBreakdown) &&
		a.ToolBillingStatus == b.ToolBillingStatus
}

func applyCanonicalUsageResult(in *biz.GatewayReportInput, rec *UsageRecord) {
	in.OK = rec.OK
	if rec.ResourceStatus != nil {
		in.ResourceStatus = *rec.ResourceStatus
	}
	if rec.DeliveryStatus != nil {
		in.DeliveryStatus = *rec.DeliveryStatus
	}
	in.CostUSD = rec.CostUSD
	in.CostUsdCents = rec.CostUsdCents
	in.OriginalCostUsdCents = rec.OriginalCostUsdCents
	in.OriginalCostUSD = ""
	if rec.OriginalCostUSD != nil {
		in.OriginalCostUSD = *rec.OriginalCostUSD
	}
	in.ToolBillingStatus = rec.ToolBillingStatus
	in.ToolSuccessfulCalls = rec.ToolSuccessfulCalls
	in.ToolCostUSD = rec.ToolCostUSD
}

func sameOptionalString(a, b *string) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func sameOptionalInt(a, b *int) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func sameOptionalInt64(a, b *int64) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func sameOptionalBool(a, b *bool) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

func sameOptionalAmount(a, b *string) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && sameUsageAmount(*a, *b))
}

func settleExistingPendingToolCharge(tx *gorm.DB, table string, in *biz.GatewayReportInput) (bool, error) {
	var existing UsageRecord
	if err := tx.Table(table).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("api_key_id = ? AND request_id = ? AND upstream_request_id = ?", in.APIKeyID, in.RequestID, in.UpstreamRequestID).
		Take(&existing).Error; err != nil {
		return false, fmt.Errorf("settle usage %s: load existing pending usage: %w", in.RequestID, err)
	}
	if !sameJSONValue(existing.ToolFacts, in.ToolFacts) {
		return false, fmt.Errorf("settle usage %s: duplicate tool facts do not match", in.RequestID)
	}
	if existing.ToolBillingStatus == "settled" {
		if existing.ToolSuccessfulCalls != in.ToolSuccessfulCalls || !sameUsageAmount(existing.ToolCostUSD, in.ToolCostUSD) {
			return false, fmt.Errorf("settle usage %s: duplicate tool settlement does not match", in.RequestID)
		}
		return false, nil
	}
	if in.ToolBillingStatus != "settled" || in.ToolSuccessfulCalls == 0 {
		return false, nil
	}
	if existing.Settled || existing.BillingStatus != "waiting_bill" {
		return false, fmt.Errorf("settle usage %s: cannot add tool charge after LLM settlement", in.RequestID)
	}
	existingCost, err := money.ParseDecimal(existing.CostUSD)
	if err != nil || existingCost.Sign() != 0 || existing.BillingBreakdown != nil {
		return false, fmt.Errorf("settle usage %s: pending usage already has an unclassified charge", in.RequestID)
	}
	toolBillingJSON, err := json.Marshal(in.ToolBilling)
	if err != nil {
		return false, err
	}
	now := time.Now().UTC()
	updates := map[string]any{
		"original_cost_usd":       in.ToolOriginalCostUSD,
		"original_cost_usd_cents": in.ToolSuccessfulCalls,
		"cost_usd":                in.ToolCostUSD,
		"cost_usd_cents":          in.ToolSuccessfulCalls,
		"billing_breakdown":       toolBillingJSON,
		"tool_successful_calls":   in.ToolSuccessfulCalls,
		"tool_original_cost_usd":  in.ToolOriginalCostUSD,
		"tool_cost_usd":           in.ToolCostUSD,
		"tool_cost_usd_cents":     in.ToolSuccessfulCalls,
		"tool_billing_breakdown":  toolBillingJSON,
		"tool_billing_status":     "settled",
		"tool_billing_settled_at": now,
	}
	res := tx.Table(table).
		Where("api_key_id = ? AND ts = ? AND request_id = ? AND settled = false AND billing_status = 'waiting_bill' AND tool_billing_status = ?", existing.APIKeyID, existing.Ts, existing.RequestID, existing.ToolBillingStatus).
		Updates(updates)
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected != 1 {
		return false, fmt.Errorf("settle usage %s: pending tool state changed", in.RequestID)
	}
	return true, nil
}

func sameUsageAmount(a, b string) bool {
	left, leftErr := money.ParseDecimal(a)
	right, rightErr := money.ParseDecimal(b)
	return leftErr == nil && rightErr == nil && left.Cmp(right) == 0
}

func sameJSONValue(a, b []byte) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == 0 && len(b) == 0
	}
	var left, right any
	if json.Unmarshal(a, &left) != nil || json.Unmarshal(b, &right) != nil {
		return false
	}
	leftJSON, _ := json.Marshal(left)
	rightJSON, _ := json.Marshal(right)
	return string(leftJSON) == string(rightJSON)
}

func claimUsageSettlement(tx *gorm.DB, in *biz.GatewayReportInput) (bool, error) {
	// Fence every settlement transaction at the database boundary. Migration
	// The canonical schema installs a trigger that rejects ingesters which do not declare
	// this protocol before inserting a usage row. This prevents an old pod in a
	// rolling deployment from bypassing the global settlement ledger and from
	// publishing legacy rounded Redis spend after the exact writer is live.
	if err := tx.Exec(`SELECT set_config('app.billing_settlement_version', '2', true)`).Error; err != nil {
		return false, fmt.Errorf("declare usage settlement protocol: %w", err)
	}
	res := tx.Exec(`
		INSERT INTO usage_settlement_keys (api_key_id, request_id, usage_ts)
		VALUES (?, CAST(? AS uuid), ?)
		ON CONFLICT (api_key_id, request_id) DO NOTHING`,
		in.APIKeyID, in.RequestID, in.Ts)
	if res.Error != nil {
		return false, fmt.Errorf("claim usage settlement %s: %w", in.RequestID, res.Error)
	}
	return res.RowsAffected == 1, nil
}

func requireExistingRequestSettled(tx *gorm.DB, table string, in *biz.GatewayReportInput) error {
	var state struct {
		RowCount   int64
		AllSettled bool
	}
	err := tx.Table(table).
		Select("COUNT(*) AS row_count, COALESCE(BOOL_AND(settled), false) AS all_settled").
		Where("api_key_id = ? AND request_id = ?", in.APIKeyID, in.RequestID).
		Scan(&state).Error
	if err != nil {
		return err
	}
	if state.RowCount == 0 {
		return fmt.Errorf("settle usage %s: settlement key has no usage record", in.RequestID)
	}
	if !state.AllSettled {
		return fmt.Errorf("settle usage %s: duplicate usage request is not fully settled", in.RequestID)
	}
	return nil
}

func requireExistingRequestRecorded(tx *gorm.DB, table string, in *biz.GatewayReportInput) error {
	var count int64
	if err := tx.Table(table).Where("api_key_id = ? AND request_id = ? AND upstream_request_id = ?", in.APIKeyID, in.RequestID, in.UpstreamRequestID).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("settle usage %s: settlement key does not match one pending usage record", in.RequestID)
	}
	return nil
}

func requireExistingUsageSettled(tx *gorm.DB, table string, in *biz.GatewayReportInput) error {
	var rec struct {
		Settled bool
	}
	err := tx.Table(table).
		Select("settled").
		Where("api_key_id = ? AND ts = ? AND request_id = ?", in.APIKeyID, in.Ts, in.RequestID).
		Take(&rec).Error
	if err != nil {
		return err
	}
	if !rec.Settled {
		return fmt.Errorf("settle usage %s: duplicate usage record is not settled", in.RequestID)
	}
	return nil
}

func markUsageSettled(tx *gorm.DB, table string, in *biz.GatewayReportInput) error {
	res := tx.Table(table).
		Where("api_key_id = ? AND ts = ? AND request_id = ?", in.APIKeyID, in.Ts, in.RequestID).
		Update("settled", true)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("settle usage %s: usage record not found", in.RequestID)
	}
	return nil
}

// usageRecordUser keeps project-key usage unattributed: a zero user becomes
// SQL NULL instead of a sentinel 0 row.
func usageRecordUser(userID int64) *int64 {
	if userID <= 0 {
		return nil
	}
	return &userID
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func usageRecordFromReport(in *biz.GatewayReportInput) (*UsageRecord, error) {
	costUSD, err := canonicalUsageAmount(exactUsageCost(in))
	if err != nil {
		return nil, fmt.Errorf("invalid usage cost: %w", err)
	}
	rec := &UsageRecord{
		RequestID:            in.RequestID,
		LyraExecutionID:      optionalString(in.LyraExecutionID),
		LyraParentRequestID:  optionalString(in.LyraParentRequestID),
		IsStream:             in.IsStream,
		APIKeyID:             in.APIKeyID,
		UserID:               usageRecordUser(in.UserID),
		Model:                in.Model,
		Family:               in.Family,
		Vendor:               in.Vendor,
		FirstTokenMs:         in.FirstTokenMs,
		DurationMs:           in.DurationMs,
		InputTokens:          in.InputTokens,
		OutputTokens:         in.OutputTokens,
		CachedTokens:         in.CachedTokens,
		ReasoningTokens:      in.ReasoningTokens,
		CacheWrite5mTokens:   in.CacheWrite5mTokens,
		CacheWrite1hTokens:   in.CacheWrite1hTokens,
		CacheWriteTokens:     in.CacheWriteTokens,
		CacheWrite30mTokens:  in.CacheWrite30mTokens,
		CacheWrite12hTokens:  in.CacheWrite12hTokens,
		ProviderUsage:        append([]byte(nil), in.ProviderUsage...),
		ToolFacts:            append([]byte(nil), in.ToolFacts...),
		ToolPricingSnapshot:  append([]byte(nil), in.ToolPricingSnapshot...),
		ToolSuccessfulCalls:  in.ToolSuccessfulCalls,
		ToolCostUSD:          "0",
		ToolBillingStatus:    "not_applicable",
		OriginalCostUsdCents: in.OriginalCostUsdCents,
		CostUsdCents:         in.CostUsdCents,
		CostUSD:              costUSD,
		IsFallback:           in.IsFallback,
		OK:                   in.OK,
		Ts:                   in.Ts,
	}
	if in.ToolBillingStatus == "settled" && in.ToolSuccessfulCalls > 0 {
		toolOriginalUSD, err := canonicalUsageAmount(in.ToolOriginalCostUSD)
		if err != nil {
			return nil, fmt.Errorf("invalid original tool cost: %w", err)
		}
		toolCostUSD, err := canonicalUsageAmount(in.ToolCostUSD)
		if err != nil {
			return nil, fmt.Errorf("invalid tool cost: %w", err)
		}
		settledAt := time.Now().UTC()
		rec.ToolOriginalCostUSD = &toolOriginalUSD
		rec.ToolCostUSD = toolCostUSD
		rec.ToolCostUsdCents = in.ToolSuccessfulCalls
		rec.ToolBillingStatus = "settled"
		rec.ToolBillingSettledAt = &settledAt
		if in.ToolBilling == nil {
			return nil, fmt.Errorf("settled tool billing snapshot is required")
		}
		toolBillingJSON, err := json.Marshal(in.ToolBilling)
		if err != nil {
			return nil, err
		}
		rec.ToolBillingBreakdown = toolBillingJSON
	} else if in.ReportSchemaVersion >= 3 && in.ToolBillingStatus == "waiting_bill" && in.ToolSuccessfulCalls > 0 {
		if len(in.ToolPricingSnapshot) == 0 {
			return nil, fmt.Errorf("pending tool pricing snapshot is required")
		}
		rec.ToolBillingStatus = "waiting_bill"
	}
	if in.ReportSchemaVersion >= 2 {
		schemaVersion := in.ReportSchemaVersion
		resourceStatus := in.ResourceStatus
		deliveryStatus := in.DeliveryStatus
		rec.UsageReportSchemaVersion = &schemaVersion
		rec.ResourceStatus = &resourceStatus
		rec.DeliveryStatus = &deliveryStatus
	}
	if in.UnpriceableReason == biz.SupplyUpstreamRequestIDUntrusted {
		// Legacy envelopes still retain the actual execution outcome while the
		// missing provider identity keeps the reserved charges unconfirmed.
		resourceStatus, deliveryStatus := in.ResourceStatus, in.DeliveryStatus
		rec.ResourceStatus, rec.DeliveryStatus = &resourceStatus, &deliveryStatus
	}
	if in.OK && usageAmountIsExplicit(in) {
		rec.BillingStatus = "settled"
		rec.Settled = true
	} else if in.OK {
		rec.BillingStatus = "unavailable"
		reason := "retail_price_unconfigured"
		rec.BillingFailureReason = &reason
	} else {
		rec.BillingStatus = "not_applicable"
	}
	if in.RetailPriceUnavailable && !(in.ToolBillingStatus == "settled" && in.ToolSuccessfulCalls > 0) {
		rec.BillingStatus = "unavailable"
		rec.Settled = false
		reason := "retail_price_unconfigured"
		rec.BillingFailureReason = &reason
	}
	if in.SupplyReservationID != "" {
		rec.BillingStatus = "settled"
		rec.Settled = true
		if in.DeliveryStatus == "unknown" {
			rec.BillingStatus = "unavailable"
			rec.Settled = false
			reason := "supply_outcome_unconfirmed"
			rec.BillingFailureReason = &reason
		}
	}

	if in.OriginalCostUSD != "" {
		originalUSD, err := canonicalUsageAmount(in.OriginalCostUSD)
		if err != nil {
			return nil, fmt.Errorf("invalid original usage cost: %w", err)
		}
		rec.OriginalCostUSD = &originalUSD
	} else if in.OriginalCostUsdCents != nil {
		v := centsDecimal(*in.OriginalCostUsdCents)
		rec.OriginalCostUSD = &v
	}
	if in.ClientIP != "" {
		rec.ClientIP = &in.ClientIP
	}
	if in.RequestPath != "" {
		rec.RequestPath = &in.RequestPath
	}
	if in.RouteTrace != nil {
		routeTraceJSON, err := json.Marshal(in.RouteTrace)
		if err != nil {
			return nil, err
		}
		rec.RouteTrace = routeTraceJSON
	}
	if in.Billing != nil {
		billingJSON, err := json.Marshal(in.Billing)
		if err != nil {
			return nil, err
		}
		rec.BillingBreakdown = billingJSON
	}
	if in.UpstreamRequestID != "" {
		rec.UpstreamRequestID = &in.UpstreamRequestID
	}
	if in.ResponseModel != "" {
		rec.ResponseModel = &in.ResponseModel
	}
	if in.ErrorCode != "" {
		rec.ErrorCode = &in.ErrorCode
	}
	return rec, nil
}

func canonicalUsageAmount(raw string) (string, error) {
	amount, err := money.ParseDecimal(raw)
	if err != nil {
		return "", err
	}
	if amount.Sign() < 0 {
		return "", fmt.Errorf("amount must be non-negative")
	}
	if !amount.FitsNumeric(38, 18) {
		return "", fmt.Errorf("amount exceeds numeric(38,18)")
	}
	return amount.String(), nil
}

func exactUsageCost(in *biz.GatewayReportInput) string {
	if in.CostUSD != "" {
		return in.CostUSD
	}
	return centsDecimal(in.CostUsdCents)
}

func usageAmountIsExplicit(in *biz.GatewayReportInput) bool {
	return in.SupplyReservationID != "" || in.CostUSD != "" || in.OriginalCostUSD != "" || in.CostUsdCents != 0 || in.OriginalCostUsdCents != nil
}

func centsDecimal(cents int64) string {
	if cents == 0 {
		return "0"
	}
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}
