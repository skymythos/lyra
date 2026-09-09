package data

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

func TestApplyTopupRefundDebitsWalletAndEnqueuesAdmissionRefresh(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingRepo{data: &Data{primary: db}, log: log.NewHelper(log.DefaultLogger)}

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "topup_sessions" WHERE id = \$1 ORDER BY "topup_sessions"\."id" LIMIT \$2 FOR UPDATE`).
		WithArgs(int64(55), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "amount_usd_cents", "refunded_usd_cents", "status", "stripe_session_id",
		}).AddRow(int64(55), int64(7), int64(1000), int64(0), "posted", "cs_refund"))
	mock.ExpectQuery(`SELECT count\(\*\) FROM "billing_records" WHERE`).
		WithArgs("refund", "stripe", "re_actual").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectExec(`UPDATE "topup_sessions" SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "wallets" SET`).WillReturnResult(sqlmock.NewResult(0, 1))
	expectWalletBalanceEvent(mock, 7, "5.75")
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(66)))
	mock.ExpectQuery(`INSERT INTO "billing_records"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(66)))
	mock.ExpectCommit()

	applied, err := repo.ApplyTopupRefund(context.Background(), 55, 66, &biz.TopupRefund{
		RefundID: "re_actual", ChargeID: "ch_actual", PaymentIntentID: "pi_actual",
		SessionID: "cs_refund", AmountUsdCents: 425, Currency: "usd", Status: "succeeded",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !applied {
		t.Fatal("applied = false")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyTopupRefundDuplicateIsNoop(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingRepo{data: &Data{primary: db}, log: log.NewHelper(log.DefaultLogger)}

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "topup_sessions" WHERE id = \$1 ORDER BY "topup_sessions"\."id" LIMIT \$2 FOR UPDATE`).
		WithArgs(int64(55), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "amount_usd_cents", "refunded_usd_cents", "status",
		}).AddRow(int64(55), int64(7), int64(1000), int64(425), "posted"))
	mock.ExpectQuery(`SELECT count\(\*\) FROM "billing_records" WHERE`).
		WithArgs("refund", "stripe", "re_actual").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectCommit()

	applied, err := repo.ApplyTopupRefund(context.Background(), 55, 67, &biz.TopupRefund{
		RefundID: "re_actual", ChargeID: "ch_actual", PaymentIntentID: "pi_actual",
		SessionID: "cs_refund", AmountUsdCents: 425, Currency: "usd", Status: "succeeded",
	})
	if err != nil {
		t.Fatal(err)
	}
	if applied {
		t.Fatal("duplicate applied = true")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPostTopupEnqueuesWorkspaceAdmissionRefreshInTransaction(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingRepo{data: &Data{primary: db}, log: log.NewHelper(log.DefaultLogger)}

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "topup_sessions" WHERE id = \$1 ORDER BY "topup_sessions"\."id" LIMIT \$2 FOR UPDATE`).
		WithArgs(int64(55), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "amount_usd_cents", "status", "stripe_session_id",
		}).AddRow(int64(55), int64(7), int64(1000), "pending", "cs_test_balance"))
	mock.ExpectExec(`UPDATE "topup_sessions" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "wallets" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectWalletBalanceEvent(mock, 7, "10")
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(66)))
	mock.ExpectQuery(`INSERT INTO "billing_records"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(66)))
	mock.ExpectCommit()

	posted, err := repo.PostTopup(context.Background(), 55, 66)
	if err != nil {
		t.Fatalf("PostTopup: %v", err)
	}
	if !posted {
		t.Fatal("PostTopup posted=false, want true")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPostTopupRollsBackWhenAdmissionEventCannotBeWritten(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingRepo{data: &Data{primary: db}, log: log.NewHelper(log.DefaultLogger)}
	outboxErr := errors.New("outbox unavailable")

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "topup_sessions" WHERE id = \$1 ORDER BY "topup_sessions"\."id" LIMIT \$2 FOR UPDATE`).
		WithArgs(int64(55), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "amount_usd_cents", "status", "stripe_session_id",
		}).AddRow(int64(55), int64(7), int64(1000), "pending", "cs_test_balance"))
	mock.ExpectExec(`UPDATE "topup_sessions" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "wallets" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectWalletBalanceEvent(mock, 7, "10")
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).WillReturnError(outboxErr)
	mock.ExpectRollback()

	posted, err := repo.PostTopup(context.Background(), 55, 66)
	if !errors.Is(err, outboxErr) {
		t.Fatalf("PostTopup error=%v, want %v", err, outboxErr)
	}
	if posted {
		t.Fatal("PostTopup posted=true after rolled-back transaction")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestPostTopupIdempotentNoopDoesNotDuplicateAdmissionEvent(t *testing.T) {
	db, mock := newGatewaySettlementMock(t)
	repo := &billingRepo{data: &Data{primary: db}, log: log.NewHelper(log.DefaultLogger)}

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "topup_sessions" WHERE id = \$1 ORDER BY "topup_sessions"\."id" LIMIT \$2 FOR UPDATE`).
		WithArgs(int64(55), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "amount_usd_cents", "status", "stripe_session_id",
		}).AddRow(int64(55), int64(7), int64(1000), "posted", "cs_test_balance"))
	mock.ExpectCommit()

	posted, err := repo.PostTopup(context.Background(), 55, 67)
	if err != nil {
		t.Fatalf("PostTopup: %v", err)
	}
	if posted {
		t.Fatal("PostTopup posted=true, want idempotent no-op")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
