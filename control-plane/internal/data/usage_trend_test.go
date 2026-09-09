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

func TestUsageTrendTruncatesBucketsInUTC(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{
		Conn:                 sqlDB,
		PreferSimpleProtocol: true,
	}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := &usageRepo{
		data: &Data{primary: db, analytics: db},
		log:  log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	rng := biz.UsageRange{
		From: time.Date(2026, time.July, 27, 16, 46, 0, 0, time.UTC),
		To:   time.Date(2026, time.July, 28, 16, 46, 0, 0, time.UTC),
	}

	expectPersonalUsageTable(mock, 9)
	mock.ExpectQuery(
		`SELECT date_trunc\('day', ts AT TIME ZONE 'UTC'\) AT TIME ZONE 'UTC' AS ts,`+
			` COUNT\(\*\) AS value, NULL::text AS value_exact`+
			` FROM personal_usage_records`+
			` WHERE workspace_id = \$1 AND ts >= \$2 AND ts < \$3 AND \(settled = true OR tool_billing_status = 'settled'\)`+
			` AND NOT \(COALESCE\(billing_breakdown, '\{\}'::jsonb\) @> '\{"preview":true\}'::jsonb\)`+
			` GROUP BY 1 ORDER BY 1`,
	).
		WithArgs(int64(9), rng.From, rng.To).
		WillReturnRows(sqlmock.NewRows([]string{"ts", "value", "value_exact"}).
			AddRow(time.Date(2026, time.July, 28, 0, 0, 0, 0, time.UTC), 12, nil))

	points, err := repo.Trend(context.Background(), 9, nil, rng, "day", "requests")
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 1 || points[0].Value != 12 ||
		!points[0].Ts.Equal(time.Date(2026, time.July, 28, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("points = %+v", points)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
