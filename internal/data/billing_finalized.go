package data

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type billingFinalizationRepo struct {
	data *Data
	log  *log.Helper
}

type billingUsageRow struct {
	TargetKind          string          `gorm:"column:target_kind"`
	UsageTable          string          `gorm:"column:usage_table"`
	RequestID           string          `gorm:"column:request_id"`
	WorkspaceID         int64           `gorm:"column:workspace_id"`
	APIKeyID            int64           `gorm:"column:api_key_id"`
	BillingType         string          `gorm:"column:billing_type"`
	Family              string          `gorm:"column:family"`
	UsageTS             time.Time       `gorm:"column:ts"`
	ReportSchemaVersion int             `gorm:"column:usage_report_schema_version"`
	DiscountSnapshot    json.RawMessage `gorm:"column:billing_discount_snapshot"`
	Settled             bool            `gorm:"column:settled"`
	BillingStatus       string          `gorm:"column:billing_status"`
	BillingSource       *string         `gorm:"column:billing_source"`
	BillingEventID      *string         `gorm:"column:billing_event_id"`
	BillingEventPayload json.RawMessage `gorm:"column:billing_event_payload"`
	ToolFacts           json.RawMessage `gorm:"column:tool_facts"`
	ToolBillingStatus   string          `gorm:"column:tool_billing_status"`
	ToolSuccessfulCalls int64           `gorm:"column:tool_successful_calls"`
	ToolPricingSnapshot json.RawMessage `gorm:"column:tool_pricing_snapshot"`
	ToolOriginalCostUSD string          `gorm:"column:tool_original_cost_usd"`
	ToolCostUSD         string          `gorm:"column:tool_cost_usd"`
}

func NewBillingFinalizationRepo(data *Data, logger log.Logger) biz.BillingFinalizationRepo {
	return &billingFinalizationRepo{data: data, log: log.NewHelper(logger)}
}

func (r *billingFinalizationRepo) LoadBillingContext(ctx context.Context, event biz.BillingFinalizedEvent) (*biz.BillingUsageContext, error) {
	row, err := locateBillingTarget(r.data.primaryDB().WithContext(ctx), event.Billing.RequestID)
	if err != nil {
		return nil, err
	}
	if row.Settled {
		if !sameStoredOfficialBilling(row, event) {
			return nil, permanentBillingError("usage is already settled with a different official bill")
		}
		return &biz.BillingUsageContext{AlreadySettled: true, TargetKind: row.TargetKind}, nil
	}
	if row.BillingStatus == "unavailable" {
		if !sameStoredOfficialBilling(row, event) {
			return nil, permanentBillingError("billing is already unavailable with a different terminal result")
		}
		return &biz.BillingUsageContext{AlreadySettled: true, TargetKind: row.TargetKind}, nil
	}
	if row.BillingStatus != "waiting_bill" {
		return nil, permanentBillingError("usage is not waiting for an official bill")
	}
	var rules []biz.DiscountRule
	if len(row.DiscountSnapshot) > 0 {
		if err := json.Unmarshal(row.DiscountSnapshot, &rules); err != nil {
			return nil, permanentBillingError("stored discount snapshot is invalid")
		}
	}
	return &biz.BillingUsageContext{
		TargetKind: row.TargetKind, Family: row.Family, DiscountSnapshot: rules, APIKeyID: row.APIKeyID, UsageTS: row.UsageTS,
		ReportSchemaVersion: row.ReportSchemaVersion, ToolBillingStatus: row.ToolBillingStatus, ToolSuccessfulCalls: row.ToolSuccessfulCalls,
		ToolPricingSnapshot: row.ToolPricingSnapshot,
		ToolOriginalCostUSD: row.ToolOriginalCostUSD, ToolCostUSD: row.ToolCostUSD,
	}, nil
}

func (r *billingFinalizationRepo) MarkBillingFinalizationFailed(ctx context.Context, event biz.BillingFinalizedEvent, reason string) error {
	if len(reason) > 1000 {
		reason = reason[:1000]
	}
	row, err := locateBillingTarget(r.data.primaryDB().WithContext(ctx), event.Billing.RequestID)
	if err != nil {
		if err == biz.ErrBillingFinalizedRequestNotFound {
			return nil
		}
		return err
	}
	db := r.data.primaryDB().WithContext(ctx)
	return db.Table(row.UsageTable).
		Where("workspace_id = ? AND ts = ? AND request_id = ? AND settled = false AND billing_status = ?", row.WorkspaceID, row.UsageTS, row.RequestID, "waiting_bill").
		Updates(map[string]any{
			"billing_source": "mq", "billing_event_id": event.EventID,
			"billing_schema_version": event.SchemaVersion, "billing_event_payload": event.RawPayload,
			"billing_billed_at": event.Billing.BilledAt, "billing_status": "failed",
			"billing_failure_reason": reason,
		}).Error
}

