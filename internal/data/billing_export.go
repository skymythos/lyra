package data

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type billingExportRepo struct {
	data *Data
	log  *log.Helper
}

func NewBillingExportRepo(data *Data, logger log.Logger) biz.BillingExportRepo {
	return &billingExportRepo{data: data, log: log.NewHelper(logger)}
}

func (r *billingExportRepo) Create(ctx context.Context, job *biz.BillingExportJob) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		effectiveEnd, transactionNow, err := usageRangeEndAtTransactionTime(tx, job.RangeEnd)
		if err != nil {
			return err
		}
		usageTable, lockStart, err := billingExportUsageTableAndLockStart(tx, job.WorkspaceID, job.RangeStart, transactionNow)
		if err != nil {
			return err
		}
		if err := acquireUsageRangeLocks(tx, usageTable, lockStart, effectiveEnd); err != nil {
			return err
		}
		return tx.Create(fromBillingExportJob(job)).Error
	})
}

func (r *billingExportRepo) Retry(ctx context.Context, workspaceID, userID, exportID int64, retryRequestHash string, locator *biz.BillingExportStorageLocator) (*biz.BillingExportJob, error) {
	var result *biz.BillingExportJob
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var lockRange BillingExportJob
		err := tx.Select("range_start", "range_end").
			Where("id = ? AND workspace_id = ? AND requested_by_user_id = ?", exportID, workspaceID, userID).
			First(&lockRange).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		effectiveEnd, transactionNow, err := usageRangeEndAtTransactionTime(tx, lockRange.RangeEnd)
		if err != nil {
			return err
		}
		usageTable, lockStart, err := billingExportUsageTableAndLockStart(tx, workspaceID, lockRange.RangeStart, transactionNow)
		if err != nil {
			return err
		}
		if err := acquireUsageRangeLocks(tx, usageTable, lockStart, effectiveEnd); err != nil {
			return err
		}
		var row BillingExportJob
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND workspace_id = ? AND requested_by_user_id = ?", exportID, workspaceID, userID).
			First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}

		if retryRequestHash != "" && row.RetryRequestHash != nil && *row.RetryRequestHash == retryRequestHash {
			var convertErr error
			result, convertErr = toBillingExportJob(&row)
			return convertErr
		}
		if row.Status != biz.BillingExportFailed {
			return nil
		}

		now := time.Now().UTC()
		updates := map[string]any{
			"status":             biz.BillingExportQueued,
			"data_as_of":         nil,
			"object_key":         nil,
			"sha256":             nil,
			"size_bytes":         0,
			"request_count":      0,
			"error_reason":       nil,
			"started_at":         nil,
			"ready_at":           nil,
			"retry_request_hash": nullableString(retryRequestHash),
			"queued_at":          now,
			"updated_at":         now,
		}
		if locator != nil {
			storageLocator, marshalErr := json.Marshal(locator)
			if marshalErr != nil {
				return fmt.Errorf("marshal billing export storage locator: %w", marshalErr)
			}
			updates["storage_locator"] = gorm.Expr("?::jsonb", string(storageLocator))
		}
		updated := tx.Model(&BillingExportJob{}).
			Where("id = ? AND status = ?", exportID, biz.BillingExportFailed).
			Updates(updates)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return nil
		}
		if err := tx.Where("id = ?", exportID).First(&row).Error; err != nil {
			return err
		}
		var convertErr error
		result, convertErr = toBillingExportJob(&row)
		return convertErr
	})
	return result, err
}

func (r *billingExportRepo) List(ctx context.Context, workspaceID, userID int64, offset, limit int) ([]*biz.BillingExportJob, int64, error) {
	db := r.data.primaryDB().WithContext(ctx).Model(&BillingExportJob{}).
		Where("workspace_id = ? AND requested_by_user_id = ?", workspaceID, userID)
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []BillingExportJob
	if err := db.Order("requested_at DESC").Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	items := make([]*biz.BillingExportJob, 0, len(rows))
	for i := range rows {
		item, err := toBillingExportJob(&rows[i])
		if err != nil {
			return nil, 0, err
		}
		items = append(items, item)
	}
	return items, total, nil
}

