package data

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	kratoslog "github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestCreateDebouncedSerializesCheckAndInsert(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewNotificationRepo(&Data{primary: db}, kratoslog.NewStdLogger(io.Discard))
	now := time.Date(2026, 8, 15, 12, 0, 0, 0, time.UTC)
	n := &biz.Notification{
		ID: 101, UserID: 7, WorkspaceID: 9, SourceRef: "subscription_expiring:9:1780000000",
		Kind: "subscription_expiring", Severity: "warn", Title: []byte(`{"en":"Soon"}`), Body: []byte(`{}`), CreatedAt: now,
	}

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs("notification:7:9:subscription_expiring").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT count\(\*\) FROM "notifications"`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`INSERT INTO "notifications"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(101)))
	mock.ExpectCommit()

	created, err := repo.CreateDebounced(context.Background(), n, now.Add(-72*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !created {
		t.Fatal("notification was not created")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCreateDebouncedSkipsRecentNotification(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewNotificationRepo(&Data{primary: db}, kratoslog.NewStdLogger(io.Discard))
	n := &biz.Notification{ID: 102, UserID: 7, WorkspaceID: 9, Kind: "subscription_expiring", Severity: "warn"}

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT count\(\*\) FROM "notifications"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectCommit()

	created, err := repo.CreateDebounced(context.Background(), n, time.Now().Add(-72*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if created {
		t.Fatal("recent notification must not be inserted")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