func (r *billingFinalizationRepo) CommitBillingFinalization(ctx context.Context, in *biz.BillingFinalizationInput) (bool, error) {
	originalTotalUSD := in.OriginalTotalUSD
	if originalTotalUSD == "" {
		originalTotalUSD = in.Event.Billing.TotalAmount
	}
	applied := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Serialize both identities because partitioned tables cannot enforce a
		// global unique constraint across personal and enterprise parents.
		for _, key := range []string{"event:" + in.Event.EventID, "request:" + in.Event.Billing.RequestID} {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", key).Error; err != nil {
				return err
			}
		}
		row, err := locateBillingTarget(tx, in.Event.Billing.RequestID)
		if err != nil {
			return err
		}
		if in.TargetKind != "" && row.TargetKind != in.TargetKind {
			return permanentBillingError("billing target changed while settling")
		}
		var usage UsageRecord
		if err := tx.Table(row.UsageTable).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("workspace_id = ? AND ts = ? AND request_id = ?", row.WorkspaceID, row.UsageTS, row.RequestID).
			Take(&usage).Error; err != nil {
			return err
		}
		if usage.Settled {
			locked := billingUsageRow{Settled: usage.Settled, BillingSource: usage.BillingSource, BillingEventID: usage.BillingEventID, BillingEventPayload: usage.BillingEventPayload}
			if !sameStoredOfficialBilling(&locked, in.Event) {
				return permanentBillingError("usage is already settled with a different official bill")
			}
			return nil
		}
		if usage.BillingStatus != "waiting_bill" {
			return permanentBillingError("usage is not waiting for an official bill")
		}
		if used, err := billingEventIDInUse(tx, in.Event.EventID, in.Event.Billing.RequestID); err != nil {
			return err
		} else if used {
			return permanentBillingError("eventId is already bound to another requestId")
		}
		newChargeUSD := in.NewChargeUSD
		if newChargeUSD == "" {
			newChargeUSD = in.ModelDiscountedTotalUSD
		}
		if newChargeUSD == "" {
			newChargeUSD = in.DiscountedTotalUSD
		}
		cost, err := decimal.NewFromString(newChargeUSD)
		if err != nil {
			return permanentBillingError("discounted amount is invalid")
		}
		cents := decimalCents(in.DiscountedTotalUSD)
		charge := &biz.GatewayReportInput{RequestID: row.RequestID, WorkspaceID: row.WorkspaceID, APIKeyID: row.APIKeyID, BillingType: row.BillingType, CostUSD: newChargeUSD, CostUsdCents: decimalCents(newChargeUSD)}
		if !cost.IsZero() {
			if err := settleUsageCharge(tx, charge); err != nil {
				return err
			}
			if row.BillingType == "credit_balance" {
				if err := enqueueWalletAdmissionSync(tx, in.AdmissionEventID, row.WorkspaceID); err != nil {
					return err
				}
			}
		}
		now := time.Now().UTC()
		updates := map[string]any{
			"response_model":               in.Event.Billing.ModelCode,
			"input_tokens":                 in.TokenUsage.InputTokens,
			"output_tokens":                in.TokenUsage.OutputTokens,
			"cached_tokens":                in.TokenUsage.CachedTokens,
			"reasoning_tokens":             in.TokenUsage.ReasoningTokens,
			"cache_write_5m_tokens":        in.TokenUsage.CacheWrite5mTokens,
			"cache_write_1h_tokens":        in.TokenUsage.CacheWrite1hTokens,
			"original_cost_usd":            originalTotalUSD,
			"cost_usd":                     in.DiscountedTotalUSD,
			"original_cost_usd_cents":      decimalCents(originalTotalUSD),
			"cost_usd_cents":               cents,
			"billing_breakdown":            in.BillingBreakdown,
			"billing_source":               "mq",
			"billing_event_id":             in.Event.EventID,
			"billing_schema_version":       in.Event.SchemaVersion,
			"billing_event_payload":        in.Event.RawPayload,
			"billing_discount_off_percent": in.DiscountOffPercent,
			"billing_billed_at":            in.Event.Billing.BilledAt,
			"billing_settled_at":           now,
			"billing_failure_reason":       nil,
			"billing_status":               "settled",
			"settled":                      true,
		}
		if in.SettlePendingTool {
			if usage.ToolBillingStatus != "waiting_bill" {
				return permanentBillingError("pending tool billing state changed while settling")
			}
			updates["tool_successful_calls"] = in.ToolSuccessfulCalls
			updates["tool_original_cost_usd"] = in.ToolOriginalCostUSD
			updates["tool_cost_usd"] = in.ToolCostUSD
			updates["tool_cost_usd_cents"] = decimalCents(in.ToolCostUSD)
			updates["tool_billing_breakdown"] = in.ToolBillingBreakdown
			updates["tool_billing_status"] = "settled"
			updates["tool_billing_settled_at"] = now
		}
		res := tx.Table(row.UsageTable).Where("workspace_id = ? AND ts = ? AND request_id = ? AND settled = false", row.WorkspaceID, row.UsageTS, row.RequestID).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("usage row changed during official settlement")
		}
		applied = true
		return nil
	})
	return applied, err
}

