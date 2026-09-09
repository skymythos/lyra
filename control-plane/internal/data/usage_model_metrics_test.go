package data

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestUsageModelMetricsAggregatesDisjointPromptBuckets(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	repo := &usageRepo{data: &Data{primary: db, analytics: db}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	rng := biz.UsageRange{
		From: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC),
		To:   time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
	}
	expectPersonalUsageTable(mock, 9)
	mock.ExpectQuery(`SELECT.*COALESCE\(SUM\(cached_tokens\),0\).*cache_write_5m_tokens.*cache_write_1h_tokens.*FROM personal_usage_records.*GROUP BY model`).
		WithArgs(int64(9), rng.From, rng.To).
		WillReturnRows(sqlmock.NewRows([]string{
			"model", "requests", "first_token_p50", "first_token_p95", "full_p50", "full_p95",
			"success_rate", "input_tokens", "output_tokens", "cached_tokens",
			"cache_write_5m_tokens", "cache_write_1h_tokens",
			"cost_usd_cents", "cost_usd", "cost_usd_exact",
		}).AddRow("gpt-5.5", int64(4), 120.0, 200.0, 300.0, 400.0, 100.0,
			int64(600), int64(100), int64(200), int64(50), int64(150), int64(50), 0.5, "0.500000000000000001"))

	rows, err := repo.ModelMetrics(context.Background(), 9, nil, rng)
	if err != nil {
		t.Fatalf("ModelMetrics: %v", err)
	}
	if len(rows) != 1 || rows[0].CachedTokens != 200 ||
		rows[0].CacheWrite5mTokens != 50 || rows[0].CacheWrite1hTokens != 150 ||
		rows[0].CostUSDExact != "0.500000000000000001" {
		t.Fatalf("rows=%+v", rows)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
