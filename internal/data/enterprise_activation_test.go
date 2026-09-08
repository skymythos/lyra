package data

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestEnterpriseActivationRollsBackBeforeActivatedWhenWorkspaceCreationFails(t *testing.T) {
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
	repo := &enterpriseRepo{data: &Data{primary: db}, log: log.NewHelper(log.DefaultLogger)}
	now := time.Now()

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "enterprise_applications".*FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "email", "company_name", "status", "invite_code_hash",
			"invite_code_expires_at", "activated_at", "created_at", "updated_at",
		}).AddRow(42, "owner@example.com", "Acme", "approved", "invite-hash", now.Add(time.Hour), nil, now, now))
	mock.ExpectQuery(`SELECT .* FROM "users".*email_normalized.*LIMIT`).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "email", "email_normalized", "password_hash", "name", "status",
			"locale", "timezone", "default_workspace_id", "is_profile_complete",
			"created_at", "updated_at",
		}).AddRow(7, "owner@example.com", "owner@example.com", "hash", "Owner", "active", "zh-CN", "Asia/Shanghai", 8, true, now, now))
	mock.ExpectQuery(`SELECT count\(\*\) FROM "user_mfa_factors"`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO "sessions"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(9))
	mock.ExpectQuery(`INSERT INTO "workspaces"`).WillReturnError(errors.New("workspace insert failed"))
	mock.ExpectRollback()

	result, ok, err := repo.ActivateAndProvision(context.Background(), biz.EnterpriseActivationInput{
		Email: "owner@example.com", InviteCodeHash: "invite-hash", CompanyName: "Acme",
		PrepareSession: func(user *biz.User) (*biz.TokenPair, *biz.SessionRecord, error) {
			return &biz.TokenPair{User: user}, &biz.SessionRecord{
				ID: 9, UserID: user.ID, RefreshTokenHash: "hash",
				ExpiresAt: now.Add(time.Hour), CreatedAt: now,
			}, nil
		},
	})
	if err == nil || err.Error() != "workspace insert failed" {
		t.Fatalf("ActivateAndProvision error = %v", err)
	}
	if ok || result != nil {
		t.Fatalf("activation result = %+v, ok=%v", result, ok)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestEnterpriseActivationRollsBackBeforeActivatedWhenSessionInsertFails(t *testing.T) {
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
	repo := &enterpriseRepo{data: &Data{primary: db}, log: log.NewHelper(log.DefaultLogger)}
	now := time.Now()

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT .* FROM "enterprise_applications".*FOR UPDATE`).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "email", "company_name", "status", "invite_code_hash",
			"invite_code_expires_at", "activated_at", "created_at", "updated_at",
		}).AddRow(42, "owner@example.com", "Acme", "approved", "invite-hash", now.Add(time.Hour), nil, now, now))
	mock.ExpectQuery(`SELECT .* FROM "users".*email_normalized.*LIMIT`).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "email", "email_normalized", "password_hash", "name", "status",
			"locale", "timezone", "default_workspace_id", "is_profile_complete",
			"created_at", "updated_at",
		}).AddRow(7, "owner@example.com", "owner@example.com", "hash", "Owner", "active", "zh-CN", "Asia/Shanghai", 8, true, now, now))
	mock.ExpectQuery(`SELECT count\(\*\) FROM "user_mfa_factors"`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO "sessions"`).WillReturnError(errors.New("session insert failed"))
	mock.ExpectRollback()

	result, ok, err := repo.ActivateAndProvision(context.Background(), biz.EnterpriseActivationInput{
		Email: "owner@example.com", InviteCodeHash: "invite-hash", CompanyName: "Acme",
		PrepareSession: func(user *biz.User) (*biz.TokenPair, *biz.SessionRecord, error) {
			return &biz.TokenPair{User: user}, &biz.SessionRecord{
				ID: 9, UserID: user.ID, RefreshTokenHash: "hash",
				ExpiresAt: now.Add(time.Hour), CreatedAt: now,
			}, nil
		},
	})
	if err == nil || err.Error() != "session insert failed" {
		t.Fatalf("ActivateAndProvision error = %v", err)
	}
	if ok || result != nil {
		t.Fatalf("activation result = %+v, ok=%v", result, ok)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
