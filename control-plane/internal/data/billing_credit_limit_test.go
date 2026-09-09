package data

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

func TestSetCreditLimitUpdatesWalletAndEnqueuesAdmissionRefreshAtomically(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingRepo{data: &Data{primary: db}, log: log.NewHelper(log.DefaultLogger)}

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "wallets".*FOR UPDATE`).
		WithArgs(int64(42), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"workspace_id", "credit_limit_usd",
		}).AddRow(int64(42), "5.25"))
	mock.ExpectExec(`UPDATE "wallets" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(99)))
	mock.ExpectCommit()

	change, err := repo.SetCreditLimit(context.Background(), 42, "10.5", "annual review")
	if err != nil {
		t.Fatal(err)
	}
	if change.BeforeUSD != "5.25" || change.AfterUSD != "10.5" {
		t.Fatalf("change = %+v", change)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSetCreditLimitRollsBackWalletUpdateWhenAdmissionOutboxFails(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingRepo{data: &Data{primary: db}, log: log.NewHelper(log.DefaultLogger)}
	outboxErr := errors.New("outbox unavailable")

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "wallets".*FOR UPDATE`).
		WithArgs(int64(42), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"workspace_id", "credit_limit_usd",
		}).AddRow(int64(42), "5.25"))
	mock.ExpectExec(`UPDATE "wallets" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).WillReturnError(outboxErr)
	mock.ExpectRollback()

	change, err := repo.SetCreditLimit(context.Background(), 42, "10.5", "annual review")
	if !errors.Is(err, outboxErr) {
		t.Fatalf("error = %v, want %v", err, outboxErr)
	}
	if change != nil {
		t.Fatalf("change = %+v after rolled-back transaction", change)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
