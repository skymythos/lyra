package data

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestWorkspaceRepoListMembersPopulatesCurrentMonthSpend(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.August, 22, 2, 57, 0, 0, time.UTC)
	repo := &workspaceRepo{
		data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard)), now: func() time.Time { return now },
	}

	mock.ExpectQuery(`SELECT count\(\*\) FROM "workspace_members" WHERE workspace_id = \$1 AND removed_at IS NULL`).
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT \* FROM "workspace_members" WHERE workspace_id = \$1 AND removed_at IS NULL ORDER BY created_at ASC LIMIT \$2`).
		WithArgs(int64(9), 20).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "user_id", "email", "name", "role", "status", "created_at", "updated_at",
		}).AddRow(101, 9, 201, "member@example.com", "Member", "member", "active", now, now))
	mock.ExpectQuery(`SELECT \* FROM "workspace_invites" WHERE member_id IN \(\$1\) ORDER BY created_at DESC`).
		WithArgs(int64(101)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "member_id"}))
	mock.ExpectQuery(`SELECT "type","timezone" FROM "workspaces" WHERE id = \$1 LIMIT \$2`).
		WithArgs(int64(9), 1).
		WillReturnRows(sqlmock.NewRows([]string{"type", "timezone"}).AddRow("enterprise", "Asia/Shanghai"))
	mock.ExpectQuery(`SELECT member_id, LEAST\(ROUND\(COALESCE\(SUM\(cost_usd\), 0\) \* 100\), 9223372036854775807\)::bigint AS cents FROM "enterprise_usage_records" WHERE workspace_id = \$1 AND member_id IN \(\$2\) AND \(ok = true OR \(usage_report_schema_version = 3 AND tool_billing_status = 'settled' AND tool_cost_usd > 0\)\) AND \(settled = true OR tool_billing_status = 'settled'\) AND ts >= \$3 AND ts < \$4 GROUP BY "member_id"`).
		WithArgs(
			int64(9),
			int64(101),
			time.Date(2026, time.July, 31, 16, 0, 0, 0, time.UTC),
			time.Date(2026, time.August, 31, 16, 0, 0, 0, time.UTC),
		).
		WillReturnRows(sqlmock.NewRows([]string{"member_id", "cents"}).AddRow(101, 963))

	items, total, err := repo.ListMembers(context.Background(), 9, "", "", 0, 20)
	if err != nil {
		t.Fatalf("ListMembers: %v", err)
	}
	if total != 1 || len(items) != 1 {
		t.Fatalf("result = (%d, %d), want one member", total, len(items))
	}
	if items[0].MonthSpendUsdCents != 963 {
		t.Fatalf("MonthSpendUsdCents = %d, want 963", items[0].MonthSpendUsdCents)
	}
}

func TestWorkspaceRepoListMembersExcludesLogicallyRemovedRows(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	repo := &workspaceRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}

	mock.ExpectQuery(`SELECT count\(\*\) FROM "workspace_members" WHERE workspace_id = \$1 AND removed_at IS NULL`).
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`SELECT \* FROM "workspace_members" WHERE workspace_id = \$1 AND removed_at IS NULL ORDER BY created_at ASC LIMIT \$2`).
		WithArgs(int64(9), 20).
		WillReturnRows(sqlmock.NewRows([]string{"id", "workspace_id"}))

	items, total, err := repo.ListMembers(context.Background(), 9, "", "", 0, 20)
	if err != nil {
		t.Fatalf("ListMembers: %v", err)
	}
	if total != 0 || len(items) != 0 {
		t.Fatalf("result = (%d, %d), want empty", total, len(items))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
