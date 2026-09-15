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

	mock.ExpectQuery(`SELECT count\(\*\) FROM "api_keys" LEFT JOIN users AS owner_user ON api_keys\.scope_type = 'user' AND owner_user\.id = api_keys\.scope_id LEFT JOIN projects AS owner_project ON api_keys\.scope_type = 'project' AND owner_project\.id = api_keys\.scope_id`).
		WithArgs("deleted", "%alice%", "%alice%", "%alice%", "%alice%", "%alice%", "%alice%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT api_keys\.id, .* AS owner_name FROM "api_keys" LEFT JOIN users AS owner_user`).
		WithArgs("deleted", "%alice%", "%alice%", "%alice%", "%alice%", "%alice%", "%alice%", 20).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "scope_type", "scope_id", "name",
			"secret_prefix", "status", "auto_created", "created_at", "owner_name",
		}).AddRow(
			int64(10), "user", int64(30), "default",
			"sk-apg-test", "active", true, time.Now(), "Alice Chen",
		))

	keys, total, err := repo.List(context.Background(), nil, "alice", "all", "", 0, 0, 20)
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

func TestAPIKeyListFiltersByScopeType(t *testing.T) {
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

	mock.ExpectQuery(`SELECT count\(\*\) FROM "api_keys" LEFT JOIN users AS owner_user ON api_keys\.scope_type = 'user' AND owner_user\.id = api_keys\.scope_id LEFT JOIN projects AS owner_project ON api_keys\.scope_type = 'project' AND owner_project\.id = api_keys\.scope_id`).
		WithArgs("deleted", "project").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT api_keys\.id, .* AS owner_name FROM "api_keys" LEFT JOIN users AS owner_user`).
		WithArgs("deleted", "project", 20).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "scope_type", "scope_id", "name",
			"secret_prefix", "status", "auto_created", "created_at", "owner_name",
		}).AddRow(
			int64(11), "project", int64(40), "prod",
			"sk-apg-proj", "active", false, time.Now(), "Gateway",
		))

	keys, total, err := repo.List(context.Background(), nil, "", "all", "project", 0, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(keys) != 1 || keys[0].ScopeType != "project" {
		t.Fatalf("list = %+v total=%d, want one project key", keys, total)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAPIKeyListFiltersByOwnerUser(t *testing.T) {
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

	mock.ExpectQuery(`SELECT count\(\*\) FROM "api_keys" LEFT JOIN users AS owner_user ON api_keys\.scope_type = 'user' AND owner_user\.id = api_keys\.scope_id LEFT JOIN projects AS owner_project ON api_keys\.scope_type = 'project' AND owner_project\.id = api_keys\.scope_id`).
		WithArgs("deleted", "user", int64(30)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT api_keys\.id, .* AS owner_name FROM "api_keys" LEFT JOIN users AS owner_user`).
		WithArgs("deleted", "user", int64(30), 20).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "scope_type", "scope_id", "name",
			"secret_prefix", "status", "auto_created", "created_at", "owner_name",
		}).AddRow(
			int64(10), "user", int64(30), "default",
			"sk-apg-test", "active", true, time.Now(), "Alice Chen",
		))

	keys, total, err := repo.List(context.Background(), nil, "", "all", "", 30, 0, 20)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(keys) != 1 || keys[0].ScopeID != 30 {
		t.Fatalf("list = %+v total=%d, want Alice's key", keys, total)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
