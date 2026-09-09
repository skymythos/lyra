package data

import (
	"context"
	"fmt"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type workspaceDailySettlementRepo struct{ data *Data }

func NewWorkspaceDailySettlementRepo(data *Data) biz.WorkspaceDailySettlementRepo {
	return &workspaceDailySettlementRepo{data: data}
}

func (r *workspaceDailySettlementRepo) ListBillingCalendars(ctx context.Context) ([]biz.WorkspaceBillingCalendar, error) {
	var rows []biz.WorkspaceBillingCalendar
	err := r.data.primaryDB().WithContext(ctx).
		Table("workspaces AS ws").
		Select("ws.id AS workspace_id, ws.timezone").
		Joins("JOIN wallets AS wallet ON wallet.workspace_id = ws.id").
		Joins(`JOIN (
			SELECT DISTINCT workspace_id FROM (
				SELECT workspace_id, ts, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd, billing_breakdown FROM personal_usage_records
				UNION ALL
				SELECT workspace_id, ts, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd, billing_breakdown FROM enterprise_usage_records
			) AS recent_usage
			WHERE ts >= now() - interval '4 days' AND (ok = true OR (usage_report_schema_version = 3 AND tool_billing_status = 'settled' AND tool_cost_usd > 0)) AND (settled = true OR tool_billing_status = 'settled')
			  AND NOT (COALESCE(billing_breakdown, '{}'::jsonb) @> '{"preview":true}'::jsonb)
		) AS candidate ON candidate.workspace_id = ws.id`).
		Order("ws.id").
		Scan(&rows).Error
	return rows, err
}

func (r *workspaceDailySettlementRepo) SettleWorkspaceDay(ctx context.Context, in biz.WorkspaceDailySettlementInput) (bool, error) {
	if _, err := time.Parse("2006-01-02", in.BillingDay); in.WorkspaceID <= 0 || in.ID <= 0 || in.Timezone == "" || err != nil || !in.PeriodStart.Before(in.PeriodEnd) {
		return false, fmt.Errorf("invalid workspace daily settlement input")
	}
	changed := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := ensureWorkspaceDailySettlementHistory(tx, in.SettledAt); err != nil {
			return err
		}
		var projection WorkspaceDailySettlementProjectionState
		if err := tx.Where("id = ?", workspaceDailySettlementProjectionStateID).Take(&projection).Error; err != nil {
			return err
		}
		// This is a new, forward-only projection. A day is eligible only when
		// every wallet movement from its opening boundary is known.
		if in.PeriodStart.UTC().Before(projection.HistoryStartedAt.UTC()) {
			return nil
		}
		// Lock the wallet before reading Usage. billing.finalized debit transactions
		// and non-Usage mutations update this same row in the same transaction as
		// their event, so all three inputs form one consistent reconstruction.
		var wallet Wallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("workspace_id", "balance_usd", "balance_usd_cents").
			Where("workspace_id = ?", in.WorkspaceID).
			Take(&wallet).Error; err != nil {
			return err
		}
		var total struct {
			UsageSpendUSD string `gorm:"column:usage_spend_usd"`
		}
		if err := tx.Raw(`
SELECT COALESCE(SUM(cost_usd), 0)::text AS usage_spend_usd
FROM (
	SELECT workspace_id, ts, cost_usd, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd, billing_breakdown FROM personal_usage_records
	UNION ALL
	SELECT workspace_id, ts, cost_usd, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd, billing_breakdown FROM enterprise_usage_records
) AS usage
WHERE workspace_id = ? AND ts >= ? AND ts < ?
  AND (ok = true OR (usage_report_schema_version = 3 AND tool_billing_status = 'settled' AND tool_cost_usd > 0)) AND (settled = true OR tool_billing_status = 'settled')
  AND NOT (COALESCE(billing_breakdown, '{}'::jsonb) @> '{"preview":true}'::jsonb)`,
			in.WorkspaceID, in.PeriodStart.UTC(), in.PeriodEnd.UTC()).Scan(&total).Error; err != nil {
			return err
		}
		spend, err := decimal.NewFromString(total.UsageSpendUSD)
		if err != nil || spend.IsNegative() {
			return fmt.Errorf("invalid daily usage spend %q", total.UsageSpendUSD)
		}
		if spend.IsZero() {
			return nil
		}
		var laterUsage struct {
			SpendUSD string `gorm:"column:spend_usd"`
		}
		if err := tx.Raw(`
SELECT COALESCE(SUM(cost_usd), 0)::text AS spend_usd
FROM (
	SELECT workspace_id, ts, cost_usd, billing_type, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd, billing_breakdown FROM personal_usage_records
	UNION ALL
	SELECT workspace_id, ts, cost_usd, billing_type, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd, billing_breakdown FROM enterprise_usage_records
) AS usage
WHERE workspace_id = ? AND ts >= ? AND billing_type = 'credit_balance'
  AND (ok = true OR (usage_report_schema_version = 3 AND tool_billing_status = 'settled' AND tool_cost_usd > 0)) AND (settled = true OR tool_billing_status = 'settled')
  AND NOT (COALESCE(billing_breakdown, '{}'::jsonb) @> '{"preview":true}'::jsonb)`,
			in.WorkspaceID, in.PeriodEnd.UTC()).Scan(&laterUsage).Error; err != nil {
			return err
		}
		laterUsageSpend, err := decimal.NewFromString(laterUsage.SpendUSD)
		if err != nil || laterUsageSpend.IsNegative() {
			return fmt.Errorf("invalid later wallet usage spend %q", laterUsage.SpendUSD)
		}
		var laterEvents struct {
			DeltaUSD string `gorm:"column:delta_usd"`
		}
		if err := tx.Raw(`
SELECT COALESCE(SUM(delta_usd), 0)::text AS delta_usd
FROM wallet_balance_events
WHERE workspace_id = ? AND occurred_at >= ?`, in.WorkspaceID, in.PeriodEnd.UTC()).Scan(&laterEvents).Error; err != nil {
			return err
		}
		laterEventDelta, err := decimal.NewFromString(laterEvents.DeltaUSD)
		if err != nil {
			return fmt.Errorf("invalid later wallet event delta %q", laterEvents.DeltaUSD)
		}
		currentBalance := wallet.BalanceUSD
		if currentBalance == "" {
			currentBalance = decimal.NewFromInt(wallet.BalanceUsdCents).Div(decimal.NewFromInt(100)).String()
		}
		balance, err := decimal.NewFromString(currentBalance)
		if err != nil {
			return fmt.Errorf("invalid wallet balance %q", currentBalance)
		}
		// Reverse all wallet-changing activity at or after the day boundary:
		// Usage debits are added back; non-Usage signed deltas are subtracted.
		balance = balance.Add(laterUsageSpend).Sub(laterEventDelta)
		balanceRaw := balance.String()
		row := WorkspaceDailySettlement{
			ID: in.ID, WorkspaceID: in.WorkspaceID,
			BillingDay: in.BillingDay, Timezone: in.Timezone,
			PeriodStart: in.PeriodStart.UTC(), PeriodEnd: in.PeriodEnd.UTC(),
			UsageSpendUSD: spend.String(), UsageSpendUsdCents: decimalCents(spend.String()),
			BalanceAfterUSD: balanceRaw, SettledAt: in.SettledAt.UTC(),
			CreatedAt: in.SettledAt.UTC(), UpdatedAt: in.SettledAt.UTC(),
		}
		result := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "workspace_id"}, {Name: "billing_day"}},
			DoUpdates: clause.Assignments(map[string]any{
				"timezone": in.Timezone, "period_start": in.PeriodStart.UTC(), "period_end": in.PeriodEnd.UTC(),
				"usage_spend_usd": spend.String(), "usage_spend_usd_cents": row.UsageSpendUsdCents,
				"balance_after_usd": balanceRaw, "settled_at": in.SettledAt.UTC(), "updated_at": in.SettledAt.UTC(),
			}),
			Where: clause.Where{Exprs: []clause.Expression{
				clause.Expr{SQL: `workspace_daily_settlements.timezone = EXCLUDED.timezone
					AND workspace_daily_settlements.period_start = EXCLUDED.period_start
					AND workspace_daily_settlements.period_end = EXCLUDED.period_end
					AND workspace_daily_settlements.usage_spend_usd IS DISTINCT FROM EXCLUDED.usage_spend_usd`},
			}},
		}).Create(&row)
		if result.Error != nil {
			return result.Error
		}
		changed = result.RowsAffected == 1
		return nil
	})
	return changed, err
}

var _ biz.WorkspaceDailySettlementRepo = (*workspaceDailySettlementRepo)(nil)
