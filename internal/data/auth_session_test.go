package data

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSessionModelStoresOnlyHashedDeviceIdentity(t *testing.T) {
	input := &biz.SessionRecord{
		ID: 7, UserID: 9, RefreshTokenHash: "refresh", ParentTokenHash: "parent",
		DeviceInfo: "Mozilla/5.0", DeviceKeyHash: "device-hash", ClientIP: "203.0.113.8",
		ExpiresAt: time.Now().Add(time.Hour), CreatedAt: time.Now(),
	}
	model := sessionModel(input)
	if model.DeviceKeyHash == nil || *model.DeviceKeyHash != "device-hash" {
		t.Fatalf("sessionModel DeviceKeyHash = %#v", model.DeviceKeyHash)
	}
	if model.DeviceInfo != nil {
		t.Fatalf("sessionModel DeviceInfo = %q, want nil", *model.DeviceInfo)
	}
	legacyUA := "legacy combined device info"
	model.DeviceInfo = &legacyUA
	output := toBizSession(model)
	if output.ParentTokenHash != "parent" || output.DeviceInfo != legacyUA || output.DeviceKeyHash != "device-hash" {
		t.Fatalf("toBizSession() legacy read = %#v", output)
	}
}

func TestCreateRootSessionUpsertsDeviceAndPrunesToFive(t *testing.T) {
	repo, mock := newSessionRepoSQLMock(t)
	now := time.Now().UTC()
	session := &biz.SessionRecord{
		ID: 7, UserID: 9, RefreshTokenHash: "refresh",
		DeviceInfo: "Mozilla/5.0", DeviceKeyHash: "device-hash", ClientIP: "203.0.113.8",
		ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(session.UserID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO "sessions"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(session.ID))
	mock.ExpectExec(`INSERT INTO user_login_devices`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM user_login_devices(?s).*LIMIT \$3`).
		WithArgs(session.UserID, session.UserID, biz.RecentLoginDeviceLimit).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	if err := repo.CreateRoot(context.Background(), session); err != nil {
		t.Fatalf("CreateRoot() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func newSessionRepoSQLMock(t *testing.T) (*sessionRepo, sqlmock.Sqlmock) {
	t.Helper()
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
	return &sessionRepo{data: &Data{primary: db}}, mock
}

func replacementSession() *biz.SessionRecord {
	return &biz.SessionRecord{
		ID: 2, UserID: 7, RefreshTokenHash: "new-hash", ParentTokenHash: "old-hash",
		ExpiresAt: time.Now().Add(time.Hour), CreatedAt: time.Now(),
	}
}

func TestSessionRotateRollsBackRevocationWhenReplacementInsertFails(t *testing.T) {
	repo, mock := newSessionRepoSQLMock(t)
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "sessions" SET "revoked_at"=\$1 WHERE id = \$2 AND revoked_at IS NULL AND expires_at > \$3`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`INSERT INTO "sessions"`).WillReturnError(errors.New("insert failed"))
	mock.ExpectRollback()

	rotated, err := repo.Rotate(context.Background(), 1, replacementSession())
	if err == nil || rotated {
		t.Fatalf("Rotate() = (%v, %v), want false and insert error", rotated, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSessionRotateCASDoesNotCreateAfterConcurrentRevocation(t *testing.T) {
	repo, mock := newSessionRepoSQLMock(t)
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "sessions" SET "revoked_at"=\$1 WHERE id = \$2 AND revoked_at IS NULL AND expires_at > \$3`).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectCommit()

	rotated, err := repo.Rotate(context.Background(), 1, replacementSession())
	if err != nil || rotated {
		t.Fatalf("Rotate() = (%v, %v), want false, nil", rotated, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRevokeAllForUserUsesAuthUserLock(t *testing.T) {
	repo, mock := newSessionRepoSQLMock(t)
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "sessions" SET "revoked_at"=\$1 WHERE user_id = \$2 AND revoked_at IS NULL`).
		WithArgs(sqlmock.AnyArg(), int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	if err := repo.RevokeAllForUser(context.Background(), 7); err != nil {
		t.Fatalf("RevokeAllForUser() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUpdatePasswordHashInvalidatesChallengesAndSessionsAtomically(t *testing.T) {
	sessionRepo, mock := newSessionRepoSQLMock(t)
	repo := &authRepo{data: sessionRepo.data}
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "users" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "mfa_login_challenges" SET`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`UPDATE "sessions" SET`).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	if err := repo.UpdatePasswordHash(context.Background(), 7, "new-hash"); err != nil {
		t.Fatalf("UpdatePasswordHash() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestCreateMFAChallengeUsesAuthUserLock(t *testing.T) {
	sessionRepo, mock := newSessionRepoSQLMock(t)
	repo := &mfaRepo{data: sessionRepo.data}
	now := time.Now().UTC()
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock`).
		WithArgs(int64(7)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT count\(\*\) FROM "users"`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectExec(`INSERT INTO "mfa_login_challenges"`).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	err := repo.CreateLoginChallenge(context.Background(), biz.MFAChallenge{
		TokenHash: "challenge-hash",
		UserID:    7,
		ExpiresAt: now.Add(time.Minute),
		CreatedAt: now,
	})
	if err != nil {
		t.Fatalf("CreateLoginChallenge() error = %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
