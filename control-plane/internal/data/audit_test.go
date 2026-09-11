package data

import (
	"context"
	"database/sql/driver"
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"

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
	actionArgs := make([]driver.Value, 0, len(actions)+1)
	placeholders := make([]string, len(actions))
	for i, action := range actions {
		actionArgs = append(actionArgs, action)
		placeholders[i] = "$" + strconv.Itoa(i+1)
	}
	actionArgs = append(actionArgs, int64(42))
	actionPredicate := regexp.QuoteMeta("ae.action IN (" + strings.Join(placeholders, ",") + ")")
	mock.ExpectQuery(`SELECT count\(\*\) FROM audit_events AS ae .*` + actionPredicate).
		WithArgs(actionArgs...).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	listArgs := append(append([]driver.Value{}, actionArgs...), 20)
	limitPlaceholder := regexp.QuoteMeta("$" + strconv.Itoa(len(actions)+2))
	mock.ExpectQuery(`SELECT ae\.id, ae\.actor_user_id, .* FROM audit_events AS ae .*` + actionPredicate + `.*ORDER BY ae\.occurred_at DESC, ae\.id DESC LIMIT ` + limitPlaceholder).
		WithArgs(listArgs...).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	items, total, err := repo.List(context.Background(), func() *int64 { value := int64(42); return &value }(), biz.AuditQuery{}, 0, 20)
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
