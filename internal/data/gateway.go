package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const maxUsageOutboxAttempts = 10

// onConflictDoNothing returns the ON CONFLICT DO NOTHING clause for idempotent
// inserts (used by Usage settlement).
func onConflictDoNothing() clause.Expression {
	return clause.OnConflict{DoNothing: true}
}

type gatewayRepo struct {
	data *Data
	log  *log.Helper
}

// NewGatewayRepo builds the gateway usage-outbox repository.
func NewGatewayRepo(data *Data, logger log.Logger) biz.GatewayRepo {
	return &gatewayRepo{data: data, log: log.NewHelper(logger)}
}

func (r *gatewayRepo) EnqueueUsage(ctx context.Context, event *biz.OutboxEvent) error {
	itemErrs, err := r.EnqueueUsageBatch(ctx, []*biz.OutboxEvent{event})
	if err != nil {
		return err
	}
	return itemErrs[0]
}

type usageOutboxBatchGroup struct {
	table   string
	day     time.Time
	indexes []int
}

// EnqueueUsageBatch locks each table/day range once and writes every valid
// usage fact with one multi-row INSERT in one transaction. Retention failures
// are returned per item; infrastructure failures roll back the valid subset.
func (r *gatewayRepo) EnqueueUsageBatch(ctx context.Context, events []*biz.OutboxEvent) ([]error, error) {
	itemErrs := make([]error, len(events))
	models := make([]EventOutbox, len(events))
	groupsByKey := make(map[string]*usageOutboxBatchGroup)
	now := time.Now().UTC()
	for i, event := range events {
		if event == nil {
			itemErrs[i] = fmt.Errorf("usage event is required")
			continue
		}
		table, err := usageTableForType(event.WorkspaceType)
		if err != nil {
			itemErrs[i] = err
			continue
		}
		if event.UsageTs.IsZero() {
			itemErrs[i] = fmt.Errorf("usage timestamp is required")
			continue
		}
		day := utcDay(event.UsageTs)
		key := table + ":" + day.Format("20060102")
		group := groupsByKey[key]
		if group == nil {
			group = &usageOutboxBatchGroup{table: table, day: day}
			groupsByKey[key] = group
		}
		group.indexes = append(group.indexes, i)
		models[i] = EventOutbox{
			ID: event.ID, Aggregate: event.Aggregate, AggregateID: event.AggregateID,
			Event: event.Event, Payload: []byte(event.Payload),
			NextAttemptAt: event.NextAttemptAt, CreatedAt: now,
		}
	}

	keys := make([]string, 0, len(groupsByKey))
	for key := range groupsByKey {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return itemErrs, nil
	}

	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, key := range keys {
			group := groupsByKey[key]
			if err := acquireUsageRangeLocks(tx, group.table, group.day, group.day.AddDate(0, 0, 1)); err != nil {
				return err
			}
		}
		for _, key := range keys {
			group := groupsByKey[key]
			if err := validateUsageRangeAvailable(tx, group.table, group.day, group.day.AddDate(0, 0, 1), now); err != nil {
				if !errors.Is(err, biz.ErrUsageOutsideRetention) {
					return err
				}
				for _, index := range group.indexes {
					itemErrs[index] = biz.ErrUsageOutsideRetention
				}
			}
		}

		valid := make([]EventOutbox, 0, len(events))
		for i := range models {
			if itemErrs[i] == nil {
				valid = append(valid, models[i])
			}
		}
		if len(valid) == 0 {
			return nil
		}
		return tx.CreateInBatches(&valid, len(valid)).Error
	})
	return itemErrs, err
}

// --- usage_ingester ---------------------------------------------------------

type usageIngestRepo struct {
	data  *Data
	cache *APIKeyCacheWriter
	log   *log.Helper
}

// NewUsageIngestRepo builds the ingester repository.
func NewUsageIngestRepo(data *Data, cache *APIKeyCacheWriter, logger log.Logger) biz.UsageIngestRepo {
	return &usageIngestRepo{data: data, cache: cache, log: log.NewHelper(logger)}
}

