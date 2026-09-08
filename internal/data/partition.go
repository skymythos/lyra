package data

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/gorm"
)

const (
	personalUsageRetentionDays   = biz.PersonalUsageRetentionDays
	enterpriseUsageRetentionDays = biz.EnterpriseUsageRetentionDays
)

type usagePartitionPolicy struct {
	parent        string
	workspaceType string
	retentionDays int
}

var usagePartitionPolicies = []usagePartitionPolicy{
	{parent: "personal_usage_records", workspaceType: biz.WorkspaceTypePersonal, retentionDays: personalUsageRetentionDays},
	{parent: "enterprise_usage_records", workspaceType: biz.WorkspaceTypeEnterprise, retentionDays: enterpriseUsageRetentionDays},
}

type usagePartitionSpec struct {
	parent string
	child  string
	start  time.Time
	end    time.Time
}

type partitionRepo struct {
	data *Data
	log  *log.Helper
}

// NewPartitionRepo builds the partition-management repository.
func NewPartitionRepo(data *Data, logger log.Logger) biz.PartitionRepo {
	return &partitionRepo{data: data, log: log.NewHelper(logger)}
}

func utcDay(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

func usageDailyPartitionSpecs(now time.Time, daysAhead int) []usagePartitionSpec {
	if daysAhead < 0 {
		daysAhead = 0
	}
	base := utcDay(now)
	specs := make([]usagePartitionSpec, 0, (daysAhead+1)*len(usagePartitionPolicies))
	for i := 0; i <= daysAhead; i++ {
		start := base.AddDate(0, 0, i)
		end := start.AddDate(0, 0, 1)
		for _, policy := range usagePartitionPolicies {
			specs = append(specs, usagePartitionSpec{
				parent: policy.parent,
				child:  fmt.Sprintf("%s_%s", policy.parent, start.Format("20060102")),
				start:  start,
				end:    end,
			})
		}
	}
	return specs
}

// EnsureDailyPartitions creates UTC-day children for both workspace-specific
// usage parents. Parent and child names come only from the closed policy list.
func (r *partitionRepo) EnsureDailyPartitions(ctx context.Context, day time.Time, daysAhead int) (int, error) {
	executed := 0
	for _, spec := range usageDailyPartitionSpecs(day, daysAhead) {
		ddl := fmt.Sprintf(
			`CREATE TABLE IF NOT EXISTS %s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`,
			spec.child,
			spec.parent,
			spec.start.Format(time.RFC3339),
			spec.end.Format(time.RFC3339),
		)
		if err := r.data.primaryDB().WithContext(ctx).Exec(ddl).Error; err != nil {
			return executed, fmt.Errorf("create partition %s: %w", spec.child, err)
		}
		executed++
	}
	return executed, nil
}

func usagePartitionExpired(day, now time.Time, retentionDays int) bool {
	cutoff := utcDay(now).AddDate(0, 0, -retentionDays)
	return utcDay(day).Before(cutoff)
}

func usagePartitionDay(parent, child string) (time.Time, bool) {
	raw := strings.TrimPrefix(child, parent+"_")
	if raw == child || len(raw) != 8 {
		return time.Time{}, false
	}
	day, err := time.ParseInLocation("20060102", raw, time.UTC)
	return day, err == nil
}

// PruneExpiredDailyPartitions detaches and drops complete UTC-day children.
// It fails closed when a partition still contains Usage awaiting official
// billing, its settled successful Usage aggregate is incomplete, an old usage
// outbox item is pending, or a
// queued/running billing export intersects the date.
func (r *partitionRepo) PruneExpiredDailyPartitions(ctx context.Context, now time.Time) (int, error) {
	dropped := 0
	db := r.data.primaryDB().WithContext(ctx)
	for _, policy := range usagePartitionPolicies {
		var children []string
		if err := db.Raw(`
			SELECT child.relname
			  FROM pg_inherits
			  JOIN pg_class AS parent ON parent.oid = inhparent
			  JOIN pg_class AS child ON child.oid = inhrelid
			  JOIN pg_namespace AS ns ON ns.oid = parent.relnamespace
			 WHERE ns.nspname = current_schema()
			   AND parent.relname = ?
			 ORDER BY child.relname`, policy.parent).Scan(&children).Error; err != nil {
			return dropped, fmt.Errorf("list partitions for %s: %w", policy.parent, err)
		}
		for _, child := range children {
			day, ok := usagePartitionDay(policy.parent, child)
			if !ok || !usagePartitionExpired(day, now, policy.retentionDays) {
				continue
			}
			var blockedReason string
			droppedThisPartition := false
			if err := db.Transaction(func(tx *gorm.DB) error {
				var ownsRetentionLock bool
				if err := tx.Raw(
					"SELECT pg_try_advisory_xact_lock(hashtextextended(?, 0))",
					usageDayLockKey(policy.parent, day),
				).Scan(&ownsRetentionLock).Error; err != nil {
					return err
				}
				if !ownsRetentionLock {
					blockedReason = "retention_already_running"
					return nil
				}
				var stillAttached bool
				if err := tx.Raw(`
					SELECT EXISTS (
						SELECT 1
						  FROM pg_inherits
						  JOIN pg_class AS parent ON parent.oid = inhparent
						  JOIN pg_class AS child_relation ON child_relation.oid = inhrelid
						 WHERE parent.relname = ?
						   AND child_relation.relname = ?
					)`, policy.parent, child).Scan(&stillAttached).Error; err != nil {
					return err
				}
				if !stillAttached {
					blockedReason = "partition_already_removed"
					return nil
				}
				safe, reason, err := r.usagePartitionSafeToDrop(ctx, tx, policy, child, day)
				if err != nil {
					return err
				}
				if !safe {
					blockedReason = reason
					return nil
				}
				// Let PostgreSQL acquire its natural parent -> child lock order.
				// Pre-locking the child would invert normal partitioned-table
				// reads/inserts and can deadlock under traffic.
				if err := tx.Exec(fmt.Sprintf("ALTER TABLE %s DETACH PARTITION %s", policy.parent, child)).Error; err != nil {
					return err
				}
				if err := tx.Exec(fmt.Sprintf("DROP TABLE %s", child)).Error; err != nil {
					return err
				}
				droppedThisPartition = true
				return nil
			}); err != nil {
				return dropped, fmt.Errorf("drop partition %s: %w", child, err)
			}
			if !droppedThisPartition {
				r.log.Warnw("msg", "usage partition retention blocked", "partition", child, "reason", blockedReason)
				continue
			}
			dropped++
			r.log.Infow("msg", "usage partition expired", "partition", child, "retention_days", policy.retentionDays)
		}
	}
	return dropped, nil
}

func (r *partitionRepo) usagePartitionSafeToDrop(
	ctx context.Context,
	db *gorm.DB,
	policy usagePartitionPolicy,
	child string,
	day time.Time,
) (bool, string, error) {
	dayEnd := day.AddDate(0, 0, 1)
	// Check the outbox first. Under READ COMMITTED an in-flight settlement
	// remains visible as pending until its insert/processed update commits. If
	// it committed before this query, the later source/aggregate comparison
	// sees the new settled row. Enqueue is serialized by the same day lock.
	var pendingUsage bool
	if err := db.WithContext(ctx).Raw(`
		SELECT EXISTS (
			SELECT 1
			  FROM event_outbox AS pending
			 WHERE pending.aggregate = 'usage'
			   AND pending.processed_at IS NULL
		   AND CASE
			         WHEN COALESCE(pending.payload->>'WorkspaceID', '') ~ '^[0-9]+$'
			          AND jsonb_exists(pending.payload, 'Ts')
			         THEN EXISTS (
			           SELECT 1
			             FROM workspaces AS ws
			            WHERE ws.id = (pending.payload->>'WorkspaceID')::bigint
			              AND ws.type = ?
			              AND (pending.payload->>'Ts')::timestamptz >= CAST(? AS timestamptz)
			              AND (pending.payload->>'Ts')::timestamptz < CAST(? AS timestamptz)
			         )
		         ELSE true
		       END
		)`, policy.workspaceType, day, dayEnd).Scan(&pendingUsage).Error; err != nil {
		return false, "", fmt.Errorf("check pending usage outbox for %s: %w", child, err)
	}
	if pendingUsage {
		return false, "pending_usage_outbox", nil
	}

	var unsettled bool
	if err := db.WithContext(ctx).Raw(
		fmt.Sprintf("SELECT EXISTS (SELECT 1 FROM %s WHERE settled = false AND billing_status = 'waiting_bill')", child),
	).Scan(&unsettled).Error; err != nil {
		return false, "", fmt.Errorf("check unsettled partition %s: %w", child, err)
	}
	if unsettled {
		return false, "unsettled_usage", nil
	}

	var aggregateIncomplete bool
	if err := db.WithContext(ctx).Raw(fmt.Sprintf(`
		SELECT EXISTS (
			SELECT 1
			  FROM (
				SELECT workspace_id, api_key_id, member_id, model,
				       COUNT(*)::bigint AS requests,
				       SUM(input_tokens)::bigint AS input_tokens,
				       SUM(output_tokens)::bigint AS output_tokens,
				       LEAST(SUM(cost_usd_cents), 9223372036854775807)::bigint AS cost_usd_cents,
				       SUM(cost_usd) AS cost_usd
					  FROM %s
					 WHERE ok = true AND settled = true
				 GROUP BY workspace_id, api_key_id, member_id, model
			  ) AS source_group
			  LEFT JOIN usage_daily_agg AS aggregate_row
			    ON aggregate_row.workspace_id = source_group.workspace_id
			   AND aggregate_row.day = ?
			   AND aggregate_row.api_key_id = source_group.api_key_id
			   AND aggregate_row.member_id = source_group.member_id
			   AND aggregate_row.model = source_group.model
			 WHERE aggregate_row.workspace_id IS NULL
			    OR aggregate_row.updated_at < ?
			    OR aggregate_row.requests <> source_group.requests
			    OR aggregate_row.input_tokens <> source_group.input_tokens
			    OR aggregate_row.output_tokens <> source_group.output_tokens
			    OR aggregate_row.cost_usd_cents <> source_group.cost_usd_cents
			    OR aggregate_row.cost_usd <> source_group.cost_usd
		)`, child), day, dayEnd).Scan(&aggregateIncomplete).Error; err != nil {
		return false, "", fmt.Errorf("check daily aggregate for %s: %w", child, err)
	}
	if aggregateIncomplete {
		return false, "daily_aggregate_incomplete", nil
	}

	var activeExport bool
	if err := db.WithContext(ctx).Raw(`
		SELECT EXISTS (
			SELECT 1
			  FROM billing_export_jobs AS job
			  JOIN workspaces AS ws ON ws.id = job.workspace_id
			 WHERE ws.type = ?
			   AND job.status IN ('queued', 'running')
			   AND job.range_start < ?
			   AND job.range_end > ?
		)`, policy.workspaceType, dayEnd, day).Scan(&activeExport).Error; err != nil {
		return false, "", fmt.Errorf("check billing exports for %s: %w", child, err)
	}
	if activeExport {
		return false, "active_billing_export", nil
	}
	return true, "", nil
}
