package data

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestFixedBudgetSpendReaderUsesOnlyActivePeriods(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 9, 8, 12, 0, 0, 0, time.UTC)
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT scope_id, period_days, spent_amount, reserved_amount FROM "spend_budget_buckets" WHERE scope_type = $1 AND scope_id IN ($2,$3) AND period_start <= $4 AND $5 < period_end AND period_days IN ($6,$7,$8)`)).
		WithArgs("apikey", int64(12), int64(13), now, now, 1, 7, 30).
		WillReturnRows(sqlmock.NewRows([]string{"scope_id", "period_days", "spent_amount", "reserved_amount"}).
			AddRow(12, 1, "0.000242", "0").
			AddRow(12, 7, "1.25", "0").
			AddRow(13, 30, "2.5", "0"))

	reader := &fixedBudgetSpendReader{db: db, now: func() time.Time { return now }}
	spend, err := reader.Spend(context.Background(), []int64{12, 13})
	if err != nil {
		t.Fatal(err)
	}
	if got := spend[12]; got.DayUSD != "0.000242" || got.D7USD != "1.25" || got.D30USD != "" {
		t.Fatalf("key 12 spend = %+v", got)
	}
	if got := spend[13]; got.DayUSD != "" || got.D7USD != "" || got.D30USD != "2.5" {
		t.Fatalf("key 13 spend = %+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
