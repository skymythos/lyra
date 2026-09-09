//go:build integration

package data

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func TestApplyTopupRefundPostgresEndToEnd(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Fatal("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	silent := gormlogger.Default.LogMode(gormlogger.Silent)
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: silent})
	if err != nil {
		t.Fatal(err)
	}
	schema := "topup_refund_" + time.Now().UTC().Format("20060102150405_000000000")
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })
	db, err := gorm.Open(postgres.Open(withSearchPath(t, dsn, schema)), &gorm.Config{Logger: silent})
	if err != nil {
		t.Fatal(err)
	}
	schemaSQL, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(schemaSQL)).Error; err != nil {
		t.Fatalf("apply canonical schema: %v", err)
	}
	for _, statement := range []string{
		`INSERT INTO users (id,email,email_normalized,password_hash,name) VALUES (1,'refund@test.local','refund@test.local','x','Refund')`,
		`INSERT INTO workspaces (id,type,label,owner_user_id,settings) VALUES (2,'personal','Refund',1,'{}')`,
		`INSERT INTO wallets (workspace_id,balance_usd_cents,balance_usd,refundable_balance_usd) VALUES (2,1250,12.5,10)`,
		`INSERT INTO topup_sessions (id,workspace_id,stripe_session_id,amount_usd_cents,billing_email,status) VALUES (55,2,'cs_refund',2000,'refund@test.local','posted')`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	repo := &billingRepo{data: &Data{primary: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	refund := &biz.TopupRefund{RefundID: "re_actual", ChargeID: "ch_actual", PaymentIntentID: "pi_actual", SessionID: "cs_refund", AmountUsdCents: 425, Currency: "usd", Status: "succeeded"}

	applied, err := repo.ApplyTopupRefund(context.Background(), 55, 66, refund)
	if err != nil || !applied {
		t.Fatalf("first refund = (%t, %v)", applied, err)
	}
	applied, err = repo.ApplyTopupRefund(context.Background(), 55, 67, refund)
	if err != nil || applied {
		t.Fatalf("duplicate refund = (%t, %v)", applied, err)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM wallets WHERE workspace_id = 2 AND balance_usd_cents = 825 AND balance_usd = 8.25 AND refundable_balance_usd = 5.75`, 1)
	assertSQLCount(t, db, `SELECT count(*) FROM topup_sessions WHERE id = 55 AND refunded_usd_cents = 425`, 1)
	assertSQLCount(t, db, `SELECT count(*) FROM billing_records WHERE type = 'refund' AND amount_usd_cents = -425 AND source_ref = 're_actual'`, 1)
	assertSQLCount(t, db, `SELECT count(*) FROM wallet_balance_events WHERE workspace_id = 2 AND kind = 'refund' AND delta_usd = -4.25 AND source_ref = 're_actual'`, 1)
	assertSQLCount(t, db, `SELECT count(*) FROM event_outbox WHERE aggregate = 'wallet_admission' AND aggregate_id = '2'`, 1)

	_, err = repo.ReserveTopupRefund(context.Background(), &biz.TopupRefundRequest{RequestID: "admin-refund-too-large", WorkspaceID: 2, PaymentID: 55, AmountUsdCents: 600, Reason: "不得使用手工额度"})
	if err == nil {
		t.Fatal("refund above paid-fund balance error = nil")
	}
	assertSQLCount(t, db, `SELECT count(*) FROM wallets WHERE workspace_id = 2 AND balance_usd = 8.25`, 1)

	reserved, err := repo.ReserveTopupRefund(context.Background(), &biz.TopupRefundRequest{RequestID: "admin-refund-request-1", WorkspaceID: 2, PaymentID: 55, AmountUsdCents: 500, Reason: "重复充值"})
	if err != nil || reserved.Status != "reserved" {
		t.Fatalf("reserve admin refund = (%#v, %v)", reserved, err)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM wallets WHERE workspace_id = 2 AND balance_usd = 3.25 AND refundable_balance_usd = 0.75`, 1)
	adminRefund := &biz.TopupRefund{RefundID: "re_admin", ChargeID: "ch_actual", PaymentIntentID: "pi_actual", SessionID: "cs_refund", AmountUsdCents: 500, Currency: "usd", Status: "succeeded", RequestID: "admin-refund-request-1"}
	if applied, err := repo.ApplyTopupRefund(context.Background(), 55, 69, adminRefund); err != nil || !applied {
		t.Fatalf("finalize admin refund = (%t, %v)", applied, err)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM wallets WHERE workspace_id = 2 AND balance_usd = 3.25 AND refundable_balance_usd = 0.75`, 1)
	assertSQLCount(t, db, `SELECT count(*) FROM topup_sessions WHERE id = 55 AND refunded_usd_cents = 925`, 1)

	if _, err := repo.ReserveTopupRefund(context.Background(), &biz.TopupRefundRequest{RequestID: "admin-refund-request-2", WorkspaceID: 2, PaymentID: 55, AmountUsdCents: 75, Reason: "取消退款"}); err != nil {
		t.Fatal(err)
	}
	failedRefund := &biz.TopupRefund{RefundID: "re_failed", ChargeID: "ch_actual", PaymentIntentID: "pi_actual", SessionID: "cs_refund", AmountUsdCents: 75, Currency: "usd", Status: "failed", RequestID: "admin-refund-request-2"}
	if applied, err := repo.ApplyTopupRefund(context.Background(), 55, 70, failedRefund); err != nil || !applied {
		t.Fatalf("fail admin refund = (%t, %v)", applied, err)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM wallets WHERE workspace_id = 2 AND balance_usd = 3.25 AND refundable_balance_usd = 0.75`, 1)
	assertSQLCount(t, db, `SELECT count(*) FROM topup_refund_requests WHERE request_id = 'admin-refund-request-2' AND status = 'failed'`, 1)

	change, err := repo.AdjustBalance(context.Background(), 2, "2.5", "manual grant")
	if err != nil || change.Wallet.RefundableBalanceUSD != "0.75" {
		t.Fatalf("positive manual adjustment = (%#v, %v)", change, err)
	}
	change, err = repo.AdjustBalance(context.Background(), 2, "-0.25", "manual correction")
	if err != nil || change.Wallet.RefundableBalanceUSD != "0.5" {
		t.Fatalf("negative manual adjustment = (%#v, %v)", change, err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		return settleUsageCharge(tx, &biz.GatewayReportInput{RequestID: "usage-refundable", WorkspaceID: 2, BillingType: "credit_balance", CostUSD: "0.6"})
	}); err != nil {
		t.Fatal(err)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM wallets WHERE workspace_id = 2 AND balance_usd = 4.9 AND refundable_balance_usd = 0`, 1)

	if _, err := repo.AdjustBalance(context.Background(), 2, "-9.9", "debt before topup"); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO topup_sessions (id,workspace_id,stripe_session_id,amount_usd_cents,billing_email,status) VALUES (56,2,'cs_debt',1000,'refund@test.local','pending')`).Error; err != nil {
		t.Fatal(err)
	}
	if posted, err := repo.PostTopup(context.Background(), 56, 80); err != nil || !posted {
		t.Fatalf("post topup against debt = (%t, %v)", posted, err)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM wallets WHERE workspace_id = 2 AND balance_usd = 5 AND refundable_balance_usd = 5`, 1)
	assertSQLCount(t, db, `SELECT count(*) FROM wallet_balance_events WHERE workspace_id = 2`, 8)
	assertSQLCount(t, db, `SELECT count(*) FROM wallet_balance_events WHERE workspace_id = 2 AND kind = 'refund_reserve'`, 2)
	assertSQLCount(t, db, `SELECT count(*) FROM wallet_balance_events WHERE workspace_id = 2 AND kind = 'refund_release'`, 1)
	assertSQLCount(t, db, `SELECT count(*) FROM wallet_balance_events WHERE workspace_id = 2 AND kind = 'balance_adjustment'`, 3)
	assertSQLCount(t, db, `SELECT count(*) FROM wallet_balance_events WHERE workspace_id = 2 AND kind = 'topup' AND delta_usd = 10`, 1)
}
