package data

import (
	"context"
	"io"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestWorkspaceMissingCustomerScannerSelectsPreviousProfileVersion(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New() error = %v", err)
	}
	defer sqlDB.Close()

	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm.Open() error = %v", err)
	}
	mock.ExpectQuery(`(?s)FROM workspaces w.*stripe_customer_name_version IS DISTINCT FROM \$2`).
		WithArgs(int64(0), biz.StripeCustomerProfileVersion, 10).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "type", "label", "email", "name", "stripe_customer_id",
			"stripe_customer_name_label", "stripe_customer_name_version",
		}).AddRow(42, "personal", "个人空间", "owner@example.com", "Owner", "cus_42", "个人空间", int16(1)))

	scanner := NewWorkspaceMissingCustomerScanner(&Data{primary: db}, log.NewStdLogger(io.Discard))
	rows, err := scanner.ScanBatch(context.Background(), 0, 10)
	if err != nil {
		t.Fatalf("ScanBatch() error = %v", err)
	}
	if len(rows) != 1 || rows[0].StripeCustomerID != "cus_42" || rows[0].StripeCustomerNameVersion != 1 {
		t.Fatalf("rows = %#v", rows)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("SQL expectations = %v", err)
	}
}
