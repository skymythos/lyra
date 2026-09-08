package data

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestBalanceAlertMailerQueuesOnceWithinDedupeWindow(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	mailer := NewBalanceAlertMailer(&Data{primary: db}, configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"))
	alert := biz.BalanceAlert{WorkspaceID: 2, WorkspaceLabel: "Alice", UserID: 30, Email: "alice@example.com", BalanceUsdCents: 100, BalanceAlertUsdCents: 500}

	mock.ExpectBegin()
	mock.ExpectExec(`INSERT INTO email_dedupe`).WithArgs("low_balance:2:30", sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectCommit()
	queued, err := mailer.QueueLowBalance(context.Background(), alert)
	if err != nil || !queued {
		t.Fatalf("first queue = %v, %v", queued, err)
	}

	mock.ExpectBegin()
	mock.ExpectExec(`INSERT INTO email_dedupe`).WithArgs("low_balance:2:30", sqlmock.AnyArg()).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()
	queued, err = mailer.QueueLowBalance(context.Background(), alert)
	if err != nil || queued {
		t.Fatalf("deduped queue = %v, %v", queued, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
