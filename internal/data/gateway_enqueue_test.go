package data

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestGatewayEnqueueLocksAndRevalidatesUsageDay(t *testing.T) {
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
	repo := &gatewayRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	ts := stableUsageTestTime()
	day := utcDay(ts)

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(usageDayLockKey("personal_usage_records", day)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT EXISTS \(`).
		WithArgs("personal_usage_records", "personal_usage_records_"+day.Format("20060102")).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectCommit()

	err = repo.EnqueueUsage(context.Background(), &biz.OutboxEvent{
		ID:            1,
		Aggregate:     "usage",
		AggregateID:   "req-1",
		Event:         "usage.reported",
		Payload:       []byte(`{"RequestID":"req-1"}`),
		NextAttemptAt: ts,
		WorkspaceType: biz.WorkspaceTypePersonal,
		UsageTs:       ts,
	})
	if err != nil {
		t.Fatalf("EnqueueUsage: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGatewayEnqueueRejectsExpiredDayAfterLock(t *testing.T) {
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
	repo := &gatewayRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	ts := stableUsageTestTime().AddDate(0, 0, -(biz.PersonalUsageRetentionDays + 1))

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(usageDayLockKey("personal_usage_records", ts)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	err = repo.EnqueueUsage(context.Background(), &biz.OutboxEvent{
		WorkspaceType: biz.WorkspaceTypePersonal,
		UsageTs:       ts,
	})
	if err != biz.ErrUsageOutsideRetention {
		t.Fatalf("EnqueueUsage error = %v, want ErrUsageOutsideRetention", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGatewayEnqueueBatchRejectsExpiredItemAndCommitsCurrentItem(t *testing.T) {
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
	repo := &gatewayRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	now := stableUsageTestTime()
	expired := now.AddDate(0, 0, -(biz.PersonalUsageRetentionDays + 1))
	currentDay := utcDay(now)

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(usageDayLockKey("personal_usage_records", expired)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(usageDayLockKey("personal_usage_records", currentDay)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT EXISTS \(`).
		WithArgs("personal_usage_records", "personal_usage_records_"+currentDay.Format("20060102")).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(2))
	mock.ExpectCommit()

	errs, err := repo.EnqueueUsageBatch(context.Background(), []*biz.OutboxEvent{
		usageOutboxTestEvent(1, "expired", expired),
		usageOutboxTestEvent(2, "current", now),
	})
	if err != nil {
		t.Fatalf("EnqueueUsageBatch: %v", err)
	}
	if len(errs) != 2 || errs[0] != biz.ErrUsageOutsideRetention || errs[1] != nil {
		t.Fatalf("item errors = %#v", errs)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGatewayEnqueueBatchLocksDayOnceAndUsesOneInsert(t *testing.T) {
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
	repo := &gatewayRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	ts := stableUsageTestTime()
	day := utcDay(ts)

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(usageDayLockKey("personal_usage_records", day)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT EXISTS \(`).
		WithArgs("personal_usage_records", "personal_usage_records_"+day.Format("20060102")).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`INSERT INTO "event_outbox".*VALUES.*\),\(`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1).AddRow(2))
	mock.ExpectCommit()

	errs, err := repo.EnqueueUsageBatch(context.Background(), []*biz.OutboxEvent{
		usageOutboxTestEvent(1, "req-1", ts),
		usageOutboxTestEvent(2, "req-2", ts.Add(time.Minute)),
	})
	if err != nil {
		t.Fatalf("EnqueueUsageBatch: %v", err)
	}
	if len(errs) != 2 || errs[0] != nil || errs[1] != nil {
		t.Fatalf("item errors = %#v", errs)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGatewayEnqueueBatchRollsBackAllValidItemsOnInsertFailure(t *testing.T) {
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
	repo := &gatewayRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	ts := stableUsageTestTime()
	day := utcDay(ts)
	insertErr := errors.New("postgres unavailable")

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(usageDayLockKey("personal_usage_records", day)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT EXISTS \(`).
		WithArgs("personal_usage_records", "personal_usage_records_"+day.Format("20060102")).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`INSERT INTO "event_outbox".*VALUES.*\),\(`).WillReturnError(insertErr)
	mock.ExpectRollback()

	itemErrs, err := repo.EnqueueUsageBatch(context.Background(), []*biz.OutboxEvent{
		usageOutboxTestEvent(1, "req-1", ts),
		usageOutboxTestEvent(2, "req-2", ts.Add(time.Minute)),
	})
	if !errors.Is(err, insertErr) {
		t.Fatalf("EnqueueUsageBatch error = %v, want %v", err, insertErr)
	}
	if len(itemErrs) != 2 || itemErrs[0] != nil || itemErrs[1] != nil {
		t.Fatalf("item errors = %#v", itemErrs)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestGatewayEnqueueBatchDoesNotAcknowledgeCommitFailure(t *testing.T) {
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
	repo := &gatewayRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	ts := stableUsageTestTime()
	day := utcDay(ts)
	commitErr := errors.New("postgres commit failed")

	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(usageDayLockKey("personal_usage_records", day)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT EXISTS \(`).
		WithArgs("personal_usage_records", "personal_usage_records_"+day.Format("20060102")).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectCommit().WillReturnError(commitErr)

	itemErrs, err := repo.EnqueueUsageBatch(context.Background(), []*biz.OutboxEvent{
		usageOutboxTestEvent(1, "req-commit-failed", ts),
	})
	if !errors.Is(err, commitErr) {
		t.Fatalf("EnqueueUsageBatch error = %v, want %v", err, commitErr)
	}
	if len(itemErrs) != 1 || itemErrs[0] != nil {
		t.Fatalf("item errors = %#v", itemErrs)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func usageOutboxTestEvent(id int64, requestID string, ts time.Time) *biz.OutboxEvent {
	return &biz.OutboxEvent{
		ID: id, Aggregate: "usage", AggregateID: requestID, Event: "usage.reported",
		Payload: []byte(`{"RequestID":"` + requestID + `"}`), NextAttemptAt: ts,
		WorkspaceType: biz.WorkspaceTypePersonal, UsageTs: ts,
	}
}

func stableUsageTestTime() time.Time {
	return utcDay(time.Now().UTC()).Add(12 * time.Hour)
}
