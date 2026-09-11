//go:build integration

package data

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	kratoslog "github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func withSearchPath(t *testing.T, dsn, schema string) string {
	t.Helper()
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("search_path", schema)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func TestBillingRecordsPostgresUsesIANAWindowAndMemberScope(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("billing_records_%d", time.Now().UnixNano())
	if err = admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })
	db, err := gorm.Open(postgres.Open(withSearchPath(t, dsn, schema)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schemaSQL, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(string(schemaSQL)).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(`SET TIME ZONE 'Asia/Shanghai'`).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(`SELECT set_config('app.billing_settlement_version', '2', false)`).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(`ALTER TABLE usage_records DISABLE TRIGGER USER`).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(`
		INSERT INTO users(id,email,email_normalized,password_hash,name,role) VALUES
		  (1,'admin@test.local','admin@test.local','x','Admin','admin'),
		  (2,'member@test.local','member@test.local','x','Member','member'),
		  (3,'other@test.local','other@test.local','x','Other','member');
		INSERT INTO platform_settings(id,creator_user_id,label,timezone) VALUES (1,1,'Test','America/New_York')`).Error; err != nil {
		t.Fatal(err)
	}
	insert := `INSERT INTO usage_records
		(request_id,api_key_id,user_id,model,family,vendor,first_token_ms,duration_ms,input_tokens,output_tokens,cost_usd_cents,cost_usd,settled,ok,ts)
		VALUES (?::uuid,?,?,?,?,?,?,?,?,?,?,?::numeric,true,true,?::timestamptz)`
	rows := []struct {
		id            string
		key, user     int64
		input, output int
		amount, ts    string
	}{
		{"11111111-1111-1111-1111-111111111111", 12, 2, 10, 2, "0.1", "2026-03-08T04:59:59Z"},
		{"21111111-1111-1111-1111-111111111111", 12, 2, 20, 3, "0.2", "2026-03-08T05:00:00Z"},
		{"31111111-1111-1111-1111-111111111111", 12, 2, 30, 4, "0.3", "2026-03-09T03:59:59Z"},
		{"41111111-1111-1111-1111-111111111111", 13, 3, 40, 5, "0.4", "2026-03-08T12:00:00Z"},
		{"51111111-1111-1111-1111-111111111111", 12, 2, 50, 6, "0.5", "2026-03-09T04:00:00Z"},
	}
	for _, row := range rows {
		if err = db.Exec(insert, row.id, row.key, row.user, "model", "openai", "openai", 0, 1, row.input, row.output, 0, row.amount, row.ts).Error; err != nil {
			t.Fatal(err)
		}
	}
	userID := int64(2)
	repo := NewBillingRepo(&Data{primary: db, analytics: db}, kratoslog.NewStdLogger(io.Discard))
	got, total, err := repo.ListRecords(context.Background(), biz.BillingRecordsQuery{
		Period: biz.BillingPeriodDay, From: "2026-03-08", To: "2026-03-08", UserID: &userID, Limit: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(got) != 1 || got[0].Requests != 2 || got[0].InputTokens != 50 || got[0].OutputTokens != 7 || got[0].AmountUSD != "0.5" {
		t.Fatalf("records=%+v total=%d", got, total)
	}
}
