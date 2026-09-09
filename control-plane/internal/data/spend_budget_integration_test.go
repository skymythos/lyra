//go:build integration

package data

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSpendBudgetPostgresAtomicReservationAndOriginalPeriodSettlement(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("spend_budget_%d", time.Now().UnixNano())
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })
	db, err := gorm.Open(postgres.Open(withSearchPath(t, dsn, schema)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	base := `
CREATE TABLE workspace_members (id bigint PRIMARY KEY, workspace_id bigint NOT NULL, status text NOT NULL, removed_at timestamptz, day_limit_usd_cents bigint, d7_limit_usd_cents bigint, d30_limit_usd_cents bigint, limits_anchor timestamptz, updated_at timestamptz);
CREATE TABLE api_keys (id bigint PRIMARY KEY, workspace_id bigint NOT NULL, member_id bigint, status text NOT NULL, day_limit_usd_cents bigint, d7_limit_usd_cents bigint, d30_limit_usd_cents bigint, limits_anchor timestamptz);`
	if err := db.Exec(base).Error; err != nil {
		t.Fatal(err)
	}
	fragment, err := os.ReadFile("../../migrations/spend_budget_fragment.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(fragment)).Error; err != nil {
		t.Fatal(err)
	}
	anchor := time.Date(2026, 9, 8, 0, 0, 0, 0, time.UTC)
	if err := db.Exec(`INSERT INTO workspace_members VALUES (11,10,'active',NULL,1,1,1,?,?)`, anchor, anchor).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO api_keys VALUES (12,10,11,'active',1,1,1,?)`, anchor).Error; err != nil {
		t.Fatal(err)
	}

	amount := decimal.RequireFromString("0.01")
	requestIDs := []string{uuid.NewString(), uuid.NewString()}
	errs := make(chan error, 2)
	var wg sync.WaitGroup
	for _, requestID := range requestIDs {
		wg.Add(1)
		go func(requestID string) {
			defer wg.Done()
			err := db.Transaction(func(tx *gorm.DB) error {
				return ReserveSpendBudgetTx(tx, SpendBudgetReserveInput{ReservationID: uuid.NewString(), RequestID: requestID, WorkspaceID: 10, APIKeyID: 12, Amount: amount, Now: anchor.Add(time.Hour)})
			})
			errs <- err
		}(requestID)
	}
	wg.Wait()
	close(errs)
	successes := 0
	for err := range errs {
		if err == nil {
			successes++
		}
	}
	if successes != 1 {
		t.Fatalf("successful reservations=%d, want 1", successes)
	}
	var reservation spendBudgetReservation
	if err := db.Where("status=?", "reserved").Take(&reservation).Error; err != nil {
		t.Fatal(err)
	}
	settledAt := anchor.Add(48 * time.Hour)
	if err := db.Transaction(func(tx *gorm.DB) error {
		return SettleSpendBudgetTx(tx, reservation.ID, amount, biz.SupplyOutcomeSucceeded, settledAt)
	}); err != nil {
		t.Fatal(err)
	}
	var original spendBudgetBucket
	if err := db.Where("scope_type='apikey' AND scope_id=12 AND period_days=1 AND period_start=?", anchor).Take(&original).Error; err != nil {
		t.Fatal(err)
	}
	spent, spentErr := parseBudgetAmount(original.SpentAmount)
	reserved, reservedErr := parseBudgetAmount(original.ReservedAmount)
	if spentErr != nil || reservedErr != nil || !spent.Equal(amount) || !reserved.IsZero() {
		t.Fatalf("original bucket spent=%s reserved=%s", original.SpentAmount, original.ReservedAmount)
	}
}

func TestSpendBudgetPostgresPolicyMatrix(t *testing.T) {
	db, anchor := newSpendBudgetTestDB(t)
	reserve := func(workspaceID, keyID int64, amount string, at time.Time) (string, error) {
		reservationID := uuid.NewString()
		err := db.Transaction(func(tx *gorm.DB) error {
			return ReserveSpendBudgetTx(tx, SpendBudgetReserveInput{ReservationID: reservationID, RequestID: uuid.NewString(), WorkspaceID: workspaceID, APIKeyID: keyID, Amount: decimal.RequireFromString(amount), Now: at})
		})
		return reservationID, err
	}
	settle := func(id, amount, outcome string, at time.Time) error {
		return db.Transaction(func(tx *gorm.DB) error {
			return SettleSpendBudgetTx(tx, id, decimal.RequireFromString(amount), outcome, at)
		})
	}
	assertReason := func(t *testing.T, err error, reason string, days int) {
		t.Helper()
		var appErr *apierr.AppError
		if !errors.As(err, &appErr) || appErr.Details["reason"] != reason || appErr.Details["period_days"] != days {
			t.Fatalf("error=%v details=%v, want reason=%s days=%d", err, appErr, reason, days)
		}
	}

	t.Run("member layer rejects before larger key cap", func(t *testing.T) {
		seedBudgetSubject(t, db, 20, 21, 22, anchor, intPtr(1), intPtr(100), true)
		_, err := reserve(20, 22, "0.02", anchor.Add(time.Hour))
		assertReason(t, err, "member_spend_limit_reached", 1)
	})

	t.Run("service key skips member and only consumes key", func(t *testing.T) {
		seedBudgetSubject(t, db, 30, 0, 32, anchor, nil, intPtr(1), false)
		first, err := reserve(30, 32, "0.01", anchor.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if err := settle(first, "0.01", biz.SupplyOutcomeSucceeded, anchor.Add(2*time.Hour)); err != nil {
			t.Fatal(err)
		}
		_, err = reserve(30, 32, "0.01", anchor.Add(3*time.Hour))
		assertReason(t, err, "apikey_spend_limit_reached", 1)
		var memberAllocations int64
		db.Model(&spendBudgetAllocation{}).Where("reservation_id=? AND scope_type='member'", first).Count(&memberAllocations)
		if memberAllocations != 0 {
			t.Fatalf("service key member allocations=%d", memberAllocations)
		}
	})

	t.Run("zero disables while nil is unlimited", func(t *testing.T) {
		seedBudgetSubject(t, db, 40, 0, 42, anchor, nil, intPtr(0), false)
		_, err := reserve(40, 42, "0.01", anchor.Add(time.Hour))
		assertReason(t, err, "apikey_spend_limit_reached", 1)
		if err := db.Table("api_keys").Where("id=42").Updates(map[string]any{"day_limit_usd_cents": nil, "d7_limit_usd_cents": nil, "d30_limit_usd_cents": nil}).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := reserve(40, 42, "123.456789", anchor.Add(2*time.Hour)); err != nil {
			t.Fatalf("unlimited key rejected: %v", err)
		}
	})

	t.Run("fixed day seven and thirty day resets are independent", func(t *testing.T) {
		seedBudgetSubjectWithLimits(t, db, 50, 0, 52, anchor, [3]*int64{intPtr(1), intPtr(2), intPtr(3)}, false)
		for index, at := range []time.Time{anchor.Add(time.Hour), anchor.Add(24*time.Hour + time.Hour)} {
			id, err := reserve(50, 52, "0.01", at)
			if err != nil {
				t.Fatalf("day %d reserve: %v", index, err)
			}
			if err := settle(id, "0.01", biz.SupplyOutcomeSucceeded, at.Add(time.Minute)); err != nil {
				t.Fatal(err)
			}
		}
		_, err := reserve(50, 52, "0.01", anchor.Add(48*time.Hour+time.Hour))
		assertReason(t, err, "apikey_spend_limit_reached", 7)
		id, err := reserve(50, 52, "0.01", anchor.Add(7*24*time.Hour+time.Hour))
		if err != nil {
			t.Fatalf("seven-day reset rejected: %v", err)
		}
		if err := settle(id, "0.01", biz.SupplyOutcomeSucceeded, anchor.Add(7*24*time.Hour+2*time.Hour)); err != nil {
			t.Fatal(err)
		}
		_, err = reserve(50, 52, "0.01", anchor.Add(8*24*time.Hour+time.Hour))
		assertReason(t, err, "apikey_spend_limit_reached", 30)
		if _, err := reserve(50, 52, "0.01", anchor.Add(30*24*time.Hour+time.Hour)); err != nil {
			t.Fatalf("thirty-day reset rejected: %v", err)
		}
	})

	t.Run("limit update preserves anchor and spent amount", func(t *testing.T) {
		seedBudgetSubject(t, db, 60, 61, 62, anchor, intPtr(100), intPtr(100), true)
		id, err := reserve(60, 62, "0.25", anchor.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if err := settle(id, "0.25", biz.SupplyOutcomeSucceeded, anchor.Add(2*time.Hour)); err != nil {
			t.Fatal(err)
		}
		repo := NewSpendBudgetRepo(&Data{primary: db})
		if err := repo.UpdateMemberSpendBudget(context.Background(), 60, 61, biz.SpendBudgetLimits{DayLimitUsdCents: intPtr(10), D7LimitUsdCents: intPtr(10), D30LimitUsdCents: intPtr(10)}); err != nil {
			t.Fatal(err)
		}
		view, err := repo.GetMemberSpendBudget(context.Background(), 60, 61, anchor.Add(3*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if !view.LimitsAnchor.Equal(anchor) || view.Periods[0].SpentUSD != "0.25" {
			t.Fatalf("anchor=%s spent=%s", view.LimitsAnchor, view.Periods[0].SpentUSD)
		}
	})

	t.Run("failed request releases once and repeated settlement is idempotent", func(t *testing.T) {
		seedBudgetSubject(t, db, 70, 0, 72, anchor, nil, intPtr(1), false)
		id, err := reserve(70, 72, "0.01", anchor.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if err := settle(id, "0", biz.SupplyOutcomeFailed, anchor.Add(2*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if err := settle(id, "0", biz.SupplyOutcomeFailed, anchor.Add(3*time.Hour)); err != nil {
			t.Fatal(err)
		}
		var bucket spendBudgetBucket
		if err := db.Where("workspace_id=70 AND scope_type='apikey' AND scope_id=72 AND period_days=1").Take(&bucket).Error; err != nil {
			t.Fatal(err)
		}
		spent, _ := parseBudgetAmount(bucket.SpentAmount)
		reserved, _ := parseBudgetAmount(bucket.ReservedAmount)
		if !spent.IsZero() || !reserved.IsZero() {
			t.Fatalf("spent=%s reserved=%s", spent, reserved)
		}
	})
}

func newSpendBudgetTestDB(t *testing.T) (*gorm.DB, time.Time) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("PLATFORM_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("PLATFORM_TEST_POSTGRES_DSN is required")
	}
	admin, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("spend_budget_matrix_%d", time.Now().UnixNano())
	if err := admin.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Exec(`DROP SCHEMA IF EXISTS "` + schema + `" CASCADE`).Error })
	db, err := gorm.Open(postgres.Open(withSearchPath(t, dsn, schema)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	base := `CREATE TABLE workspace_members (id bigint PRIMARY KEY, workspace_id bigint NOT NULL, status text NOT NULL, removed_at timestamptz, day_limit_usd_cents bigint, d7_limit_usd_cents bigint, d30_limit_usd_cents bigint, limits_anchor timestamptz, updated_at timestamptz); CREATE TABLE api_keys (id bigint PRIMARY KEY, workspace_id bigint NOT NULL, member_id bigint, status text NOT NULL, day_limit_usd_cents bigint, d7_limit_usd_cents bigint, d30_limit_usd_cents bigint, limits_anchor timestamptz);`
	if err := db.Exec(base).Error; err != nil {
		t.Fatal(err)
	}
	fragment, err := os.ReadFile("../../migrations/spend_budget_fragment.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(fragment)).Error; err != nil {
		t.Fatal(err)
	}
	return db, time.Date(2026, 9, 8, 0, 0, 0, 0, time.UTC)
}

func intPtr(value int64) *int64 { return &value }

func seedBudgetSubject(t *testing.T, db *gorm.DB, workspaceID, memberID, keyID int64, anchor time.Time, memberDay, keyDay *int64, withMember bool) {
	t.Helper()
	seedBudgetSubjectWithLimits(t, db, workspaceID, memberID, keyID, anchor, [3]*int64{keyDay, keyDay, keyDay}, withMember)
	if withMember {
		if err := db.Table("workspace_members").Where("id=?", memberID).Updates(map[string]any{"day_limit_usd_cents": memberDay, "d7_limit_usd_cents": memberDay, "d30_limit_usd_cents": memberDay}).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func seedBudgetSubjectWithLimits(t *testing.T, db *gorm.DB, workspaceID, memberID, keyID int64, anchor time.Time, keyLimits [3]*int64, withMember bool) {
	t.Helper()
	var member any
	if withMember {
		member = memberID
		if err := db.Exec(`INSERT INTO workspace_members(id,workspace_id,status,day_limit_usd_cents,d7_limit_usd_cents,d30_limit_usd_cents,limits_anchor,updated_at) VALUES (?,?,'active',NULL,NULL,NULL,?,?)`, memberID, workspaceID, anchor, anchor).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Exec(`INSERT INTO api_keys(id,workspace_id,member_id,status,day_limit_usd_cents,d7_limit_usd_cents,d30_limit_usd_cents,limits_anchor) VALUES (?,?,?,'active',?,?,?,?)`, keyID, workspaceID, member, keyLimits[0], keyLimits[1], keyLimits[2], anchor).Error; err != nil {
		t.Fatal(err)
	}
}
