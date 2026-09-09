package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/gorm"
)

func usageTableForType(workspaceType string) (string, error) {
	switch workspaceType {
	case biz.WorkspaceTypePersonal:
		return "personal_usage_records", nil
	case biz.WorkspaceTypeEnterprise:
		return "enterprise_usage_records", nil
	default:
		return "", fmt.Errorf("unsupported usage workspace type %q", workspaceType)
	}
}

// usageTableForWorkspace resolves the immutable Workspace type using the
// caller-selected database handle.
func usageTableForWorkspace(db *gorm.DB, workspaceID int64) (string, error) {
	var row struct {
		Type string
	}
	if err := db.Table("workspaces").
		Select("type").
		Where("id = ?", workspaceID).
		Take(&row).Error; err != nil {
		return "", fmt.Errorf("resolve usage workspace %d: %w", workspaceID, err)
	}
	table, err := usageTableForType(row.Type)
	if err != nil {
		return "", fmt.Errorf("resolve usage workspace %d: %w", workspaceID, err)
	}
	return table, nil
}

// analyticsUsageTable keeps steady-state historical reads entirely on the
// analytics pool. A newly-created Workspace can briefly be absent from a read
// replica, so only that immutable metadata lookup falls back to primary.
func (d *Data) analyticsUsageTable(ctx context.Context, workspaceID int64) (string, error) {
	table, err := usageTableForWorkspace(d.analyticsDB().WithContext(ctx), workspaceID)
	if err == nil {
		return table, nil
	}
	if d.analytics == nil || d.analytics == d.primary || !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	return usageTableForWorkspace(d.primaryDB().WithContext(ctx), workspaceID)
}

// billingExportUsageTableAndLockStart returns the first day that can still
// contain physical Usage detail for this Workspace. The user's requested
// period remains unchanged for querying and workbook metadata; this boundary
// only limits retention advisory locks.
func billingExportUsageTableAndLockStart(db *gorm.DB, workspaceID int64, requestedStart, asOf time.Time) (string, time.Time, error) {
	var row struct {
		Type      string
		CreatedAt time.Time
	}
	if err := db.Table("workspaces").
		Select("type", "created_at").
		Where("id = ?", workspaceID).
		Take(&row).Error; err != nil {
		return "", time.Time{}, fmt.Errorf("resolve billing export workspace %d: %w", workspaceID, err)
	}
	table, err := usageTableForType(row.Type)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("resolve billing export workspace %d: %w", workspaceID, err)
	}
	lockStart := requestedStart
	if row.CreatedAt.After(lockStart) {
		lockStart = row.CreatedAt
	}
	if cutoff, ok := biz.UsageRetentionCutoff(row.Type, asOf); ok && cutoff.After(lockStart) {
		lockStart = cutoff
	}
	return table, lockStart, nil
}

func usageDayLockKey(table string, day time.Time) string {
	return fmt.Sprintf("usage-day:%s:%s", table, utcDay(day).Format("20060102"))
}

// acquireUsageRangeLocks serializes retention with export creation, retry and
// materialization for every UTC day touched by the export. Locks are acquired
// in ascending day order so multi-day exports cannot deadlock each other.
func acquireUsageRangeLocks(db *gorm.DB, table string, start, end time.Time) error {
	if !start.Before(end) {
		return nil
	}
	for day := utcDay(start); day.Before(end); day = day.AddDate(0, 0, 1) {
		if err := db.Exec(
			"SELECT pg_advisory_xact_lock(hashtextextended(?, 0))",
			usageDayLockKey(table, day),
		).Error; err != nil {
			return fmt.Errorf("lock usage day %s: %w", day.Format("2006-01-02"), err)
		}
	}
	return nil
}

func workspaceTypeForUsageTable(table string) (string, bool) {
	switch table {
	case "personal_usage_records":
		return biz.WorkspaceTypePersonal, true
	case "enterprise_usage_records":
		return biz.WorkspaceTypeEnterprise, true
	default:
		return "", false
	}
}

// validateUsageRangeAvailable must run after acquireUsageRangeLocks. It closes
// the "retention won first" window by rechecking both the current retention
// cutoff and every required child attachment before the caller commits work
// that depends on those request details.
func validateUsageRangeAvailable(db *gorm.DB, table string, start, end, now time.Time) error {
	if !start.Before(end) {
		return nil
	}
	workspaceType, ok := workspaceTypeForUsageTable(table)
	if !ok {
		return fmt.Errorf("unsupported usage table %q", table)
	}
	cutoff, ok := biz.UsageRetentionCutoff(workspaceType, now)
	if !ok || start.Before(cutoff) {
		return biz.ErrUsageOutsideRetention
	}
	return validateUsageRangeAttached(db, table, start, end)
}

func validateUsageRangeAttached(db *gorm.DB, table string, start, end time.Time) error {
	if !start.Before(end) {
		return nil
	}
	for day := utcDay(start); day.Before(end); day = day.AddDate(0, 0, 1) {
		child := fmt.Sprintf("%s_%s", table, day.Format("20060102"))
		var attached bool
		if err := db.Raw(`
			SELECT EXISTS (
				SELECT 1
				  FROM pg_inherits
				  JOIN pg_class AS parent ON parent.oid = inhparent
				  JOIN pg_class AS child_relation ON child_relation.oid = inhrelid
				 WHERE parent.relname = ?
				   AND child_relation.relname = ?
			)`, table, child).Scan(&attached).Error; err != nil {
			return err
		}
		if !attached {
			return fmt.Errorf("usage partition %s is unavailable", child)
		}
	}
	return nil
}

func usageRangeEndAtTransactionTime(db *gorm.DB, end time.Time) (time.Time, time.Time, error) {
	var now time.Time
	if err := db.Raw("SELECT transaction_timestamp()").Scan(&now).Error; err != nil {
		return time.Time{}, time.Time{}, err
	}
	if now.Before(end) {
		return now, now, nil
	}
	return end, now, nil
}