// IngestBatch records Gateway request facts. Managed-tool charges settle here
// independently; successful LLM rows remain waiting until billing.finalized.
// Failed rows become terminal zero-cost facts.
func (r *usageIngestRepo) IngestBatch(ctx context.Context, limit int, validate biz.UsageOutboxValidator) (int, error) {
	if validate == nil {
		return 0, fmt.Errorf("usage outbox validator is required")
	}
	processed := 0
	// Collect affected day buckets to refresh after commit.
	type spendHit struct {
		workspaceID int64
		apikeyID    int64
		table       string
		ts          time.Time
	}
	var spendHits []spendHit
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []EventOutbox
		if err := tx.Raw(`
			SELECT * FROM event_outbox
			WHERE processed_at IS NULL AND failed_at IS NULL
			  AND aggregate = 'usage' AND next_attempt_at <= now()
			ORDER BY id
			LIMIT ?
			FOR UPDATE SKIP LOCKED`, limit).Scan(&rows).Error; err != nil {
			return err
		}
		now := time.Now()
		for i := range rows {
			var in biz.GatewayReportInput
			if err := json.Unmarshal(rows[i].Payload, &in); err != nil {
				r.log.Warnw("msg", "reject malformed usage outbox row", "id", rows[i].ID, "err", err)
				if err := deferInvalidUsageOutbox(tx, &rows[i], now); err != nil {
					return err
				}
				continue
			}
			if err := validate(rows[i].Event, &in); err != nil {
				r.log.Warnw("msg", "reject invalid usage outbox row", "id", rows[i].ID, "err", err)
				if err := deferInvalidUsageOutbox(tx, &rows[i], now); err != nil {
					return err
				}
				continue
			}
			if _, err := usageRecordFromReport(&in); err != nil {
				r.log.Warnw("msg", "reject unpersistable usage outbox row", "id", rows[i].ID, "err", err)
				if err := deferInvalidUsageOutbox(tx, &rows[i], now); err != nil {
					return err
				}
				continue
			}
			savepoint := fmt.Sprintf("usage_outbox_%d", i)
			if err := tx.SavePoint(savepoint).Error; err != nil {
				return err
			}
			var rowErr error
			if in.SupplyReservationID != "" {
				rowErr = settleSupplyUsageCost(tx, &in)
			}
			var settlementApplied bool
			var usageTable string
			if rowErr == nil {
				settlementApplied, usageTable, rowErr = settleUsageWithResult(tx, &in)
			}
			if rowErr == nil && settlementApplied && in.SupplyReservationID == "" && exactUsageCost(&in) != "0" && in.BillingType == "credit_balance" {
				rowErr = enqueueWalletAdmissionSync(tx, idcodec.New(), in.WorkspaceID)
			}
			if rowErr == nil {
				rowErr = tx.Model(&EventOutbox{}).Where("id = ?", rows[i].ID).Update("processed_at", now).Error
			}
			if rowErr != nil {
				if rollbackErr := tx.RollbackTo(savepoint).Error; rollbackErr != nil {
					return errors.Join(rowErr, rollbackErr)
				}
				r.log.Warnw("msg", "defer failed usage settlement", "id", rows[i].ID, "err", rowErr)
				if err := deferUsageOutbox(tx, &rows[i], now, "usage settlement failed"); err != nil {
					return err
				}
				continue
			}
			// Only refresh Redis when the settlement actually charged.
			if settlementApplied && exactUsageCost(&in) != "0" && in.APIKeyID > 0 {
				ts := in.Ts
				if ts.IsZero() {
					ts = now
				}
				spendHits = append(spendHits, spendHit{
					workspaceID: in.WorkspaceID, apikeyID: in.APIKeyID, table: usageTable, ts: ts,
				})
			}
			processed++
		}
		return nil
	})
	if err == nil && r.cache != nil && r.cache.cache != nil {
		seen := make(map[string]struct{}, len(spendHits))
		for _, s := range spendHits {
			_, timezones, timezoneErr := r.cache.currentSpendTimezones(ctx, s.apikeyID)
			if timezoneErr != nil {
				r.log.Warnw("msg", "load current apikey spend timezone failed", "err", timezoneErr, "apikey_id", s.apikeyID)
				continue
			}
			for _, timezone := range timezones {
				localStart, localEnd, boundsErr := workspaceDayBounds(s.ts, timezone)
				if boundsErr != nil {
					r.log.Warnw("msg", "resolve apikey spend day failed", "err", boundsErr, "apikey_id", s.apikeyID)
					continue
				}
				key := fmt.Sprintf("%s:%d:%s:%s", s.table, s.apikeyID, timezone, localStart.Format("2006-01-02"))
				if _, ok := seen[key]; ok {
					continue
				}
				seen[key] = struct{}{}
				cents, queryErr := r.settledSpendCents(ctx, s.table, s.workspaceID, s.apikeyID, localStart, localEnd)
				if queryErr != nil {
					r.log.Warnw("msg", "refresh exact apikey spend failed", "err", queryErr, "apikey_id", s.apikeyID)
					continue
				}
				r.cache.SetSpendCentsAtLeast(ctx, s.apikeyID, cents, localStart, timezone)
			}

			utcStart := utcDay(s.ts)
			utcCents, queryErr := r.settledSpendCents(ctx, s.table, s.workspaceID, s.apikeyID, utcStart, utcStart.AddDate(0, 0, 1))
			if queryErr != nil {
				r.log.Warnw("msg", "refresh legacy UTC apikey spend failed", "err", queryErr, "apikey_id", s.apikeyID)
				continue
			}
			_ = r.cache.cache.SetSpendCentsAtLeast(ctx, s.apikeyID, utcCents, utcStart)
		}
	}
	return processed, err
}

