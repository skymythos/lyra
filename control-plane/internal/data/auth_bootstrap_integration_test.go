package data

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestAuthBootstrapIsAtomicAndSuspendedIdentityIsRejectedPostgres(t *testing.T) {
	dsn := testPostgresDSN(t)
	if dsn == "" {
		t.Skip("isolated database file .local/lyra-test/postgres-dsn is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("auth_bootstrap_%d", time.Now().UnixNano())
	if err := admin.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE").Error })

	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	query.Set("options", "-c search_path="+schema)
	parsed.RawQuery = query.Encode()
	db, err := gorm.Open(postgres.Open(parsed.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	migration, err := os.ReadFile("../../migrations/001_schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(migration)).Error; err != nil {
		t.Fatal(err)
	}

	repo := NewAuthRepo(&Data{primary: db}, log.DefaultLogger)
	input := biz.NewUserInput{Email: "creator@example.test", Name: "Creator", PasswordHash: "hash", Locale: "en-US", Timezone: "Asia/Shanghai"}
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := repo.CreateBootstrapAdmin(context.Background(), input)
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	successes, unavailable := 0, 0
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, biz.ErrBootstrapUnavailable):
			unavailable++
		default:
			t.Fatalf("bootstrap error = %v", err)
		}
	}
	if successes != 1 || unavailable != 1 {
		t.Fatalf("bootstrap results successes=%d unavailable=%d", successes, unavailable)
	}
	for table, want := range map[string]int64{"users": 1, "platform_settings": 1, "api_keys": 1} {
		var count int64
		if err := db.Table(table).Count(&count).Error; err != nil || count != want {
			t.Fatalf("%s count=%d err=%v want=%d", table, count, err, want)
		}
	}

	member, err := repo.CreateUser(context.Background(), biz.NewUserInput{Email: "member@example.test", Name: "Member", PasswordHash: "hash", Locale: "en-US", Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("member spend preserves fractional cents", func(t *testing.T) {
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT set_config('app.billing_settlement_version', '2', true)").Error; err != nil {
				return err
			}
			for _, requestID := range []string{"00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"} {
				if err := tx.Exec(`INSERT INTO usage_settlement_keys (api_key_id,request_id,usage_ts) SELECT id,?::uuid,now() FROM api_keys WHERE scope_type='user' AND scope_id=?`, requestID, member.ID).Error; err != nil {
					return err
				}
				result := tx.Exec(`INSERT INTO usage_records (request_id, ts, api_key_id, user_id, model, family, vendor, first_token_ms, duration_ms, input_tokens, output_tokens, cost_usd_cents, cost_usd, settled, ok)
					SELECT ?::uuid, now(), id, scope_id, 'test-model', 'openai', 'test', 0, 1, 1000, 100, 1, 0.0031, true, true FROM api_keys WHERE scope_type='user' AND scope_id=?`, requestID, member.ID)
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return fmt.Errorf("seed fractional usage: rows=%d", result.RowsAffected)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		members, _, err := NewPlatformRepo(&Data{primary: db}, nil).ListMembers(context.Background(), biz.MemberListFilter{AccessStatus: "all"}, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range members {
			if row.UserID == member.ID {
				if row.MonthSpendUSD != "0.006200000000000000" {
					t.Fatalf("member month spend = %q, want exact 0.0062 USD", row.MonthSpendUSD)
				}
				return
			}
		}
		t.Fatal("member missing from list")
	})
	if err := db.Model(&User{}).Where("id = ?", member.ID).Update("access_status", biz.AccessSuspended).Error; err != nil {
		t.Fatal(err)
	}
	identity, err := NewUserIdentityRepo(&Data{primary: db}).ResolveUserIdentity(context.Background(), member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if identity != nil {
		t.Fatalf("suspended identity = %+v, want nil", identity)
	}
}
