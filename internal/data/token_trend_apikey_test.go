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

	mock.ExpectQuery(`SELECT id, workspace_id, member_id, name, status FROM "api_keys" WHERE id = \$1 AND workspace_id = \$2 LIMIT \$3`).
		WithArgs(int64(12), int64(9), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "workspace_id", "member_id", "name", "status"}).
			AddRow(int64(12), int64(9), int64(777), "old key", biz.APIKeyDeleted))
	key, err := repo.GetTokenTrendAPIKey(context.Background(), 9, 12)
	if err != nil {
		t.Fatal(err)
	}
	if key == nil || key.Status != biz.APIKeyDeleted || key.Name != "old key" {
		t.Fatalf("key = %#v", key)
	}

	mock.ExpectQuery(`SELECT "id" FROM "api_keys" WHERE workspace_id = \$1 AND member_id = \$2 ORDER BY id ASC`).
		WithArgs(int64(9), int64(777)).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(11)).AddRow(int64(12)))
	ids, err := repo.ListTokenTrendAPIKeyIDs(context.Background(), 9, 777)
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
