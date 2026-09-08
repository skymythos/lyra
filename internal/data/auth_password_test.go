package data

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	kratoslog "github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestPasswordResetIssueRollsBackAndAllowsImmediateRetry(t *testing.T) {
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
	crypt := configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	repo := NewPasswordResetRepo(&Data{primary: db}, crypt, kratoslog.NewStdLogger(io.Discard))
	expiresAt := time.Now().Add(biz.PasswordResetTokenTTL)

	mock.ExpectBegin()
	mock.ExpectQuery(`INSERT INTO email_dedupe`).
		WithArgs("password_reset:person@example.com", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"dedupe_key"}).AddRow("password_reset:person@example.com"))
	mock.ExpectQuery(`SELECT "id" FROM "users"`).
		WithArgs(int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	mock.ExpectExec(`UPDATE "password_reset_tokens"`).
		WithArgs(sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO "password_reset_tokens"`).
		WithArgs("new_hash", int64(7), expiresAt, nil).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), 0, sqlmock.AnyArg(), nil, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnError(errors.New("outbox unavailable"))
	mock.ExpectRollback()

	_, err = repo.Issue(context.Background(), "new_hash", 7, expiresAt, biz.MailIntent{
		Kind: biz.MailKindPasswordReset, To: "person@example.com", ExpiresAt: expiresAt,
		Vars: map[string]string{"token": "rst_secret"},
	}, "password_reset:person@example.com", 5*time.Minute)
	if err == nil {
		t.Fatal("expected outbox failure")
	}

	// The failed transaction also rolls back the dedupe claim, so the very next
	// request can claim the same key and commit successfully.
	mock.ExpectBegin()
	mock.ExpectQuery(`INSERT INTO email_dedupe`).
		WithArgs("password_reset:person@example.com", sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"dedupe_key"}).AddRow("password_reset:person@example.com"))
	mock.ExpectQuery(`SELECT "id" FROM "users"`).
		WithArgs(int64(7), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	mock.ExpectExec(`UPDATE "password_reset_tokens"`).
		WithArgs(sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO "password_reset_tokens"`).
		WithArgs("retry_hash", int64(7), expiresAt, nil).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), 0, sqlmock.AnyArg(), nil, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(123))
	mock.ExpectCommit()
	issued, err := repo.Issue(context.Background(), "retry_hash", 7, expiresAt, biz.MailIntent{
		Kind: biz.MailKindPasswordReset, To: "person@example.com", ExpiresAt: expiresAt,
		Vars: map[string]string{"token": "rst_retry"},
	}, "password_reset:person@example.com", 5*time.Minute)
	if err != nil || !issued {
		t.Fatalf("immediate retry = (%v, %v), want issued", issued, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("transaction expectations: %v", err)
	}
}

func TestResetPasswordInvalidatesChallengesAndSessionsAtomically(t *testing.T) {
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
	repo := NewPasswordResetRepo(&Data{primary: db}, nil, kratoslog.NewStdLogger(io.Discard))
	expiresAt := time.Now().Add(time.Hour)
	tokenRows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"token_hash", "user_id", "expires_at"}).
			AddRow("token-hash", int64(7), expiresAt)
	}

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "password_reset_tokens"`).
		WillReturnRows(tokenRows())
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT "id" FROM "users"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	mock.ExpectQuery(`SELECT \* FROM "password_reset_tokens"`).
		WillReturnRows(tokenRows())
	mock.ExpectExec(`UPDATE "users" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "password_reset_tokens" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "mfa_login_challenges" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "sessions" SET`).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	userID, ok, err := repo.ResetPassword(context.Background(), "token-hash", "new-password-hash")
	if err != nil || !ok || userID != 7 {
		t.Fatalf("ResetPassword() = (%d, %v, %v), want 7, true, nil", userID, ok, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
