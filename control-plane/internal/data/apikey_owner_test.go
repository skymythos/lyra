package data

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestAPIKeyListIncludesMemberOwnerName(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(
		postgres.New(postgres.Config{Conn: sqlDB, PreferSimpleProtocol: true}),
		&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)},
	)
	if err != nil {
		t.Fatal(err)
	}
	repo := &apiKeyRepo{
		data: &Data{primary: db},
		log:  log.NewHelper(log.NewStdLogger(io.Discard)),
	}

	mock.ExpectQuery(`SELECT count\(\*\) FROM "api_keys" LEFT JOIN workspace_members AS owner_member ON owner_member\.id = api_keys\.member_id AND owner_member\.workspace_id = api_keys\.workspace_id`).
		WithArgs(int64(2), "deleted", "%alice%", "%alice%", "%alice%", "%alice%", "%alice%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT api_keys\.id, .* AS owner_name FROM "api_keys" LEFT JOIN workspace_members AS owner_member`).
		WithArgs(int64(2), "deleted", "%alice%", "%alice%", "%alice%", "%alice%", "%alice%", 20).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "member_id", "owner_user_id", "name",
			"billing_type", "secret_prefix", "status", "auto_created", "created_at", "owner_name",
		}).AddRow(
			int64(10), int64(2), int64(20), int64(30), "default",
			"credit_balance", "sk-apg-test", "active", true, time.Now(), "Alice Chen",
		))

	keys, total, err := repo.List(context.Background(), 2, nil, "alice", "all", "all", 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(keys) != 1 {
		t.Fatalf("list = %d/%d, want 1/1", len(keys), total)
	}
	if keys[0].OwnerName != "Alice Chen" {
		t.Fatalf("owner_name = %q, want Alice Chen", keys[0].OwnerName)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
