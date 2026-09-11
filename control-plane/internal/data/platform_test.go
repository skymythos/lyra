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

func TestUserIdentityRepoUsesAccountAndAccessLifecycle(t *testing.T) {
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
	repo := NewUserIdentityRepo(&Data{primary: db})

	mock.ExpectQuery(`SELECT .* FROM "users" WHERE id = \$1.*LIMIT \$2`).
		WithArgs(int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "status", "role", "access_status", "removed_at"}).
			AddRow(int64(7), "active", biz.RoleAdmin, biz.AccessActive, nil))
	identity, err := repo.ResolveUserIdentity(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if identity == nil || identity.UserID != 7 || identity.Role != biz.RoleAdmin {
		t.Fatalf("identity = %#v", identity)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