func (r *billingExportRepo) Get(ctx context.Context, workspaceID, userID, exportID int64) (*biz.BillingExportJob, error) {
	var row BillingExportJob
	err := r.data.primaryDB().WithContext(ctx).
		Where("id = ? AND workspace_id = ? AND requested_by_user_id = ?", exportID, workspaceID, userID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBillingExportJob(&row)
}

func (r *billingExportRepo) Delete(ctx context.Context, workspaceID, userID, exportID int64, expectedStatus string) (bool, error) {
	result := r.data.primaryDB().WithContext(ctx).
		Where("id = ? AND workspace_id = ? AND requested_by_user_id = ? AND status = ?", exportID, workspaceID, userID, expectedStatus).
		Delete(&BillingExportJob{})
	return result.RowsAffected == 1, result.Error
}

func (r *billingExportRepo) ClaimNext(ctx context.Context) (*biz.BillingExportJob, error) {
	var row BillingExportJob
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return tx.Raw(`
			WITH candidate AS (
				SELECT id FROM billing_export_jobs
				WHERE status = 'queued'
				ORDER BY queued_at ASC
				LIMIT 1
				FOR UPDATE SKIP LOCKED
			)
			UPDATE billing_export_jobs AS j
			SET status = 'running', started_at = now(),
				attempt = j.attempt + 1, updated_at = now(), error_reason = NULL
			FROM candidate
			WHERE j.id = candidate.id
			RETURNING j.*`).Scan(&row).Error
	})
	if err != nil {
		return nil, err
	}
	if row.ID == 0 {
		return nil, nil
	}
	return toBillingExportJob(&row)
}