func (r *usageIngestRepo) settledSpendCents(ctx context.Context, table string, workspaceID, apikeyID int64, start, end time.Time) (int64, error) {
	if table != "personal_usage_records" && table != "enterprise_usage_records" {
		return 0, fmt.Errorf("invalid usage table")
	}
	var cents int64
	query := fmt.Sprintf(`
		SELECT LEAST(TRUNC(COALESCE(SUM(cost_usd), 0) * 100), 9223372036854775807)::bigint
		FROM %s
		WHERE workspace_id = ? AND api_key_id = ? AND ts >= ? AND ts < ? AND ok
		  AND (settled OR tool_billing_status = 'settled')`, table)
	if err := r.data.primaryDB().WithContext(ctx).
		Raw(query, workspaceID, apikeyID, start, end).
		Scan(&cents).Error; err != nil {
		return 0, err
	}
	return cents, nil
}

func workspaceDayBounds(ts time.Time, timezone string) (time.Time, time.Time, error) {
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return time.Time{}, time.Time{}, err
	}
	local := ts.In(loc)
	year, month, day := local.Date()
	start := time.Date(year, month, day, 0, 0, 0, 0, loc)
	return start.UTC(), start.AddDate(0, 0, 1).UTC(), nil
}

func deferInvalidUsageOutbox(tx *gorm.DB, row *EventOutbox, now time.Time) error {
	return deferUsageOutbox(tx, row, now, "invalid usage settlement payload")
}

func deferUsageOutbox(tx *gorm.DB, row *EventOutbox, now time.Time, failure string) error {
	nextAttempt := row.Attempt + 1
	if nextAttempt >= maxUsageOutboxAttempts {
		return tx.Exec(`
			UPDATE event_outbox
			SET attempt = ?, failed_at = ?, last_error = ?
			WHERE id = ?`,
			nextAttempt, now, failure, row.ID).Error
	}
	backoff := time.Second << min(nextAttempt-1, 8)
	return tx.Exec(`
		UPDATE event_outbox
		SET attempt = ?, next_attempt_at = ?, last_error = ?
		WHERE id = ?`,
		nextAttempt, now.Add(backoff), failure, row.ID).Error
}

func settleUsageWithResult(tx *gorm.DB, in *biz.GatewayReportInput) (bool, string, error) {
	rec, err := usageRecordFromReport(in)
	if err != nil {
		return false, "", err
	}
	table, err := usageTableForWorkspace(tx, in.WorkspaceID)
	if err != nil {
		return false, "", err
	}
	claimed, err := claimUsageSettlement(tx, in)
	if err != nil {
		return false, "", err
	}
	if !claimed {
		if in.SupplyReservationID != "" && rec.Settled {
			result := tx.Table(table).Where("workspace_id = ? AND request_id = ? AND settled = false AND billing_failure_reason = ?", in.WorkspaceID, in.RequestID, "supply_outcome_unconfirmed").Updates(map[string]any{
				"settled": true, "billing_status": "settled", "billing_failure_reason": nil,
				"cost_usd": rec.CostUSD, "cost_usd_cents": rec.CostUsdCents,
				"original_cost_usd": rec.OriginalCostUSD, "original_cost_usd_cents": rec.OriginalCostUsdCents,
			})
			if result.Error != nil {
				return false, table, result.Error
			}
			if result.RowsAffected > 0 {
				return true, table, nil
			}
		}
		// Financial idempotency is global to the workspace/request pair and
		// intentionally independent of the caller-supplied usage timestamp.
		if in.ReportSchemaVersion >= 3 {
			return false, table, requireExistingRequestRecorded(tx, table, in)
		}
		if in.OK {
			applied, err := settleExistingPendingToolCharge(tx, table, in)
			return applied, table, err
		}
		return false, table, requireExistingRequestSettled(tx, table, in)
	}
	// Idempotent insert: the (workspace_id, ts, request_id) PK dedupes replays.
	insert := tx.Table(table).Clauses(onConflictDoNothing())
	if in.MemberID == 0 && in.UserID == 0 {
		insert = insert.Omit("MemberID", "UserID")
	}
	res := insert.Create(rec)
	if res.Error != nil {
		return false, "", res.Error
	}
	if res.RowsAffected == 0 {
		// A duplicate is safe to acknowledge only when the existing row reached
		// its terminal state. Never silently process an outbox row over an
		// incomplete record left by an old writer or manual recovery.
		if in.ReportSchemaVersion >= 3 && in.ToolBillingStatus == "waiting_bill" {
			return false, table, requireExistingRequestRecorded(tx, table, in)
		}
		return false, table, requireExistingUsageSettled(tx, table, in)
	}
	if in.ToolBillingStatus == "settled" && exactUsageCost(in) != "0" {
		if err := settleUsageCharge(tx, in); err != nil {
			return false, "", err
		}
	}
	if in.SupplyReservationID == "" && !in.OK && in.ToolBillingStatus != "waiting_bill" {
		if err := markUsageSettled(tx, table, in); err != nil {
			return false, "", err
		}
	}
	return true, table, nil
}

