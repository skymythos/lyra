package data

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	kratoslog "github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestUsageAggregatorScopesWritesToOwnedWorkspacesAndFencesOlderSnapshots(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewUsageAggregatorRepo(&Data{primary: db}, kratoslog.NewStdLogger(io.Discard))
	day := time.Date(2026, 8, 15, 0, 0, 0, 0, time.UTC)

	mock.ExpectQuery(`(?s)SELECT DISTINCT workspace_id.*SELECT workspace_id, ts, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd FROM personal_usage_records.*SELECT workspace_id, ts, ok, settled, usage_report_schema_version, tool_billing_status, tool_cost_usd FROM enterprise_usage_records.*settled = true.*ORDER BY workspace_id`).
		WithArgs(day, day.Add(24*time.Hour)).
		WillReturnRows(sqlmock.NewRows([]string{"workspace_id"}).AddRow(int64(11)).AddRow(int64(22)))
	workspaceIDs, err := repo.WorkspaceIDsForDay(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if len(workspaceIDs) != 2 || workspaceIDs[0] != 11 || workspaceIDs[1] != 22 {
		t.Fatalf("workspace ids = %v", workspaceIDs)
	}

	mock.ExpectExec(`(?s)INSERT INTO usage_daily_agg.*workspace_id IN \(\$4,\$5\).*WHERE usage_daily_agg.updated_at <= EXCLUDED.updated_at`).
		WithArgs(day, day, day.Add(24*time.Hour), int64(11), int64(22)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	rows, err := repo.AggregateDay(context.Background(), day, workspaceIDs)
	if err != nil {
		t.Fatal(err)
	}
	if rows != 2 {
		t.Fatalf("rows = %d", rows)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUsageAggregatorEmptyOwnershipDoesNotWrite(t *testing.T) {
	repo := &usageAggregatorRepo{}
	rows, err := repo.AggregateDay(context.Background(), time.Now(), nil)
	if err != nil || rows != 0 {
		t.Fatalf("AggregateDay empty = %d, %v", rows, err)
	}
}

func TestUsageAggregatorChunksLargeOwnershipSets(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewUsageAggregatorRepo(&Data{primary: db}, kratoslog.NewStdLogger(io.Discard))
	workspaceIDs := make([]int64, usageAggregationWorkspaceBatch+1)
	for i := range workspaceIDs {
		workspaceIDs[i] = int64(i + 1)
	}
	mock.ExpectExec(`(?s)INSERT INTO usage_daily_agg.*workspace_id IN`).WillReturnResult(sqlmock.NewResult(0, 1000))
	mock.ExpectExec(`(?s)INSERT INTO usage_daily_agg.*workspace_id IN`).WillReturnResult(sqlmock.NewResult(0, 1))

	rows, err := repo.AggregateDay(context.Background(), time.Date(2026, 8, 15, 0, 0, 0, 0, time.UTC), workspaceIDs)
	if err != nil {
		t.Fatal(err)
	}
	if rows != 1001 {
		t.Fatalf("rows = %d", rows)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUsageAggregatorExcludesPreviewRowsWithinOwnedWorkspaces(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewUsageAggregatorRepo(&Data{primary: db}, kratoslog.NewStdLogger(io.Discard))
	day := time.Date(2026, 8, 16, 0, 0, 0, 0, time.UTC)
	mock.ExpectExec(`(?s)INSERT INTO usage_daily_agg.*billing_breakdown.*"preview":true.*workspace_id IN \(\$4\)`).
		WithArgs(day, day, day.Add(24*time.Hour), int64(11)).
		WillReturnResult(sqlmock.NewResult(0, 1))

	rows, err := repo.AggregateDay(context.Background(), day, []int64{11})
	if err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("rows = %d, want 1", rows)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
