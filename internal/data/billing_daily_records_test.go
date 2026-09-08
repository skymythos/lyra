package data

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	kratoslog "github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestBillingRecordsIncludesTPlusOneDailySettlement(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewBillingRepo(&Data{primary: db, analytics: db}, kratoslog.NewStdLogger(io.Discard)).(*billingRepo)
	mock.ExpectQuery(`(?s)SELECT count\(\*\) FROM \(\s*SELECT.*billing_records.*UNION ALL.*workspace_daily_settlements.*\) AS billing_record_view WHERE workspace_id = \$1`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	columns := []string{
		"id", "workspace_id", "time", "type", "amount_usd_cents", "amount_usd",
		"invoice_id", "status", "note", "source", "source_ref", "balance_after_usd",
		"billing_day", "timezone", "created_at",
	}
	statementTime := time.Date(2026, 8, 27, 16, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`(?s)SELECT \* FROM \(\s*SELECT.*billing_records.*UNION ALL.*workspace_daily_settlements.*\) AS billing_record_view WHERE workspace_id = \$1 ORDER BY time DESC, id DESC LIMIT \$2`).
		WillReturnRows(sqlmock.NewRows(columns).AddRow(
			int64(99), int64(7), statementTime, "usage", int64(-124), "-1.23456789",
			nil, "settled", "Daily usage", "workspace_daily_settlement", "2026-08-27", "8.7654321",
			"2026-08-27", "Asia/Shanghai", statementTime,
		))

	records, total, err := repo.ListRecords(context.Background(), 7, "all", nil, nil, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(records) != 1 {
		t.Fatalf("records = %+v, total = %d", records, total)
	}
	record := records[0]
	if record.Type != "usage" || record.AmountUSD != "-1.23456789" || record.AmountUsdCents != -124 ||
		record.BalanceAfterUSD != "8.7654321" || record.BillingDay != "2026-08-27" || record.Timezone != "Asia/Shanghai" {
		t.Fatalf("daily record = %+v", record)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
