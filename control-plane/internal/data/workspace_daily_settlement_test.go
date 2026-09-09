package data

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newWorkspaceDailySettlementTestRepo(t *testing.T) (*workspaceDailySettlementRepo, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewWorkspaceDailySettlementRepo(&Data{primary: db}).(*workspaceDailySettlementRepo)
	return repo, mock
}

func expectDailyProjectionState(mock sqlmock.Sqlmock, historyStartedAt time.Time) {
	mock.ExpectQuery(`INSERT INTO "workspace_daily_settlement_projection_state"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int16(1)))
	mock.ExpectQuery(`SELECT \* FROM "workspace_daily_settlement_projection_state" WHERE id = \$1.*LIMIT \$2`).
		WithArgs(int16(1), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "history_started_at", "created_at"}).
			AddRow(int16(1), historyStartedAt, historyStartedAt))
}

func TestWorkspaceDailySettlementStoresExactSpendAndLockedBalance(t *testing.T) {
	repo, mock := newWorkspaceDailySettlementTestRepo(t)
	start := time.Date(2026, 8, 26, 16, 0, 0, 0, time.UTC)
	end := start.Add(24 * time.Hour)
	settledAt := end.Add(20 * time.Minute)
	mock.ExpectBegin()
	expectDailyProjectionState(mock, start.Add(-time.Hour))
	mock.ExpectQuery(`SELECT .* FROM "wallets" WHERE workspace_id = \$1.*FOR UPDATE`).
		WithArgs(int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"workspace_id", "balance_usd", "balance_usd_cents"}).AddRow(int64(7), "8.7654321", int64(877)))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(cost_usd\), 0\)::text.*SELECT workspace_id, ts, cost_usd, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd, billing_breakdown FROM personal_usage_records.*SELECT workspace_id, ts, cost_usd, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd, billing_breakdown FROM enterprise_usage_records`).
		WithArgs(int64(7), start, end).
		WillReturnRows(sqlmock.NewRows([]string{"usage_spend_usd"}).AddRow("1.23456789"))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(cost_usd\), 0\)::text AS spend_usd.*SELECT workspace_id, ts, cost_usd, billing_type, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd, billing_breakdown FROM personal_usage_records.*SELECT workspace_id, ts, cost_usd, billing_type, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd, billing_breakdown FROM enterprise_usage_records.*billing_type = 'credit_balance'`).
		WithArgs(int64(7), end).
		WillReturnRows(sqlmock.NewRows([]string{"spend_usd"}).AddRow("0"))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(delta_usd\), 0\)::text AS delta_usd.*wallet_balance_events`).
		WithArgs(int64(7), end).
		WillReturnRows(sqlmock.NewRows([]string{"delta_usd"}).AddRow("0"))
	mock.ExpectQuery(`(?s)INSERT INTO "workspace_daily_settlements".*ON CONFLICT.*workspace_daily_settlements\.usage_spend_usd IS DISTINCT FROM EXCLUDED\.usage_spend_usd.*RETURNING "id"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(99)))
	mock.ExpectCommit()

	changed, err := repo.SettleWorkspaceDay(context.Background(), biz.WorkspaceDailySettlementInput{
		ID: 99, WorkspaceID: 7, BillingDay: "2026-08-27", Timezone: "Asia/Shanghai",
		PeriodStart: start, PeriodEnd: end, SettledAt: settledAt,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("expected settlement row to change")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceDailySettlementSkipsZeroSpend(t *testing.T) {
	repo, mock := newWorkspaceDailySettlementTestRepo(t)
	start := time.Date(2026, 8, 26, 16, 0, 0, 0, time.UTC)
	mock.ExpectBegin()
	expectDailyProjectionState(mock, start.Add(-time.Hour))
	mock.ExpectQuery(`SELECT .* FROM "wallets" WHERE workspace_id = \$1.*FOR UPDATE`).
		WithArgs(int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"workspace_id", "balance_usd", "balance_usd_cents"}).AddRow(int64(7), "10", int64(1000)))
	mock.ExpectQuery(`(?s)SELECT COALESCE\(SUM\(cost_usd\), 0\)::text.*SELECT workspace_id, ts, cost_usd, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd, billing_breakdown FROM personal_usage_records.*SELECT workspace_id, ts, cost_usd, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd, billing_breakdown FROM enterprise_usage_records`).
		WithArgs(int64(7), start, start.Add(24*time.Hour)).
		WillReturnRows(sqlmock.NewRows([]string{"usage_spend_usd"}).AddRow("0"))
	mock.ExpectCommit()

	changed, err := repo.SettleWorkspaceDay(context.Background(), biz.WorkspaceDailySettlementInput{
		ID: 99, WorkspaceID: 7, BillingDay: "2026-08-27", Timezone: "Asia/Shanghai",
		PeriodStart: start, PeriodEnd: start.Add(24 * time.Hour), SettledAt: start.Add(25 * time.Hour),
	})
	if err != nil || changed {
		t.Fatalf("zero settlement = %v, %v", changed, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceDailySettlementSkipsDaysBeforeForwardOnlyCoverage(t *testing.T) {
	repo, mock := newWorkspaceDailySettlementTestRepo(t)
	start := time.Date(2026, 8, 26, 16, 0, 0, 0, time.UTC)
	mock.ExpectBegin()
	expectDailyProjectionState(mock, start.Add(time.Minute))
	mock.ExpectCommit()

	changed, err := repo.SettleWorkspaceDay(context.Background(), biz.WorkspaceDailySettlementInput{
		ID: 99, WorkspaceID: 7, BillingDay: "2026-08-27", Timezone: "Asia/Shanghai",
		PeriodStart: start, PeriodEnd: start.Add(24 * time.Hour), SettledAt: start.Add(25 * time.Hour),
	})
	if err != nil || changed {
		t.Fatalf("pre-coverage settlement = %v, %v", changed, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceDailySettlementListsWorkspaceCalendars(t *testing.T) {
	repo, mock := newWorkspaceDailySettlementTestRepo(t)
	mock.ExpectQuery(`(?s)SELECT ws.id AS workspace_id, ws.timezone FROM workspaces AS ws JOIN wallets AS wallet.*SELECT workspace_id, ts, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd, billing_breakdown FROM personal_usage_records.*SELECT workspace_id, ts, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd, billing_breakdown FROM enterprise_usage_records.*interval '4 days'.*ORDER BY ws.id`).
		WillReturnRows(sqlmock.NewRows([]string{"workspace_id", "timezone"}).AddRow(int64(7), "Asia/Shanghai"))
	rows, err := repo.ListBillingCalendars(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].WorkspaceID != 7 || rows[0].Timezone != "Asia/Shanghai" {
		t.Fatalf("calendars = %+v", rows)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
