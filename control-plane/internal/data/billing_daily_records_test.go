package data

import (
	"context"
	"io"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	kratoslog "github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestBillingRecordsAggregateExactUsageForMember(t *testing.T) {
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
	userID := int64(42)
	query := biz.BillingRecordsQuery{Period: biz.BillingPeriodMonth, From: "2026-03-08", To: "2026-04-02", UserID: &userID, Limit: 20}

	matchesScope := `(?s)FROM usage_records AS usage.*usage\.ts >=.*AT TIME ZONE settings\.timezone.*usage\.ts <.*AT TIME ZONE settings\.timezone.*usage\.user_id = \$3`
	mock.ExpectQuery(`(?s)SELECT COUNT\(\*\) FROM \(.*`+matchesScope).
		WithArgs(query.From, query.To, userID, query.From, query.To).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectQuery(`(?s)`+matchesScope+`.*ORDER BY period_start DESC LIMIT \$6`).
		WithArgs(query.From, query.To, userID, query.From, query.To, query.Limit, query.Offset).
		WillReturnRows(sqlmock.NewRows([]string{
			"period_start", "period_end", "timezone", "requests", "input_tokens", "output_tokens", "amount_usd",
		}).AddRow("2026-04-01", "2026-04-02", "America/New_York", 2, 30, 5, "0.123456789012345678"))

	records, total, err := repo.ListRecords(context.Background(), query)
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(records) != 1 {
		t.Fatalf("records=%+v total=%d", records, total)
	}
	got := records[0]
	if got.PeriodStart != "2026-04-01" || got.PeriodEnd != "2026-04-02" || got.Timezone != "America/New_York" ||
		got.Requests != 2 || got.InputTokens != 30 || got.OutputTokens != 5 || got.AmountUSD != "0.123456789012345678" {
		t.Fatalf("record=%+v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