func (r *billingFinalizationRepo) CommitBillingUnavailable(ctx context.Context, in *biz.BillingUnavailableInput) (bool, error) {
	event := in.Event
	applied := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, key := range []string{"event:" + event.EventID, "request:" + event.Billing.RequestID} {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", key).Error; err != nil {
				return err
			}
		}
		row, err := locateBillingTarget(tx, event.Billing.RequestID)
		if err != nil {
			return err
		}
		if in.TargetKind != "" && row.TargetKind != in.TargetKind {
			return permanentBillingError("billing target changed while recording unavailable result")
		}
		if row.Settled || row.BillingStatus == "unavailable" {
			if !sameStoredOfficialBilling(row, event) {
				return permanentBillingError("billing already has a different terminal result")
			}
			return nil
		}
		if row.BillingStatus != "waiting_bill" {
			return permanentBillingError("billing target is not waiting for an official result")
		}
		if used, err := billingEventIDInUse(tx, event.EventID, event.Billing.RequestID); err != nil {
			return err
		} else if used {
			return permanentBillingError("eventId is already bound to another requestId")
		}
		updates := map[string]any{
			"billing_source": "mq", "billing_event_id": event.EventID,
			"billing_schema_version": event.SchemaVersion, "billing_event_payload": event.RawPayload,
			"billing_billed_at": event.Billing.BilledAt, "billing_status": "unavailable",
			"billing_failure_reason": "APIGO reported settlement outcome UNAVAILABLE",
		}
		if in.SettlePendingTool {
			if row.ToolBillingStatus != "waiting_bill" {
				return permanentBillingError("pending tool billing state changed while recording unavailable result")
			}
			cost, err := decimal.NewFromString(in.NewChargeUSD)
			if err != nil || !cost.IsPositive() {
				return permanentBillingError("pending tool charge is invalid")
			}
			charge := &biz.GatewayReportInput{RequestID: row.RequestID, WorkspaceID: row.WorkspaceID, APIKeyID: row.APIKeyID, BillingType: row.BillingType, CostUSD: in.NewChargeUSD, CostUsdCents: decimalCents(in.NewChargeUSD)}
			if err := settleUsageCharge(tx, charge); err != nil {
				return err
			}
			if row.BillingType == "credit_balance" {
				if err := enqueueWalletAdmissionSync(tx, in.AdmissionEventID, row.WorkspaceID); err != nil {
					return err
				}
			}
			now := time.Now().UTC()
			updates["original_cost_usd"] = in.ToolOriginalCostUSD
			updates["cost_usd"] = in.ToolCostUSD
			updates["original_cost_usd_cents"] = decimalCents(in.ToolOriginalCostUSD)
			updates["cost_usd_cents"] = decimalCents(in.ToolCostUSD)
			updates["billing_breakdown"] = in.BillingBreakdown
			updates["billing_settled_at"] = now
			updates["settled"] = true
			updates["tool_successful_calls"] = in.ToolSuccessfulCalls
			updates["tool_original_cost_usd"] = in.ToolOriginalCostUSD
			updates["tool_cost_usd"] = in.ToolCostUSD
			updates["tool_cost_usd_cents"] = decimalCents(in.ToolCostUSD)
			updates["tool_billing_breakdown"] = in.ToolBillingBreakdown
			updates["tool_billing_status"] = "settled"
			updates["tool_billing_settled_at"] = now
		}
		res := tx.Table(row.UsageTable).
			Where("workspace_id = ? AND ts = ? AND request_id = ? AND settled = false AND billing_status = 'waiting_bill'", row.WorkspaceID, row.UsageTS, row.RequestID).
			Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("billing target changed while recording unavailable result")
		}
		applied = true
		return nil
	})
	return applied, err
}