func settleExistingPendingToolCharge(tx *gorm.DB, table string, in *biz.GatewayReportInput) (bool, error) {
	var existing UsageRecord
	if err := tx.Table(table).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("workspace_id = ? AND request_id = ? AND upstream_request_id = ?", in.WorkspaceID, in.RequestID, in.UpstreamRequestID).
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
	if err := settleUsageCharge(tx, in); err != nil {
		return false, err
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
		Where("workspace_id = ? AND ts = ? AND request_id = ? AND settled = false AND billing_status = 'waiting_bill' AND tool_billing_status = 'not_applicable'", existing.WorkspaceID, existing.Ts, existing.RequestID).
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
	// 051 installs a trigger that rejects legacy ingesters which do not declare
	// this protocol before inserting a usage row. This prevents an old pod in a
	// rolling deployment from bypassing the global settlement ledger and from
	// publishing legacy rounded Redis spend after the exact writer is live.
	if err := tx.Exec(`SELECT set_config('app.billing_settlement_version', '2', true)`).Error; err != nil {
		return false, fmt.Errorf("declare usage settlement protocol: %w", err)
	}
	res := tx.Exec(`
		INSERT INTO usage_settlement_keys (workspace_id, request_id, usage_ts)
		VALUES (?, CAST(? AS uuid), ?)
		ON CONFLICT (workspace_id, request_id) DO NOTHING`,
		in.WorkspaceID, in.RequestID, in.Ts)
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
		Where("workspace_id = ? AND request_id = ?", in.WorkspaceID, in.RequestID).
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
	if err := tx.Table(table).Where("workspace_id = ? AND request_id = ? AND upstream_request_id = ?", in.WorkspaceID, in.RequestID, in.UpstreamRequestID).Count(&count).Error; err != nil {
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
		Where("workspace_id = ? AND ts = ? AND request_id = ?", in.WorkspaceID, in.Ts, in.RequestID).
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
		Where("workspace_id = ? AND ts = ? AND request_id = ?", in.WorkspaceID, in.Ts, in.RequestID).
		Update("settled", true)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("settle usage %s: usage record not found", in.RequestID)
	}
	return nil
}

func usageRecordFromReport(in *biz.GatewayReportInput) (*UsageRecord, error) {
	costUSD, err := canonicalUsageAmount(exactUsageCost(in))
	if err != nil {
		return nil, fmt.Errorf("invalid usage cost: %w", err)
	}
	rec := &UsageRecord{
		RequestID:            in.RequestID,
		IsStream:             in.IsStream,
		WorkspaceID:          in.WorkspaceID,
		APIKeyID:             in.APIKeyID,
		MemberID:             in.MemberID,
		UserID:               in.UserID,
		Model:                in.Model,
		Family:               in.Family,
		Vendor:               in.Vendor,
		BillingType:          in.BillingType,
		FirstTokenMs:         in.FirstTokenMs,
		DurationMs:           in.DurationMs,
		InputTokens:          in.InputTokens,
		OutputTokens:         in.OutputTokens,
		CachedTokens:         in.CachedTokens,
		ReasoningTokens:      in.ReasoningTokens,
		CacheWrite5mTokens:   in.CacheWrite5mTokens,
		CacheWrite1hTokens:   in.CacheWrite1hTokens,
		ProviderUsage:        append([]byte(nil), in.ProviderUsage...),
		ToolFacts:            append([]byte(nil), in.ToolFacts...),
		ToolPricingSnapshot:  append([]byte(nil), in.ToolPricingSnapshot...),
		ToolSuccessfulCalls:  in.ToolSuccessfulCalls,
		ToolCostUSD:          "0",
		ToolBillingStatus:    "not_applicable",
		OriginalCostUsdCents: in.OriginalCostUsdCents,
		CostUsdCents:         in.CostUsdCents,
		CostUSD:              costUSD,
		CreditsCharged:       in.CreditsCharged,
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
	if in.OK || rec.ToolBillingStatus == "waiting_bill" {
		rec.BillingStatus = "waiting_bill"
	} else {
		rec.BillingStatus = "not_applicable"
	}
	if in.RetailPriceUnavailable {
		rec.BillingStatus = "unavailable"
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

	if len(in.DiscountSnapshot) > 0 {
		discountJSON, err := json.Marshal(in.DiscountSnapshot)
		if err != nil {
			return nil, err
		}
		rec.DiscountSnapshot = discountJSON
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

func settleUsageCharge(tx *gorm.DB, in *biz.GatewayReportInput) error {
	if in.SupplyReservationID != "" {
		return nil
	}
	cost := exactUsageCost(in)
	switch in.BillingType {
	case "credit_balance":
		res := tx.Model(&Wallet{}).Where("workspace_id = ?", in.WorkspaceID).Updates(map[string]any{
			"balance_usd":            gorm.Expr("balance_usd - CAST(? AS numeric)", cost),
			"refundable_balance_usd": gorm.Expr("GREATEST(refundable_balance_usd - CAST(? AS numeric), 0)", cost),
			"balance_usd_cents":      gorm.Expr("LEAST(GREATEST(ROUND((balance_usd - CAST(? AS numeric)) * 100), -9223372036854775808), 9223372036854775807)::bigint", cost),
			"month_spend_usd":        gorm.Expr("month_spend_usd + CAST(? AS numeric)", cost),
			"month_spend_usd_cents":  gorm.Expr("LEAST(ROUND((month_spend_usd + CAST(? AS numeric)) * 100), 9223372036854775807)::bigint", cost),
		})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("settle usage %s: wallet %d not found", in.RequestID, in.WorkspaceID)
		}
		return nil
	case "coding_plan":
		exactCredits, err := exactPlanCredits(in)
		if err != nil {
			return fmt.Errorf("settle usage %s: %w", in.RequestID, err)
		}
		legacyCredits := in.CreditsCharged
		if in.CostUSD != "" || legacyCredits == 0 {
			legacyCredits = in.CostUsdCents
		}
		res := tx.Model(&Subscription{}).Where("workspace_id = ?", in.WorkspaceID).
			UpdateColumns(map[string]any{
				"credits_used_exact": gorm.Expr("credits_used_exact + CAST(? AS numeric)", exactCredits),
				"credits_used":       gorm.Expr("LEAST(credits_used::numeric + ?, 9223372036854775807)::bigint", legacyCredits),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return fmt.Errorf("settle usage %s: subscription %d not found", in.RequestID, in.WorkspaceID)
		}
		return nil
	default:
		return fmt.Errorf("settle usage %s: unsupported billing type %q", in.RequestID, in.BillingType)
	}
}

func exactPlanCredits(in *biz.GatewayReportInput) (string, error) {
	if in == nil {
		return "", fmt.Errorf("usage report is missing")
	}
	if in.CostUSD == "" && in.CreditsCharged > 0 {
		return money.DecimalFromInt64(in.CreditsCharged).String(), nil
	}
	cost, err := money.ParseDecimal(exactUsageCost(in))
	if err != nil {
		return "", fmt.Errorf("invalid exact usage cost: %w", err)
	}
	if cost.Sign() < 0 {
		return "", fmt.Errorf("exact usage cost must be non-negative")
	}
	credits := cost.MulInt64(100) // one plan credit is USD 0.01
	if !credits.FitsNumeric(38, 18) {
		return "", fmt.Errorf("exact plan credits exceed numeric(38,18)")
	}
	return credits.String(), nil
}

func exactUsageCost(in *biz.GatewayReportInput) string {
	if in.CostUSD != "" {
		return in.CostUSD
	}
	return centsDecimal(in.CostUsdCents)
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