func (r *billingExportRepo) Materialize(ctx context.Context, jobID, workspaceID int64, attempt int, start, end time.Time) ([]biz.BillingExportSummary, []biz.BillingExportDetail, []biz.BillingExportFailure, time.Time, error) {
	var summaries []biz.BillingExportSummary
	var details []biz.BillingExportDetail
	var failures []biz.BillingExportFailure
	var dataAsOf time.Time
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET TRANSACTION ISOLATION LEVEL REPEATABLE READ").Error; err != nil {
			return err
		}
		if err := tx.Raw("SELECT transaction_timestamp()").Scan(&dataAsOf).Error; err != nil {
			return err
		}
		if dataAsOf.Before(end) {
			end = dataAsOf
		}
		usageTable, lockStart, err := billingExportUsageTableAndLockStart(tx, workspaceID, start, dataAsOf)
		if err != nil {
			return err
		}
		if err := acquireUsageRangeLocks(tx, usageTable, lockStart, end); err != nil {
			return err
		}
		// Keep the user-requested range frozen on the job/workbook, while SQL
		// only reads the intersection that can still contain retained detail.
		start = lockStart
		updated := tx.Exec("UPDATE billing_export_jobs SET data_as_of = ?, updated_at = now() WHERE id = ? AND status = 'running' AND attempt = ?", dataAsOf, jobID, attempt)
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return errors.New("billing export job is no longer running")
		}
		if !start.Before(end) {
			return nil
		}
		var invalid int64
		if err := tx.Raw(fmt.Sprintf(`
			SELECT count(*) FROM %s
			WHERE workspace_id = ? AND (ok = true OR (usage_report_schema_version = 3 AND tool_billing_status = 'settled' AND tool_cost_usd > 0)) AND (settled = true OR tool_billing_status = 'settled') AND ts >= ? AND ts < ?
			  AND (cost_usd <> 0 OR COALESCE(original_cost_usd, 0) <> 0)
			  AND (
			    original_cost_usd IS NULL OR (cost_usd > 0 AND original_cost_usd = 0)
			    OR billing_breakdown IS NULL
			    OR NULLIF(billing_breakdown->>'original_cost_usd_exact','') IS NULL
			    OR NULLIF(billing_breakdown->>'subtotal_usd_exact','') IS NULL
			    OR NULLIF(billing_breakdown->>'charged_cost_usd_exact','') IS NULL
			    OR (billing_breakdown IS NOT NULL AND (
			      NULLIF(billing_breakdown->>'original_cost_usd_exact','') IS NULL
			      OR NULLIF(billing_breakdown->>'subtotal_usd_exact','') IS NULL
			      OR NULLIF(billing_breakdown->>'charged_cost_usd_exact','') IS NULL
			      OR (billing_breakdown->>'original_cost_usd_exact')::numeric < 0
			      OR (billing_breakdown->>'subtotal_usd_exact')::numeric < 0
			      OR (billing_breakdown->>'charged_cost_usd_exact')::numeric < 0
			      OR CASE WHEN jsonb_typeof(billing_breakdown->'items') = 'array'
			              THEN jsonb_array_length(billing_breakdown->'items') ELSE 0 END = 0
			      OR COALESCE(billing_breakdown->>'currency','') <> 'USD'
			      OR EXISTS (
			      SELECT 1 FROM jsonb_array_elements(CASE WHEN jsonb_typeof(billing_breakdown->'items') = 'array' THEN billing_breakdown->'items' ELSE '[]'::jsonb END) item
			      WHERE COALESCE(item->>'item_id','') = '' OR COALESCE(item->>'unit','') NOT IN ('tokens', 'calls')
			        OR NULLIF(item->>'original_cost_usd_exact','') IS NULL
			        OR NULLIF(item->>'cost_usd_exact','') IS NULL
			        OR CASE
			             WHEN item->>'unit' = 'calls' THEN
			               COALESCE(item->>'price_unit','') <> '1K_calls'
			               OR NULLIF(item->>'unit_price_usd','') IS NULL
			               OR (item->>'unit_price_usd')::numeric < 0
			             ELSE
			               COALESCE(NULLIF(item->>'price_unit',''), '1M_tokens') <> '1M_tokens'
			               OR NULLIF(item->>'unit_price_usd_per_1m','') IS NULL
			               OR (item->>'unit_price_usd_per_1m')::numeric < 0
			           END
			        OR (item->>'quantity')::numeric < 0
			        OR (item->>'original_cost_usd_exact')::numeric < 0
			        OR (item->>'cost_usd_exact')::numeric < 0
			      )))
			  )`, usageTable), workspaceID, start, end).Scan(&invalid).Error; err != nil {
			return err
		}
		if invalid > 0 {
			return fmt.Errorf("%d charged usage records lack an immutable pricing snapshot", invalid)
		}
		var chargedFailures int64
		if err := tx.Raw(fmt.Sprintf(`
			SELECT count(*) FROM %s
			WHERE workspace_id = ? AND settled = true AND ok = false AND ts >= ? AND ts < ?
			  AND (cost_usd <> 0 OR COALESCE(original_cost_usd, 0) <> 0
			       OR cost_usd_cents <> 0 OR credits_charged <> 0)`, usageTable), workspaceID, start, end).Scan(&chargedFailures).Error; err != nil {
			return err
		}
		if chargedFailures > 0 {
			return fmt.Errorf("%d failed usage records unexpectedly contain charges", chargedFailures)
		}
		var mismatched int64
		if err := tx.Raw(fmt.Sprintf(`
			SELECT count(*) FROM %s
			WHERE workspace_id = ? AND (ok = true OR (usage_report_schema_version = 3 AND tool_billing_status = 'settled' AND tool_cost_usd > 0)) AND (settled = true OR tool_billing_status = 'settled') AND ts >= ? AND ts < ?
			  AND (cost_usd <> 0 OR COALESCE(original_cost_usd,0) <> 0)
			  AND (original_cost_usd <> COALESCE(NULLIF(billing_breakdown->>'original_cost_usd_exact','')::numeric, (billing_breakdown->>'original_cost_usd')::numeric)
			    OR cost_usd <> COALESCE(NULLIF(billing_breakdown->>'charged_cost_usd_exact','')::numeric, (billing_breakdown->>'charged_cost_usd')::numeric)
			    OR (SELECT sum((item->>'original_cost_usd_exact')::numeric) FROM jsonb_array_elements(billing_breakdown->'items') item)
			       <> (billing_breakdown->>'original_cost_usd_exact')::numeric
			    OR (SELECT sum((item->>'cost_usd_exact')::numeric) FROM jsonb_array_elements(billing_breakdown->'items') item)
			       <> (billing_breakdown->>'subtotal_usd_exact')::numeric)`, usageTable), workspaceID, start, end).Scan(&mismatched).Error; err != nil {
			return fmt.Errorf("invalid pricing snapshot decimal: %w", err)
		}
		if mismatched > 0 {
			return fmt.Errorf("%d usage records have unreconciled pricing snapshots", mismatched)
		}
		if err := tx.Raw(fmt.Sprintf(`
			SELECT string_agg(DISTINCT vendor, ', ' ORDER BY vendor) AS vendor,
			       string_agg(DISTINCT family, ', ' ORDER BY family) AS family,
			       model, count(*) AS request_count,
			       COALESCE(sum(COALESCE(original_cost_usd, 0)), 0)::text AS original_amount_usd,
			       COALESCE(sum(cost_usd), 0)::text AS actual_amount_usd
			FROM %s
			WHERE workspace_id = ? AND (ok = true OR (usage_report_schema_version = 3 AND tool_billing_status = 'settled' AND tool_cost_usd > 0)) AND (settled = true OR tool_billing_status = 'settled') AND ts >= ? AND ts < ?
			  AND (cost_usd <> 0 OR COALESCE(original_cost_usd, 0) <> 0)
			GROUP BY model
			ORDER BY model`, usageTable), workspaceID, start, end).Scan(&summaries).Error; err != nil {
			return err
		}
		if err := tx.Raw(fmt.Sprintf(`
			WITH base AS (
			  SELECT * FROM %s
			  WHERE workspace_id = ? AND (ok = true OR (usage_report_schema_version = 3 AND tool_billing_status = 'settled' AND tool_cost_usd > 0)) AND (settled = true OR tool_billing_status = 'settled') AND ts >= ? AND ts < ?
			    AND (cost_usd <> 0 OR COALESCE(original_cost_usd, 0) <> 0)
			), item_rows AS (
			  SELECT u.vendor, u.family, u.model, u.request_id,
			         item->>'item_id' AS item_id, item->>'unit' AS unit,
			         COALESCE(NULLIF(item->>'price_unit', ''), CASE WHEN item->>'unit' = 'calls' THEN '1K_calls' ELSE '1M_tokens' END) AS price_unit,
			         COALESCE(NULLIF(item->>'unit_price_usd', '')::numeric, NULLIF(item->>'unit_price_usd_per_1m', '')::numeric) AS unit_price,
			         (item->>'quantity')::numeric AS quantity,
			         COALESCE(NULLIF(item->>'original_cost_usd_exact', '')::numeric,
			                  NULLIF(item->>'original_cost_usd', '')::numeric, 0) AS original_amount,
			         COALESCE(NULLIF(item->>'cost_usd_exact', '')::numeric,
			                  NULLIF(item->>'cost_usd', '')::numeric, 0) AS actual_amount
			  FROM base AS u
			  CROSS JOIN LATERAL jsonb_array_elements(u.billing_breakdown->'items') AS item
			  WHERE jsonb_typeof(u.billing_breakdown->'items') = 'array'
			), normalized AS (
			  SELECT vendor, family, model, item_id, unit, price_unit, unit_price,
			         count(DISTINCT request_id)::bigint AS request_count,
			         sum(quantity) AS quantity, sum(original_amount) AS original_amount,
			         sum(actual_amount) AS actual_amount
			  FROM item_rows
			  GROUP BY vendor, family, model, item_id, unit, price_unit, unit_price
			  UNION ALL
			  SELECT u.vendor, u.family, u.model, 'rounding_adjustment', 'request', 'request', 0,
			         count(*)::bigint, count(*)::numeric,
			         0,
			         sum((u.billing_breakdown->>'charged_cost_usd_exact')::numeric - (u.billing_breakdown->>'subtotal_usd_exact')::numeric)
			  FROM base u
			  GROUP BY u.vendor, u.family, u.model
			  HAVING sum((u.billing_breakdown->>'charged_cost_usd_exact')::numeric - (u.billing_breakdown->>'subtotal_usd_exact')::numeric) <> 0
			)
			SELECT vendor, family, model, item_id, unit, price_unit,
			       unit_price::text AS unit_price_usd, request_count,
			       quantity::text AS quantity, original_amount::text AS original_amount_usd,
			       actual_amount::text AS actual_amount_usd
			FROM normalized
			ORDER BY vendor, family, model, item_id, unit_price`, usageTable), workspaceID, start, end).Scan(&details).Error; err != nil {
			return err
		}
		if err := validateBillingExportMaterialization(summaries, details); err != nil {
			return err
		}
		if err := tx.Raw(fmt.Sprintf(`
			SELECT ur.ts AS time, ur.request_id::text AS request_id,
			       COALESCE(wm.name, u.name, '') AS member_name,
			       COALESCE(ak.name, '') AS api_key_name,
			       ur.model, COALESCE(ur.response_model, '') AS response_model,
			       ur.duration_ms, LEFT(COALESCE(NULLIF(ur.error_code, ''), 'unknown'), 256) AS error_code
			FROM %s ur
			LEFT JOIN api_keys ak ON ak.id = ur.api_key_id
			LEFT JOIN workspace_members wm ON wm.id = ur.member_id
			LEFT JOIN users u ON u.id = ur.user_id
			WHERE ur.workspace_id = ? AND ur.settled = true AND ur.ok = false
			  AND ur.ts >= ? AND ur.ts < ?
			ORDER BY ur.ts, ur.request_id
			LIMIT ?`, usageTable), workspaceID, start, end, biz.BillingExportFailureRowLimit+1).Scan(&failures).Error; err != nil {
			return err
		}
		if len(failures) > biz.BillingExportFailureRowLimit {
			return fmt.Errorf("billing export exceeds the failed-call row limit of %d", biz.BillingExportFailureRowLimit)
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	return summaries, details, failures, dataAsOf, err
}

