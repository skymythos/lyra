package data

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestDiscountRepoReadsPostgresNumericWithoutFloat(t *testing.T) {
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
	repo := &discountRepo{data: &Data{primary: db}, log: log.NewHelper(log.DefaultLogger)}
	mock.ExpectQuery(`SELECT \* FROM "workspace_model_discounts" WHERE workspace_id = \$1 ORDER BY target_type,\s*target_key`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "target_type", "target_key", "discount_off_percent",
		}).AddRow(int64(9), int64(7), "all", "*", "33.33"))

	rules, err := repo.List(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 1 || rules[0].DiscountOffPercent.String() != "33.33" {
		t.Fatalf("rules = %+v", rules)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
