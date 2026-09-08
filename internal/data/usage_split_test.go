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

func TestUsageSplitPagesFilteredGroupsButKeepsFullScopeCost(t *testing.T) {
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
	like := "%alice%"
	expectPersonalUsageTable(mock, 9)
	mock.ExpectQuery(`SELECT COUNT\(DISTINCT ur\.member_id::text\).*FROM personal_usage_records AS ur.*LEFT JOIN workspace_members AS wm.*ur\.settled = true.*LOWER\(CONCAT_WS\(' ', wm\.name, u\.name, wm\.email, ur\.member_id::text\)\) LIKE`).
		WithArgs(int64(9), rng.From, rng.To, like).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectQuery(`SELECT ur\.member_id::text AS id,.*COALESCE\(NULLIF\(wm\.name, ''\), NULLIF\(u\.name, ''\), wm\.email, ur\.member_id::text\) AS subtitle.*ur\.settled = true.*LIMIT .*OFFSET`).
		WithArgs(int64(9), rng.From, rng.To, like, 1, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "subtitle", "input_tokens", "output_tokens", "cached_tokens",
			"cache_write_5m_tokens", "cache_write_1h_tokens", "cost_usd_cents", "cost_usd", "cost_usd_exact", "requests",
		}).AddRow("11", "Alice", int64(120), int64(45), int64(30), int64(20), int64(30), int64(250), 2.5, "2.5", int64(4)))
	mock.ExpectQuery(`SELECT COALESCE\(SUM\(cost_usd\),0\)::double precision AS cost_usd,.*COALESCE\(SUM\(cost_usd\),0\)::text AS cost_usd_exact FROM personal_usage_records.*settled = true`).
		WithArgs(int64(9), rng.From, rng.To).
		WillReturnRows(sqlmock.NewRows([]string{"cost_usd", "cost_usd_exact"}).AddRow(10.0, "10"))

	rows, totalCost, totalCostExact, total, err := repo.Split(context.Background(), 9, nil, rng, "member", " Alice ", 1, 1)
	if err != nil {
		t.Fatalf("Split: %v", err)
	}
	if total != 2 || totalCost != 10 || totalCostExact != "10" || len(rows) != 1 || rows[0].Subtitle != "Alice" ||
		rows[0].InputTokens != 120 || rows[0].OutputTokens != 45 || rows[0].CachedTokens != 30 ||
		rows[0].CacheWrite5mTokens != 20 || rows[0].CacheWrite1hTokens != 30 {
		t.Fatalf("result rows=%+v totalCost=%v total=%d", rows, totalCost, total)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
