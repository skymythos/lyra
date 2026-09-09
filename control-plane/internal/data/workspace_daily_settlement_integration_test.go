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

func TestWorkspaceDailySettlementPostgresEndToEnd(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Fatal("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	silent := gormlogger.Default.LogMode(gormlogger.Silent)
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: silent})
	if err != nil {
		t.Fatal(err)
	}
	schema := "daily_settlement_" + time.Now().UTC().Format("20060102150405_000000000")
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
	for replay := 0; replay < 2; replay++ {
		if err := db.Exec(string(schemaSQL)).Error; err != nil {
			t.Fatalf("replay canonical schema %d: %v", replay+1, err)
		}
	}
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS personal_usage_records_20260826 PARTITION OF personal_usage_records FOR VALUES FROM ('2026-08-26 00:00:00+00') TO ('2026-08-27 00:00:00+00')`,
		`CREATE TABLE IF NOT EXISTS personal_usage_records_20260827 PARTITION OF personal_usage_records FOR VALUES FROM ('2026-08-27 00:00:00+00') TO ('2026-08-28 00:00:00+00')`,
		`ALTER TABLE personal_usage_records_20260826 DISABLE TRIGGER USER`,
		`ALTER TABLE personal_usage_records_20260827 DISABLE TRIGGER USER`,
		`INSERT INTO users (id,email,email_normalized,password_hash,name) VALUES (1,'daily@test.local','daily@test.local','x','Daily')`,
		`INSERT INTO workspaces (id,type,label,owner_user_id,timezone,settings) VALUES (7,'personal','Daily',1,'Asia/Shanghai','{}')`,
		`INSERT INTO wallets (workspace_id,balance_usd_cents,balance_usd,refundable_balance_usd) VALUES (7,1060,10.6,0)`,
		`INSERT INTO workspace_daily_settlement_projection_state (id,history_started_at,created_at) VALUES (1,'2026-08-25 15:00:00+00','2026-08-25 15:00:00+00')`,
		`INSERT INTO workspace_daily_settlements (id,workspace_id,billing_day,timezone,period_start,period_end,usage_spend_usd,usage_spend_usd_cents,balance_after_usd,settled_at,created_at,updated_at) VALUES (96,7,'2026-08-24','Asia/Shanghai','2026-08-23 16:00:00+00','2026-08-24 16:00:00+00',0.2,20,99,'2026-08-25 00:20:00+00','2026-08-25 00:20:00+00','2026-08-25 00:20:00+00')`,
		`INSERT INTO personal_usage_records (request_id,workspace_id,api_key_id,member_id,user_id,model,family,vendor,billing_type,first_token_ms,duration_ms,input_tokens,output_tokens,cost_usd_cents,cost_usd,billing_breakdown,billing_status,settled,ok,ts) VALUES
		 ('00000000-0000-0000-0000-000000000000',7,8,9,1,'m','openai','openai','credit_balance',1,2,3,4,10,0.1,'{}','settled',true,true,'2026-08-26 03:00:00+00'),
		 ('11111111-1111-1111-1111-111111111111',7,8,9,1,'m','openai','openai','credit_balance',1,2,3,4,10,0.1,'{}','settled',true,true,'2026-08-26 17:00:00+00'),
		 ('22222222-2222-2222-2222-222222222222',7,8,9,1,'m','openai','openai','credit_balance',1,2,3,4,20,0.2,'{}','settled',true,true,'2026-08-27 15:00:00+00'),
		 ('33333333-3333-3333-3333-333333333333',7,8,9,1,'m','openai','openai','credit_balance',1,2,3,4,40,0.4,'{"preview":true}','settled',true,true,'2026-08-27 14:00:00+00'),
		 ('44444444-4444-4444-4444-444444444444',7,8,9,1,'m','openai','openai','credit_balance',1,2,3,4,80,0.8,'{}','waiting_bill',false,true,'2026-08-27 13:00:00+00')`,
		`INSERT INTO wallet_balance_events (id,workspace_id,kind,delta_usd,balance_after_usd,source_ref,occurred_at,created_at) VALUES (77,7,'topup',2,10.6,'test-topup','2026-08-27 17:00:00+00','2026-08-27 17:00:00+00')`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	repo := NewWorkspaceDailySettlementRepo(&Data{primary: db}).(*workspaceDailySettlementRepo)
	preCoverageInput := biz.WorkspaceDailySettlementInput{
		ID: 97, WorkspaceID: 7, BillingDay: "2026-08-25", Timezone: "Asia/Shanghai",
		PeriodStart: time.Date(2026, 8, 25, 14, 0, 0, 0, time.UTC),
		PeriodEnd:   time.Date(2026, 8, 26, 14, 0, 0, 0, time.UTC),
		SettledAt:   time.Date(2026, 8, 27, 16, 20, 0, 0, time.UTC),
	}
	changed, err := repo.SettleWorkspaceDay(context.Background(), preCoverageInput)
	if err != nil || changed {
		t.Fatalf("pre-coverage settlement = (%t, %v)", changed, err)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM workspace_daily_settlements WHERE workspace_id = 7 AND billing_day = '2026-08-25'`, 0)

	previousInput := biz.WorkspaceDailySettlementInput{
		ID: 98, WorkspaceID: 7, BillingDay: "2026-08-26", Timezone: "Asia/Shanghai",
		PeriodStart: time.Date(2026, 8, 25, 16, 0, 0, 0, time.UTC),
		PeriodEnd:   time.Date(2026, 8, 26, 16, 0, 0, 0, time.UTC),
		SettledAt:   time.Date(2026, 8, 27, 16, 20, 0, 0, time.UTC),
	}
	changed, err = repo.SettleWorkspaceDay(context.Background(), previousInput)
	if err != nil || !changed {
		t.Fatalf("previous-day settlement = (%t, %v)", changed, err)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM workspace_daily_settlements WHERE workspace_id = 7 AND billing_day = '2026-08-26' AND usage_spend_usd = 0.1 AND balance_after_usd = 8.9`, 1)

	input := biz.WorkspaceDailySettlementInput{
		ID: 99, WorkspaceID: 7, BillingDay: "2026-08-27", Timezone: "Asia/Shanghai",
		PeriodStart: time.Date(2026, 8, 26, 16, 0, 0, 0, time.UTC),
		PeriodEnd:   time.Date(2026, 8, 27, 16, 0, 0, 0, time.UTC),
		SettledAt:   time.Date(2026, 8, 27, 16, 20, 0, 0, time.UTC),
	}
	changed, err = repo.SettleWorkspaceDay(context.Background(), input)
	if err != nil || !changed {
		t.Fatalf("first settlement = (%t, %v)", changed, err)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM workspace_daily_settlements WHERE workspace_id = 7 AND billing_day = '2026-08-27' AND usage_spend_usd = 0.3 AND balance_after_usd = 8.6`, 1)

	if err := db.Exec(`UPDATE wallets SET balance_usd = 99 WHERE workspace_id = 7`).Error; err != nil {
		t.Fatal(err)
	}
	input.ID = 100
	input.SettledAt = input.SettledAt.Add(time.Hour)
	changed, err = repo.SettleWorkspaceDay(context.Background(), input)
	if err != nil || changed {
		t.Fatalf("unchanged rerun = (%t, %v)", changed, err)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM workspace_daily_settlements WHERE workspace_id = 7 AND usage_spend_usd = 0.3 AND balance_after_usd = 8.6`, 1)

	if err := db.Exec(`UPDATE personal_usage_records SET settled = true, billing_status = 'settled', cost_usd = 0.05, cost_usd_cents = 5 WHERE request_id = '44444444-4444-4444-4444-444444444444'`).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`UPDATE wallets SET balance_usd = 10.55, balance_usd_cents = 1055 WHERE workspace_id = 7`).Error; err != nil {
		t.Fatal(err)
	}
	input.ID = 101
	input.SettledAt = input.SettledAt.Add(time.Hour)
	changed, err = repo.SettleWorkspaceDay(context.Background(), input)
	if err != nil || !changed {
		t.Fatalf("late settlement rerun = (%t, %v)", changed, err)
	}
	assertSQLCount(t, db, `SELECT count(*) FROM workspace_daily_settlements WHERE workspace_id = 7 AND usage_spend_usd = 0.35 AND balance_after_usd = 8.55`, 1)

	billing := NewBillingRepo(&Data{primary: db, analytics: db}, log.NewStdLogger(io.Discard)).(*billingRepo)
	records, total, err := billing.ListRecords(context.Background(), 7, "usage", nil, nil, 0, 20)
	if err != nil || total != 2 || len(records) != 2 {
		t.Fatalf("billing records = (%+v, %d, %v)", records, total, err)
	}
	if records[0].AmountUSD != "-0.35" || records[0].BalanceAfterUSD != "8.55" || records[0].BillingDay != "2026-08-27" {
		t.Fatalf("daily billing record = %+v", records[0])
	}
}
