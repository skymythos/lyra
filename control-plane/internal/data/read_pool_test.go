package data

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestAnalyticsUsageTableUsesUnifiedTableWithoutMetadataRead(t *testing.T) {
	primary, primaryMock := newReadPoolMock(t)
	analytics, analyticsMock := newReadPoolMock(t)
	data := &Data{primary: primary, analytics: analytics}

	table, err := data.analyticsUsageTable(context.Background())
	if err != nil {
		t.Fatalf("analyticsUsageTable: %v", err)
	}
	if table != "usage_records" {
		t.Fatalf("table = %q, want usage_records", table)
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
	if err := repo.filteredEvents(context.Background(), nil, biz.AuditQuery{}).Count(&count).Error; err != nil {
		t.Fatalf("count audit history: %v", err)
	}
	if count != 0 {
		t.Fatalf("count = %d, want 0", count)
	}
	assertReadPoolExpectations(t, analyticsMock, primaryMock)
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

func assertReadPoolExpectations(t *testing.T, mocks ...sqlmock.Sqlmock) {
	t.Helper()
	for _, mock := range mocks {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatal(err)
		}
	}
}
