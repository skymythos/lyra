//go:build integration

package data

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSpendBudgetPostgresAtomicReservationAndIdempotentSettlement(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("spend_budget_%d", time.Now().UnixNano())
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
	anchor := time.Date(2026, 9, 8, 0, 0, 0, 0, time.UTC)
	if err = db.Exec(`INSERT INTO users(id,email,email_normalized,password_hash,name,role,day_limit_usd_cents,d7_limit_usd_cents,d30_limit_usd_cents,limits_anchor) VALUES (1,'budget@test.local','budget@test.local','x','Budget','member',1,1,1,?)`, anchor).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Exec(`INSERT INTO api_keys(id,user_id,name,secret_hash,secret_prefix,status,day_limit_usd_cents,d7_limit_usd_cents,d30_limit_usd_cents,limits_anchor) VALUES (12,1,'key','hash','sk','active',1,1,1,?)`, anchor).Error; err != nil {
		t.Fatal(err)
	}

	amount := decimal.RequireFromString("0.01")
	type result struct {
		id  string
		err error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id := uuid.NewString()
			err := db.Transaction(func(tx *gorm.DB) error {
				return ReserveSpendBudgetTx(tx, SpendBudgetReserveInput{ReservationID: id, RequestID: uuid.NewString(), APIKeyID: 12, Amount: amount, Now: anchor.Add(time.Hour)})
			})
			results <- result{id: id, err: err}
		}()
	}
	wg.Wait()
	close(results)
	var reservationID string
	successes := 0
	for got := range results {
		if got.err == nil {
			successes++
			reservationID = got.id
		}
	}
	if successes != 1 {
		t.Fatalf("successful reservations=%d, want 1", successes)
	}
	settle := func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			return SettleSpendBudgetTx(tx, reservationID, amount, biz.SupplyOutcomeSucceeded, anchor.Add(2*time.Hour))
		})
	}
	if err = settle(); err != nil {
		t.Fatal(err)
	}
	if err = settle(); err != nil {
		t.Fatal(err)
	}
	var buckets []spendBudgetBucket
	if err = db.Where("scope_type IN ('user','apikey') AND period_days=1").Order("scope_type").Find(&buckets).Error; err != nil {
		t.Fatal(err)
	}
	if len(buckets) != 2 {
		t.Fatalf("day buckets=%d, want user and apikey", len(buckets))
	}
	for _, bucket := range buckets {
		spent, spentErr := parseBudgetAmount(bucket.SpentAmount)
		reserved, reservedErr := parseBudgetAmount(bucket.ReservedAmount)
		if spentErr != nil || reservedErr != nil || !spent.Equal(amount) || !reserved.IsZero() {
			t.Fatalf("bucket=%+v", bucket)
		}
	}
}
