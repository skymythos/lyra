package data

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestNotificationOutboxEnqueueBatchIfChangedSerializesComparesAndInsertsEveryPart(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}),
		&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewNotificationOutboxRepo(&Data{primary: db}, log.NewStdLogger(io.Discard))
	event := &biz.OutboxEvent{
		ID: 101, Aggregate: "notification.external",
		AggregateID:   "model_catalog_invalid_rows:2026-08-01:abc",
		Event:         biz.NotifyKindModelCatalogInvalidRows,
		Payload:       json.RawMessage(`{"kind":"model_catalog.invalid_rows"}`),
		NextAttemptAt: time.Now(),
	}
	event2 := *event
	event2.ID = 102
	event2.Payload = json.RawMessage(`{"kind":"model_catalog.invalid_rows","part":2}`)
	lockKey := notificationEventLockKey(event.Aggregate, event.Event)
	if strings.IndexByte(lockKey, 0) >= 0 {
		t.Fatalf("advisory lock key contains PostgreSQL-invalid NUL: %q", lockKey)
	}
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs(lockKey).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT aggregate_id FROM event_outbox`).
		WithArgs(event.Aggregate, event.Event).
		WillReturnRows(sqlmock.NewRows([]string{"aggregate_id"}).AddRow("model_catalog_invalid_rows:2026-08-01:previous"))
	mock.ExpectExec(`INSERT INTO event_outbox[\s\S]*clock_timestamp\(\)`).
		WithArgs(event.ID, event.Aggregate, event.AggregateID, event.Event, []byte(event.Payload),
			event.NextAttemptAt).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO event_outbox[\s\S]*clock_timestamp\(\)`).
		WithArgs(event2.ID, event2.Aggregate, event2.AggregateID, event2.Event, []byte(event2.Payload),
			event2.NextAttemptAt).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	if err := repo.EnqueueBatchIfChanged(context.Background(), []*biz.OutboxEvent{event, &event2}); err != nil {
		t.Fatal(err)
	}

	// A consecutive identical state commits without inserting either part.
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WithArgs(lockKey).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT aggregate_id FROM event_outbox`).
		WithArgs(event.Aggregate, event.Event).
		WillReturnRows(sqlmock.NewRows([]string{"aggregate_id"}).AddRow(event.AggregateID))
	mock.ExpectCommit()
	if err := repo.EnqueueBatchIfChanged(context.Background(), []*biz.OutboxEvent{event, &event2}); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
