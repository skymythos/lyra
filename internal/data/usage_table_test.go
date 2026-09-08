package data

import (
	"context"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestBillingExportUsageLockStartUsesWorkspaceCreationBoundary(t *testing.T) {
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
	requestedStart := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	createdAt := time.Date(2026, 7, 23, 8, 30, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT "type","created_at" FROM "workspaces"`).
		WithArgs(int64(42), 1).
		WillReturnRows(sqlmock.NewRows([]string{"type", "created_at"}).AddRow(biz.WorkspaceTypePersonal, createdAt))

	table, lockStart, err := billingExportUsageTableAndLockStart(
		db, 42, requestedStart, time.Date(2026, 7, 25, 0, 0, 0, 0, time.UTC),
	)
	if err != nil {
		t.Fatal(err)
	}
	if table != "personal_usage_records" {
		t.Fatalf("table = %q", table)
	}
	if !lockStart.Equal(createdAt) {
		t.Fatalf("lockStart = %s, want workspace creation %s", lockStart, createdAt)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestBillingExportUsageLockStartPreservesPostCreationRequestBoundary(t *testing.T) {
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
	createdAt := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	requestedStart := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT "type","created_at" FROM "workspaces"`).
		WithArgs(int64(43), 1).
		WillReturnRows(sqlmock.NewRows([]string{"type", "created_at"}).AddRow(biz.WorkspaceTypeEnterprise, createdAt))

	table, lockStart, err := billingExportUsageTableAndLockStart(
		db, 43, requestedStart, time.Date(2026, 7, 25, 0, 0, 0, 0, time.UTC),
	)
	if err != nil {
		t.Fatal(err)
	}
	if table != "enterprise_usage_records" {
		t.Fatalf("table = %q", table)
	}
	if !lockStart.Equal(requestedStart) {
		t.Fatalf("lockStart = %s, want requested start %s", lockStart, requestedStart)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestBillingExportUsageLockStartClampsToRetentionWithoutChangingRequestedPeriod(t *testing.T) {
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
	requestedStart := time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC)
	asOf := time.Date(2026, 7, 25, 12, 0, 0, 0, time.UTC)
	wantCutoff := time.Date(2026, 5, 26, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT "type","created_at" FROM "workspaces"`).
		WithArgs(int64(44), 1).
		WillReturnRows(sqlmock.NewRows([]string{"type", "created_at"}).
			AddRow(biz.WorkspaceTypePersonal, time.Date(2025, 4, 23, 0, 0, 0, 0, time.UTC)))

	table, lockStart, err := billingExportUsageTableAndLockStart(db, 44, requestedStart, asOf)
	if err != nil {
		t.Fatal(err)
	}
	if table != "personal_usage_records" {
		t.Fatalf("table = %q", table)
	}
	if !lockStart.Equal(wantCutoff) {
		t.Fatalf("lockStart = %s, want retention cutoff %s", lockStart, wantCutoff)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestBillingExportCreateTreatsMissingPartitionsAsEmptyPostgres(t *testing.T) {
	dsn := os.Getenv("PLATFORM_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required for PostgreSQL integration")
	}
	db, err := gorm.Open(postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	schema := fmt.Sprintf("billing_export_missing_partition_test_%d", time.Now().UnixNano())
	if err := db.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("SET search_path TO " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = db.Exec("SET search_path TO public").Error
		_ = db.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE").Error
	})
	if err := db.Exec(`
		CREATE TABLE workspaces (
			id bigint PRIMARY KEY,
			type text NOT NULL,
			created_at timestamptz NOT NULL
		);
		CREATE TABLE personal_usage_records (
			ts timestamptz NOT NULL
		) PARTITION BY RANGE (ts);
		CREATE TABLE billing_export_jobs
			(LIKE public.billing_export_jobs INCLUDING ALL);
		INSERT INTO workspaces (id, type, created_at)
		VALUES (42, 'personal', '2025-04-23T08:30:00Z')
	`).Error; err != nil {
		t.Fatal(err)
	}
	start := time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC)
	job := &biz.BillingExportJob{
		ID: 1, WorkspaceID: 42, RequestedByUserID: 7,
		PeriodType: "month", Period: "2025-04", Timezone: "UTC",
		RangeStart: start, RangeEnd: start.AddDate(0, 1, 0),
		Status: biz.BillingExportQueued, FileName: "billing.xlsx",
		RequestedAt: time.Now().UTC(), QueuedAt: time.Now().UTC(),
	}
	repo := NewBillingExportRepo(&Data{primary: db}, log.NewStdLogger(io.Discard))
	if err := repo.Create(context.Background(), job); err != nil {
		t.Fatalf("missing partitions must be treated as empty data: %v", err)
	}
	if err := db.Model(&BillingExportJob{}).Where("id = ?", job.ID).
		Updates(map[string]any{"status": biz.BillingExportFailed, "error_reason": "retry"}).Error; err != nil {
		t.Fatal(err)
	}
	retried, err := repo.Retry(context.Background(), job.WorkspaceID, job.RequestedByUserID, job.ID, "", nil)
	if err != nil {
		t.Fatalf("retry with missing partitions: %v", err)
	}
	if retried == nil || retried.Status != biz.BillingExportQueued {
		t.Fatalf("retried job = %#v", retried)
	}
	if err := db.Model(&BillingExportJob{}).Where("id = ?", job.ID).
		Updates(map[string]any{"status": biz.BillingExportRunning, "attempt": 1}).Error; err != nil {
		t.Fatal(err)
	}
	summaries, details, failures, dataAsOf, err := repo.Materialize(
		context.Background(), job.ID, job.WorkspaceID, 1, job.RangeStart, job.RangeEnd,
	)
	if err != nil {
		t.Fatalf("materialize missing partitions as empty data: %v", err)
	}
	if len(summaries) != 0 || len(details) != 0 || len(failures) != 0 || dataAsOf.IsZero() {
		t.Fatalf("materialized summaries=%d details=%d failures=%d dataAsOf=%s",
			len(summaries), len(details), len(failures), dataAsOf)
	}
}

func TestEmptyUsageRangeSkipsLocksRetentionAndPartitionChecks(t *testing.T) {
	oldEnd := time.Date(2025, 1, 1, 10, 0, 0, 0, time.UTC)
	starts := []time.Time{
		oldEnd,
		oldEnd.Add(2 * time.Hour),
		oldEnd.Add(26 * time.Hour),
	}
	for _, start := range starts {
		if err := acquireUsageRangeLocks(nil, "personal_usage_records", start, oldEnd); err != nil {
			t.Fatalf("lock empty range %s..%s: %v", start, oldEnd, err)
		}
		if err := validateUsageRangeAvailable(nil, "personal_usage_records", start, oldEnd, time.Now().UTC()); err != nil {
			t.Fatalf("validate empty retained range %s..%s: %v", start, oldEnd, err)
		}
		if err := validateUsageRangeAttached(nil, "personal_usage_records", start, oldEnd); err != nil {
			t.Fatalf("validate empty attached range %s..%s: %v", start, oldEnd, err)
		}
	}
}
