package data

import (
	"context"
	"database/sql/driver"
	"io"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	kratoslog "github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type timeNear struct {
	want  time.Time
	delta time.Duration
}

func (m timeNear) Match(value driver.Value) bool {
	got, ok := value.(time.Time)
	return ok && got.Sub(m.want) >= -m.delta && got.Sub(m.want) <= m.delta
}

func newNotificationSQLMock(t *testing.T) (*gorm.DB, sqlmock.Sqlmock) {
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
	return db, mock
}

func TestNotificationListKeepsUnreadAndOnlyRecentlyRead(t *testing.T) {
	db, mock := newNotificationSQLMock(t)
	repo := NewNotificationRepo(&Data{primary: db}, kratoslog.NewStdLogger(io.Discard))
	visible := `\(\(is_read = false OR \(is_read = true AND read_at >= \$2\)\)\)`
	cutoffArg := timeNear{want: time.Now().Add(-time.Hour), delta: time.Second}
	mock.ExpectQuery(`SELECT count\(\*\) FROM "notifications" WHERE user_id = \$1 AND `+visible).
		WithArgs(int64(10), cutoffArg).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`SELECT \* FROM "notifications" WHERE user_id = \$1 AND `+visible+` ORDER BY created_at DESC LIMIT \$3`).
		WithArgs(int64(10), cutoffArg, 20).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	if _, _, err := repo.List(context.Background(), 10, false, 0, 20); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGCNotificationsDeletesAllNotificationsOlderThanThreeDays(t *testing.T) {
	db, mock := newNotificationSQLMock(t)
	repo := NewGCRepo(&Data{primary: db}, kratoslog.NewStdLogger(io.Discard))
	createdBefore := time.Date(2026, 7, 21, 12, 0, 0, 0, time.UTC)
	mock.ExpectBegin()
	mock.ExpectExec(`DELETE FROM "notifications" WHERE created_at < \$1`).
		WithArgs(createdBefore).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	removed, err := repo.GCNotifications(context.Background(), createdBefore)
	if err != nil || removed != 2 {
		t.Fatalf("GCNotifications = %d, %v", removed, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
