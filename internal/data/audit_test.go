package data

import (
	"context"
	"database/sql/driver"
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	kratoslog "github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestAuditListOnlyIncludesConsoleManagementEvents(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewAuditRepo(&Data{primary: db}, kratoslog.NewStdLogger(io.Discard))

	actions := biz.ConsoleAuditActions()
	actionArgs := []driver.Value{int64(42)}
	placeholders := make([]string, len(actions))
	for i, action := range actions {
		actionArgs = append(actionArgs, action)
		placeholders[i] = "$" + strconv.Itoa(i+2)
	}
	actionPredicate := regexp.QuoteMeta("ae.action IN (" + strings.Join(placeholders, ",") + ")")
	mock.ExpectQuery(`SELECT count\(\*\) FROM audit_events AS ae .*` + actionPredicate).
		WithArgs(actionArgs...).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	listArgs := append(append([]driver.Value{}, actionArgs...), 20)
	limitPlaceholder := regexp.QuoteMeta("$" + strconv.Itoa(len(actions)+2))
	mock.ExpectQuery(`SELECT ae\.id, ae\.workspace_id, .* FROM audit_events AS ae .*` + actionPredicate + `.*ORDER BY ae\.occurred_at DESC, ae\.id DESC LIMIT ` + limitPlaceholder).
		WithArgs(listArgs...).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	items, total, err := repo.List(context.Background(), 42, nil, biz.AuditQuery{}, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if total != 0 || len(items) != 0 {
		t.Fatalf("List = %d items, total %d; want no visible non-management events", len(items), total)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAuditPurgeBatchCastsCutoffTimestamp(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewAuditRepo(&Data{primary: db}, kratoslog.NewStdLogger(io.Discard))
	now := time.Date(2026, 7, 20, 13, 51, 29, 581000000, time.UTC)

	mock.ExpectExec(`WHERE ae\.occurred_at < \$1::timestamptz - make_interval\(days => COALESCE\(p\.retention_days, \$2\)\)`).
		WithArgs(now, biz.DefaultAuditRetentionDays, 5000).
		WillReturnResult(sqlmock.NewResult(0, 0))

	if _, err := repo.PurgeBatch(context.Background(), now, 5000); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