func validateBillingExportMaterialization(summaries []biz.BillingExportSummary, details []biz.BillingExportDetail) error {
	type amounts struct{ original, actual *big.Rat }
	newAmounts := func() *amounts { return &amounts{new(big.Rat), new(big.Rat)} }
	summaryByModel := map[string]*amounts{}
	detailByModel := map[string]*amounts{}
	parseAdd := func(dst *big.Rat, raw string) error {
		value, ok := new(big.Rat).SetString(raw)
		if !ok {
			return fmt.Errorf("invalid exact decimal")
		}
		dst.Add(dst, value)
		return nil
	}
	for _, row := range summaries {
		entry := summaryByModel[row.Model]
		if entry == nil {
			entry = newAmounts()
			summaryByModel[row.Model] = entry
		}
		if err := parseAdd(entry.original, row.OriginalAmountUSD); err != nil {
			return err
		}
		if err := parseAdd(entry.actual, row.ActualAmountUSD); err != nil {
			return err
		}
	}
	for _, row := range details {
		entry := detailByModel[row.Model]
		if entry == nil {
			entry = newAmounts()
			detailByModel[row.Model] = entry
		}
		if err := parseAdd(entry.original, row.OriginalAmountUSD); err != nil {
			return err
		}
		if err := parseAdd(entry.actual, row.ActualAmountUSD); err != nil {
			return err
		}
	}
	for model, summary := range summaryByModel {
		detail := detailByModel[model]
		if detail == nil {
			if summary.original.Sign() == 0 && summary.actual.Sign() == 0 {
				continue
			}
			return fmt.Errorf("billing export detail does not reconcile")
		}
		if summary.original.Cmp(detail.original) != 0 || summary.actual.Cmp(detail.actual) != 0 {
			return fmt.Errorf("billing export detail does not reconcile")
		}
	}
	for model, detail := range detailByModel {
		if _, ok := summaryByModel[model]; !ok && (detail.original.Sign() != 0 || detail.actual.Sign() != 0) {
			return fmt.Errorf("billing export detail does not reconcile")
		}
	}
	return nil
}