func locateBillingUsage(db *gorm.DB, upstreamRequestID string) (*billingUsageRow, error) {
	row, err := locateBillingTarget(db, upstreamRequestID)
	if err != nil {
		return nil, err
	}
	if row.TargetKind != biz.BillingFinalizedTargetUsage {
		return nil, biz.ErrBillingFinalizedRequestNotFound
	}
	return row, nil
}

func locateBillingTarget(db *gorm.DB, upstreamRequestID string) (*billingUsageRow, error) {
	var rows []billingUsageRow
	err := db.Raw(`
			SELECT 'usage' AS target_kind, 'personal_usage_records' AS usage_table, ur.request_id::text AS request_id, ur.workspace_id, ur.api_key_id, ur.billing_type::text AS billing_type, ur.family::text AS family, ur.ts, ur.usage_report_schema_version,
			       ur.billing_discount_snapshot, ur.settled, ur.billing_status, ur.billing_source, ur.billing_event_id, ur.billing_event_payload, ur.tool_facts,
			       ur.tool_billing_status, ur.tool_successful_calls, ur.tool_pricing_snapshot, ur.tool_original_cost_usd::text, ur.tool_cost_usd::text
			FROM personal_usage_records ur WHERE ur.upstream_request_id = ?
			UNION ALL
			SELECT 'usage' AS target_kind, 'enterprise_usage_records' AS usage_table, ur.request_id::text AS request_id, ur.workspace_id, ur.api_key_id, ur.billing_type::text AS billing_type, ur.family::text AS family, ur.ts, ur.usage_report_schema_version,
			       ur.billing_discount_snapshot, ur.settled, ur.billing_status, ur.billing_source, ur.billing_event_id, ur.billing_event_payload, ur.tool_facts,
			       ur.tool_billing_status, ur.tool_successful_calls, ur.tool_pricing_snapshot, ur.tool_original_cost_usd::text, ur.tool_cost_usd::text
			FROM enterprise_usage_records ur WHERE ur.upstream_request_id = ?
			LIMIT 2`, upstreamRequestID, upstreamRequestID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, biz.ErrBillingFinalizedRequestNotFound
	}
	if len(rows) != 1 {
		return nil, permanentBillingError("billing.requestId matches multiple usage records")
	}
	return &rows[0], nil
}

func billingEventIDInUse(db *gorm.DB, eventID, upstreamRequestID string) (bool, error) {
	var count int64
	err := db.Raw(`
		SELECT COUNT(*) FROM (
			SELECT 1 FROM personal_usage_records WHERE billing_event_id = ? AND upstream_request_id <> ?
			UNION ALL
				SELECT 1 FROM enterprise_usage_records WHERE billing_event_id = ? AND upstream_request_id <> ?
			) AS used`, eventID, upstreamRequestID, eventID, upstreamRequestID).Scan(&count).Error
	return count > 0, err
}

func sameStoredOfficialBilling(row *billingUsageRow, event biz.BillingFinalizedEvent) bool {
	if row.BillingSource == nil || *row.BillingSource != "mq" || row.BillingEventID == nil || *row.BillingEventID != event.EventID || len(row.BillingEventPayload) == 0 {
		return false
	}
	var existing biz.BillingFinalizedEvent
	if json.Unmarshal(row.BillingEventPayload, &existing) != nil {
		return false
	}
	a, _ := json.Marshal(existing.Billing)
	b, _ := json.Marshal(event.Billing)
	return bytes.Equal(a, b)
}

func permanentBillingError(message string) error {
	return fmt.Errorf("%w: %s", biz.ErrBillingFinalizedPermanent, message)
}

func decimalCents(raw string) int64 {
	d, err := decimal.NewFromString(raw)
	if err != nil || d.IsZero() {
		return 0
	}
	return d.Mul(decimal.NewFromInt(100)).Ceil().IntPart()
}
