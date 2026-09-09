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

func TestAnalyticsUsageTableUsesReplicaMetadataWithoutPrimaryRead(t *testing.T) {
	primary, primaryMock := newReadPoolMock(t)
	analytics, analyticsMock := newReadPoolMock(t)
	data := &Data{primary: primary, analytics: analytics}

	expectWorkspaceType(analyticsMock, 41, biz.WorkspaceTypeEnterprise)
	table, err := data.analyticsUsageTable(context.Background(), 41)
	if err != nil {
		t.Fatalf("analyticsUsageTable: %v", err)
	}
	if table != "enterprise_usage_records" {
		t.Fatalf("table = %q, want enterprise_usage_records", table)
	}
	assertReadPoolExpectations(t, analyticsMock, primaryMock)
}

func TestAnalyticsUsageTableFallsBackToPrimaryForUnreplicatedWorkspace(t *testing.T) {
	primary, primaryMock := newReadPoolMock(t)
	analytics, analyticsMock := newReadPoolMock(t)
	data := &Data{primary: primary, analytics: analytics}

	analyticsMock.ExpectQuery(`SELECT "type" FROM "workspaces" WHERE id = \$1 LIMIT \$2`).
		WithArgs(int64(42), 1).
		WillReturnRows(sqlmock.NewRows([]string{"type"}))
	expectWorkspaceType(primaryMock, 42, biz.WorkspaceTypePersonal)

	table, err := data.analyticsUsageTable(context.Background(), 42)
	if err != nil {
		t.Fatalf("analyticsUsageTable: %v", err)
	}
	if table != "personal_usage_records" {
		t.Fatalf("table = %q, want personal_usage_records", table)
	}
	assertReadPoolExpectations(t, analyticsMock, primaryMock)
}

func TestAuditHistoryQueryUsesAnalyticsPool(t *testing.T) {
	primary, primaryMock := newReadPoolMock(t)
	analytics, analyticsMock := newReadPoolMock(t)
	repo := &auditRepo{data: &Data{primary: primary, analytics: analytics}}

	analyticsMock.ExpectQuery(`SELECT count\(\*\) FROM audit_events AS ae`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))

	var count int64
	if err := repo.filteredEvents(context.Background(), 7, nil, biz.AuditQuery{}).Count(&count).Error; err != nil {
		t.Fatalf("count audit history: %v", err)
	}
	if count != 0 {
		t.Fatalf("count = %d, want 0", count)
	}
	assertReadPoolExpectations(t, analyticsMock, primaryMock)
}

func TestAuditPolicyReadStaysOnPrimaryPool(t *testing.T) {
	primary, primaryMock := newReadPoolMock(t)
	analytics, analyticsMock := newReadPoolMock(t)
	repo := &auditRepo{data: &Data{primary: primary, analytics: analytics}}
	now := time.Date(2026, 8, 2, 0, 0, 0, 0, time.UTC)

	primaryMock.ExpectQuery(`SELECT \* FROM "workspace_audit_policies" WHERE workspace_id = \$1`).
		WithArgs(int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"workspace_id", "enabled", "retention_days", "version", "updated_by_member_id", "updated_at",
		}).AddRow(int64(7), true, 14, 3, int64(11), now))

	policy, err := repo.GetPolicy(context.Background(), 7)
	if err != nil {
		t.Fatalf("GetPolicy: %v", err)
	}
	if policy == nil || policy.RetentionDays != 14 || policy.Version != 3 {
		t.Fatalf("policy = %+v", policy)
	}
	assertReadPoolExpectations(t, primaryMock, analyticsMock)
}

func newReadPoolMock(t *testing.T) (*gorm.DB, sqlmock.Sqlmock) {
	t.Helper()
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{
		Conn:                 sqlDB,
		PreferSimpleProtocol: true,
	}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	return db, mock
}

func expectWorkspaceType(mock sqlmock.Sqlmock, workspaceID int64, workspaceType string) {
	mock.ExpectQuery(`SELECT "type" FROM "workspaces" WHERE id = \$1 LIMIT \$2`).
		WithArgs(workspaceID, 1).
		WillReturnRows(sqlmock.NewRows([]string{"type"}).AddRow(workspaceType))
}

func assertReadPoolExpectations(t *testing.T, mocks ...sqlmock.Sqlmock) {
	t.Helper()
	for _, mock := range mocks {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
}
