package data

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

func TestAdjustBalanceUpdatesExactAndLegacyBalancesAndEnqueuesAdmissionRefreshAtomically(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingRepo{data: &Data{primary: db}, log: log.NewHelper(log.DefaultLogger)}

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "wallets".*FOR UPDATE`).
		WithArgs(int64(42), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"workspace_id", "balance_usd", "refundable_balance_usd", "credit_limit_usd", "currency", "version",
		}).AddRow(int64(42), "10.125", "3", "5", "USD", 7))
	mock.ExpectExec(`UPDATE "wallets" SET .*"balance_usd"=.*"balance_usd_cents"=.*"updated_at"=.*"version"=`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectWalletBalanceEvent(mock, 42, "10")
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(99)))
	mock.ExpectCommit()

	change, err := repo.AdjustBalance(context.Background(), 42, "-0.125", "manual correction")
	if err != nil {
		t.Fatal(err)
	}
	if change.BeforeUSD != "10.125" || change.AfterUSD != "10" {
		t.Fatalf("change = %+v", change)
	}
	if change.Wallet == nil || change.Wallet.BalanceUSD != "10" || change.Wallet.RefundableBalanceUSD != "2.875" {
		t.Fatalf("wallet = %+v", change.Wallet)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPositiveManualAdjustmentDoesNotIncreaseRefundableBalance(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingRepo{data: &Data{primary: db}, log: log.NewHelper(log.DefaultLogger)}

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "wallets".*FOR UPDATE`).
		WithArgs(int64(42), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"workspace_id", "balance_usd", "refundable_balance_usd", "credit_limit_usd", "currency", "version",
		}).AddRow(int64(42), "10", "3", "0", "USD", 7))
	mock.ExpectExec(`UPDATE "wallets" SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	expectWalletBalanceEvent(mock, 42, "15")
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(99)))
	mock.ExpectCommit()

	change, err := repo.AdjustBalance(context.Background(), 42, "5", "manual grant")
	if err != nil {
		t.Fatal(err)
	}
	if change.AfterUSD != "15" || change.Wallet == nil || change.Wallet.RefundableBalanceUSD != "3" {
		t.Fatalf("change = %+v", change)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAdjustBalanceRollsBackWalletUpdateWhenAdmissionOutboxFails(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingRepo{data: &Data{primary: db}, log: log.NewHelper(log.DefaultLogger)}
	outboxErr := errors.New("outbox unavailable")

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "wallets".*FOR UPDATE`).
		WithArgs(int64(42), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"workspace_id", "balance_usd", "refundable_balance_usd", "credit_limit_usd", "currency", "version",
		}).AddRow(int64(42), "10", "3", "0", "USD", 7))
	mock.ExpectExec(`UPDATE "wallets" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectWalletBalanceEvent(mock, 42, "11")
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).WillReturnError(outboxErr)
	mock.ExpectRollback()

	change, err := repo.AdjustBalance(context.Background(), 42, "1", "manual correction")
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
