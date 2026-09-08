package data

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	kratoslog "github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestGetUserByEmailLoadsOAuthBindings(t *testing.T) {
	sqlDB, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{
		Conn: sqlDB, PreferSimpleProtocol: true,
	}), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	repo := NewAuthRepo(&Data{primary: db}, kratoslog.NewStdLogger(io.Discard))
	boundAt := time.Now().UTC().Truncate(time.Second)
	providerEmail := "oauth@example.com"

	mock.ExpectQuery(`SELECT \* FROM "users"`).
		WithArgs("user@example.com", 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "email", "email_normalized", "password_hash", "name", "status",
			"locale", "timezone", "is_profile_complete",
		}).AddRow(7, "user@example.com", "user@example.com", "hash", "User", "active", "en-US", "UTC", true))
	mock.ExpectQuery(`SELECT \* FROM "oauth_accounts"`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "provider", "provider_uid", "provider_email",
			"provider_email_verified", "bound_at",
		}).AddRow(9, 7, "google", "uid", providerEmail, true, boundAt))

	user, err := repo.GetUserByEmail(context.Background(), "user@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(user.OAuthBindings) != 1 || user.OAuthBindings[0].Provider != "google" {
		t.Fatalf("OAuthBindings = %#v, want Google binding", user.OAuthBindings)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("query expectations: %v", err)
	}
}
