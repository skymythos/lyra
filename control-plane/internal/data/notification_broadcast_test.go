package data

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestNotificationBroadcastWritesRecipientsAndExternalEventAtomically(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewNotificationRepo(&Data{primary: db}, log.DefaultLogger).(*notificationRepo)
	template := &biz.Notification{Kind: "system_announcement", Severity: "info", Title: json.RawMessage(`{"zh":"公告"}`), Body: json.RawMessage(`{"zh":"正文"}`)}
	external := &biz.OutboxEvent{ID: 99, Aggregate: "notification.external", AggregateID: "retry-safe-id", Event: "system.announcement", Payload: json.RawMessage(`{"kind":"system.announcement"}`)}

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs("retry-safe-id").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO notification_broadcasts`).WithArgs("retry-safe-id").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT "id" FROM "users"`).WithArgs("active").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(10).AddRow(20))
	mock.ExpectQuery(`INSERT INTO "notifications"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1).AddRow(2))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(99))
	mock.ExpectCommit()

	userIDs, created, err := repo.Broadcast(context.Background(), "retry-safe-id", template, external)
	if err != nil || !created || len(userIDs) != 2 {
		t.Fatalf("Broadcast = ids %v, created %v, err %v", userIDs, created, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestNotificationBroadcastWithNoUsersStillDedupesRetry(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewNotificationRepo(&Data{primary: db}, log.DefaultLogger).(*notificationRepo)
	template := &biz.Notification{Kind: "system_announcement", Severity: "info", Title: json.RawMessage(`{"zh":"公告"}`), Body: json.RawMessage(`{"zh":"正文"}`)}
	external := &biz.OutboxEvent{ID: 99, Aggregate: "notification.external", AggregateID: "empty-audience", Event: "system.announcement", Payload: json.RawMessage(`{}`)}

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs("empty-audience").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO notification_broadcasts`).WithArgs("empty-audience").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT "id" FROM "users"`).WithArgs("active").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(99))
	mock.ExpectCommit()
	_, created, err := repo.Broadcast(context.Background(), "empty-audience", template, external)
	if err != nil || !created {
		t.Fatalf("first Broadcast = created %v, err %v", created, err)
	}

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs("empty-audience").WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO notification_broadcasts`).WithArgs("empty-audience").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(`SELECT "user_id" FROM "notifications"`).WithArgs("system_announcement", "empty-audience").WillReturnRows(sqlmock.NewRows([]string{"user_id"}))
	mock.ExpectCommit()
	_, created, err = repo.Broadcast(context.Background(), "empty-audience", template, external)
	if err != nil || created {
		t.Fatalf("retry Broadcast = created %v, err %v", created, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
