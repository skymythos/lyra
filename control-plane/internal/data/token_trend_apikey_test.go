package data

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestTokenTrendAPIKeyRepoReadsDeletedMetadataAndMemberIDsWithoutUsageTables(t *testing.T) {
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
	repo := NewTokenTrendAPIKeyRepo(&Data{primary: db})

	mock.ExpectQuery(`SELECT id, scope_type, scope_id, name, status FROM "api_keys" WHERE id = \$1 LIMIT \$2`).
		WithArgs(int64(12), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "scope_type", "scope_id", "name", "status"}).
			AddRow(int64(12), biz.APIKeyScopeUser, int64(777), "old key", biz.APIKeyDeleted))
	key, err := repo.GetTokenTrendAPIKey(context.Background(), 12)
	if err != nil {
		t.Fatal(err)
	}
	if key == nil || key.Status != biz.APIKeyDeleted || key.Name != "old key" || key.ScopeID != 777 {
		t.Fatalf("key = %#v", key)
	}

	mock.ExpectQuery(`SELECT "id" FROM "api_keys" WHERE \(scope_type = \$1 AND scope_id = \$2\) OR \(scope_type = \$3 AND scope_id IN \(SELECT project_id FROM "project_members" WHERE user_id = \$4\)\) ORDER BY id ASC`).
		WithArgs(biz.APIKeyScopeUser, int64(777), biz.APIKeyScopeProject, int64(777)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(11)).AddRow(int64(12)))
	ids, err := repo.ListTokenTrendAPIKeyIDs(context.Background(), 777)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != 11 || ids[1] != 12 {
		t.Fatalf("ids = %#v", ids)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
