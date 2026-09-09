package data

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"gorm.io/gorm"
)

func newAPIKeyChangeTestRepo(db *gorm.DB) *apiKeyRepo {
	return &apiKeyRepo{
		data:  &Data{primary: db},
		crypt: configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
	}
}

func TestAppendAPIKeyChangeWritesSiteNotificationAndMailOutboxInCallerTransaction(t *testing.T) {
	db, mock := newNotificationSQLMock(t)
	repo := newAPIKeyChangeTestRepo(db)
	ownerID := int64(42)
	key := &APIKey{ID: 50, WorkspaceID: 2, OwnerUserID: &ownerID, Name: "member-prod", SecretPrefix: "sk-apg-abc...xyz"}

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT u.email, w.label AS workspace_label FROM workspaces AS w JOIN workspace_members AS wm`).
		WithArgs(int64(42), int64(2), biz.WorkspaceTypeEnterprise, biz.MemberActive, "active", 1).
		WillReturnRows(sqlmock.NewRows([]string{"email", "workspace_label"}).AddRow("member@example.com", "Acme"))
	mock.ExpectQuery(`INSERT INTO "notifications"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(2))
	mock.ExpectCommit()

	err := db.WithContext(context.Background()).Transaction(func(tx *gorm.DB) error {
		userID, err := repo.appendAPIKeyChange(tx, key, &biz.APIKeyChange{Action: biz.APIKeyChangeRotated, ActorUserID: 1})
		if userID != 42 {
			t.Fatalf("recipient user id = %d, want 42", userID)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAppendAPIKeyChangeFailureRollsBackCallerTransaction(t *testing.T) {
	db, mock := newNotificationSQLMock(t)
	repo := newAPIKeyChangeTestRepo(db)
	ownerID := int64(42)
	key := &APIKey{ID: 50, WorkspaceID: 2, OwnerUserID: &ownerID, Name: "member-prod", SecretPrefix: "sk-apg-abc...xyz"}

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT u.email, w.label AS workspace_label FROM workspaces AS w JOIN workspace_members AS wm`).
		WithArgs(int64(42), int64(2), biz.WorkspaceTypeEnterprise, biz.MemberActive, "active", 1).
		WillReturnRows(sqlmock.NewRows([]string{"email", "workspace_label"}).AddRow("member@example.com", "Acme"))
	mock.ExpectQuery(`INSERT INTO "notifications"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WillReturnError(errors.New("outbox unavailable"))
	mock.ExpectRollback()

	err := db.WithContext(context.Background()).Transaction(func(tx *gorm.DB) error {
		_, err := repo.appendAPIKeyChange(tx, key, &biz.APIKeyChange{Action: biz.APIKeyChangeDisabled, ActorUserID: 1})
		return err
	})
	if err == nil {
		t.Fatal("expected outbox error to roll back caller transaction")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAppendAPIKeyChangeSkipsSelfChange(t *testing.T) {
	db, mock := newNotificationSQLMock(t)
	repo := newAPIKeyChangeTestRepo(db)
	ownerID := int64(42)
	userID, err := repo.appendAPIKeyChange(db, &APIKey{OwnerUserID: &ownerID}, &biz.APIKeyChange{Action: biz.APIKeyChangeDisabled, ActorUserID: 42})
	if err != nil || userID != 0 {
		t.Fatalf("self change result = (%d, %v), want (0, nil)", userID, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateLimitsWithSameValueDoesNotWriteOrNotify(t *testing.T) {
	db, mock := newNotificationSQLMock(t)
	repo := newAPIKeyChangeTestRepo(db)
	limit := int64(100)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "api_keys" WHERE id = \$1 AND workspace_id = \$2 ORDER BY "api_keys"\."id" LIMIT \$3`).
		WithArgs(int64(50), int64(2), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "owner_user_id", "name", "day_limit_usd_cents", "status",
		}).AddRow(int64(50), int64(2), int64(42), "member-prod", limit, biz.APIKeyActive))
	mock.ExpectCommit()
	mock.ExpectQuery(`SELECT api_keys\.id, .* AS owner_name FROM "api_keys"`).
		WithArgs(int64(50), int64(2), biz.APIKeyDeleted, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "owner_user_id", "name", "day_limit_usd_cents", "status",
		}).AddRow(int64(50), int64(2), int64(42), "member-prod", limit, biz.APIKeyActive))

	key, err := repo.UpdateLimits(context.Background(), 2, 50, biz.APIKeyLimits{SetDay: true, DayLimitUsdCents: &limit}, &biz.APIKeyChange{Action: biz.APIKeyChangeLimitsUpdated, ActorUserID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if key == nil || key.DayLimitUsdCents == nil || *key.DayLimitUsdCents != limit {
		t.Fatalf("key = %+v", key)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateLimitsRollsBackMutationWhenMailOutboxFails(t *testing.T) {
	db, mock := newNotificationSQLMock(t)
	repo := newAPIKeyChangeTestRepo(db)
	oldLimit := int64(100)
	newLimit := int64(200)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "api_keys" WHERE id = \$1 AND workspace_id = \$2 ORDER BY "api_keys"\."id" LIMIT \$3`).
		WithArgs(int64(50), int64(2), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "owner_user_id", "name", "secret_prefix", "day_limit_usd_cents", "status",
		}).AddRow(int64(50), int64(2), int64(42), "member-prod", "sk-apg-abc...xyz", oldLimit, biz.APIKeyActive))
	mock.ExpectExec(`UPDATE "api_keys" SET "day_limit_usd_cents"=\$1,"updated_at"=\$2 WHERE id = \$3 AND workspace_id = \$4`).
		WithArgs(&newLimit, sqlmock.AnyArg(), int64(50), int64(2)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`SELECT u.email, w.label AS workspace_label FROM workspaces AS w JOIN workspace_members AS wm`).
		WithArgs(int64(42), int64(2), biz.WorkspaceTypeEnterprise, biz.MemberActive, "active", 1).
		WillReturnRows(sqlmock.NewRows([]string{"email", "workspace_label"}).AddRow("member@example.com", "Acme"))
	mock.ExpectQuery(`INSERT INTO "notifications"`).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).
		WillReturnError(errors.New("outbox unavailable"))
	mock.ExpectRollback()

	_, err := repo.UpdateLimits(context.Background(), 2, 50, biz.APIKeyLimits{SetDay: true, DayLimitUsdCents: &newLimit}, &biz.APIKeyChange{Action: biz.APIKeyChangeLimitsUpdated, ActorUserID: 1})
	if err == nil {
		t.Fatal("expected outbox failure to roll back API-key limit update")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestSetStatusWithSameValueDoesNotWriteOrNotify(t *testing.T) {
	db, mock := newNotificationSQLMock(t)
	repo := newAPIKeyChangeTestRepo(db)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "api_keys" WHERE id = \$1 AND workspace_id = \$2 ORDER BY "api_keys"\."id" LIMIT \$3`).
		WithArgs(int64(50), int64(2), 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "owner_user_id", "name", "status",
		}).AddRow(int64(50), int64(2), int64(42), "member-prod", biz.APIKeyDisabled))
	mock.ExpectCommit()
	mock.ExpectQuery(`SELECT api_keys\.id, .* AS owner_name FROM "api_keys"`).
		WithArgs(int64(50), int64(2), biz.APIKeyDeleted, 1).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "workspace_id", "owner_user_id", "name", "status",
		}).AddRow(int64(50), int64(2), int64(42), "member-prod", biz.APIKeyDisabled))

	key, err := repo.SetStatus(context.Background(), 2, 50, biz.APIKeyDisabled, &biz.APIKeyChange{Action: biz.APIKeyChangeDisabled, ActorUserID: 1})
	if err != nil {
		t.Fatal(err)
	}
	if key == nil || key.Status != biz.APIKeyDisabled {
		t.Fatalf("key = %+v", key)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