func (r *billingExportRepo) FailStale(ctx context.Context, olderThan time.Time) ([]*biz.BillingExportJob, error) {
	var rows []BillingExportJob
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Raw(`SELECT * FROM billing_export_jobs WHERE status = 'running' AND started_at < ? FOR UPDATE SKIP LOCKED`, olderThan).Scan(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		ids := make([]int64, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		return tx.Model(&BillingExportJob{}).Where("id IN ? AND status = 'running'", ids).
			Updates(map[string]any{"status": "failed", "error_reason": "billing export generation timed out", "updated_at": time.Now().UTC()}).Error
	})
	if err != nil {
		return nil, err
	}
	out := make([]*biz.BillingExportJob, 0, len(rows))
	for i := range rows {
		item, err := toBillingExportJob(&rows[i])
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}

func (r *billingExportRepo) SetStorageLocator(ctx context.Context, id int64, attempt int, locator *biz.BillingExportStorageLocator) error {
	if locator == nil {
		return errors.New("billing export storage locator is missing")
	}
	storageLocator, err := json.Marshal(locator)
	if err != nil {
		return fmt.Errorf("marshal billing export storage locator: %w", err)
	}
	result := r.data.primaryDB().WithContext(ctx).Model(&BillingExportJob{}).
		Where("id = ? AND status = 'running' AND attempt = ?", id, attempt).
		Updates(map[string]any{
			"storage_locator": gorm.Expr("?::jsonb", string(storageLocator)),
			"updated_at":      time.Now().UTC(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("billing export job is no longer running")
	}
	return nil
}

func (r *billingExportRepo) MarkReady(ctx context.Context, id int64, attempt int, objectKey, sha string, sizeBytes, requestCount int64) error {
	now := time.Now().UTC()
	result := r.data.primaryDB().WithContext(ctx).Model(&BillingExportJob{}).
		Where("id = ? AND status = 'running' AND attempt = ?", id, attempt).
		Updates(map[string]any{"status": "ready", "object_key": objectKey, "sha256": sha,
			"size_bytes": sizeBytes, "request_count": requestCount, "ready_at": now, "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("billing export job is no longer running")
	}
	return nil
}

func (r *billingExportRepo) MarkFailed(ctx context.Context, id int64, attempt int, reason string) error {
	if len(reason) > 1024 {
		reason = reason[:1024]
	}
	return r.data.primaryDB().WithContext(ctx).Model(&BillingExportJob{}).
		Where("id = ? AND status = 'running' AND attempt = ?", id, attempt).
		Updates(map[string]any{"status": "failed", "error_reason": reason, "updated_at": time.Now().UTC()}).Error
}

func fromBillingExportJob(job *biz.BillingExportJob) *BillingExportJob {
	storageLocator, _ := json.Marshal(job.StorageLocator)
	if job.StorageLocator == nil {
		storageLocator = nil
	}
	return &BillingExportJob{ID: job.ID, WorkspaceID: job.WorkspaceID, RequestedByUserID: job.RequestedByUserID,
		PeriodType: job.PeriodType, Period: job.Period, Timezone: job.Timezone, RangeStart: job.RangeStart,
		RangeEnd: job.RangeEnd, DataAsOf: job.DataAsOf, Status: job.Status, ObjectKey: nullableString(job.ObjectKey),
		FileName: job.FileName, SHA256: nullableString(job.SHA256), SizeBytes: job.SizeBytes, RequestCount: job.RequestCount,
		ErrorReason: nullableString(job.ErrorReason), Attempt: job.Attempt, RequestedAt: job.RequestedAt, QueuedAt: job.QueuedAt, StartedAt: job.StartedAt, ReadyAt: job.ReadyAt,
		StorageLocator: storageLocator}
}

func toBillingExportJob(row *BillingExportJob) (*biz.BillingExportJob, error) {
	job := &biz.BillingExportJob{ID: row.ID, WorkspaceID: row.WorkspaceID, RequestedByUserID: row.RequestedByUserID,
		PeriodType: row.PeriodType, Period: row.Period, Timezone: row.Timezone, RangeStart: row.RangeStart,
		RangeEnd: row.RangeEnd, DataAsOf: row.DataAsOf, Status: row.Status, FileName: row.FileName,
		SizeBytes: row.SizeBytes, RequestCount: row.RequestCount, Attempt: row.Attempt, RequestedAt: row.RequestedAt, QueuedAt: row.QueuedAt,
		StartedAt: row.StartedAt, ReadyAt: row.ReadyAt}
	if row.ObjectKey != nil {
		job.ObjectKey = *row.ObjectKey
	}
	if row.SHA256 != nil {
		job.SHA256 = *row.SHA256
	}
	if row.ErrorReason != nil {
		job.ErrorReason = *row.ErrorReason
	}
	if len(row.StorageLocator) > 0 {
		var locator biz.BillingExportStorageLocator
		if err := json.Unmarshal(row.StorageLocator, &locator); err != nil {
			return nil, fmt.Errorf("billing export %d has invalid storage locator: %w", row.ID, err)
		}
		job.StorageLocator = &locator
	}
	return job, nil
}
