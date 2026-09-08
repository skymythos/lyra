package data

import (
	"context"
	"io"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	kratoslog "github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestLowBalanceCandidatesSelectEnterpriseAdminsAndPersonalOwner(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewNotifierRepo(&Data{primary: db}, kratoslog.NewStdLogger(io.Discard))
	rows := sqlmock.NewRows([]string{"workspace_id", "workspace_label", "recipient_user_id", "recipient_email", "balance_usd_cents", "balance_alert_usd_cents"}).
		AddRow(1, "Acme", 10, "a@x.com", 100, 500).
		AddRow(1, "Acme", 20, "b@x.com", 100, 500).
		AddRow(2, "Alice", 30, "alice@x.com", 100, 500)
	mock.ExpectQuery(`(?s)wm\.removed_at IS NULL.*u\.status = 'active'.*ws\.type = 'enterprise' AND wm\.role = 'admin'.*ws\.type = 'personal'.*wm\.role = 'owner'`).WillReturnRows(rows)
	candidates, err := repo.LowBalanceCandidates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 || len(candidates[0].Recipients) != 2 || len(candidates[1].Recipients) != 1 {
		t.Fatalf("candidates = %+v", candidates)
	}
	if candidates[0].Recipients[0].Email != "a@x.com" || candidates[0].Recipients[1].Email != "b@x.com" {
		t.Fatalf("enterprise recipients = %+v", candidates[0].Recipients)
	}
	if candidates[1].Recipients[0].Email != "alice@x.com" {
		t.Fatalf("personal recipient = %+v", candidates[1].Recipients)
	}
}
