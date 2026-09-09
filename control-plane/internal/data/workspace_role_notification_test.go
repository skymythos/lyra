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

func newWorkspaceRoleNotificationTestRepo(db *gorm.DB) *workspaceRepo {
	return &workspaceRepo{
		data:  &Data{primary: db},
		crypt: configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
	}
}

func TestAppendMemberRoleChangeWritesSiteNotificationAndMailOutbox(t *testing.T) {
	db, mock := newNotificationSQLMock(t)
	repo := newWorkspaceRoleNotificationTestRepo(db)
	userID := int64(42)
	member := &WorkspaceMember{ID: 3, WorkspaceID: 2, UserID: &userID, Email: "member@example.com", Role: biz.RoleManager}
	workspace := &Workspace{ID: 2, Type: biz.WorkspaceTypeEnterprise, Label: "Acme"}

	mock.ExpectBegin()
	expectRoleChangeActor(mock, "Alex", "alex@example.com")
	mock.ExpectQuery(`INSERT INTO "notifications"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(2))
	mock.ExpectCommit()

	err := db.WithContext(context.Background()).Transaction(func(tx *gorm.DB) error {
		got, err := repo.appendMemberRoleChange(tx, member, workspace, biz.RoleMember, &biz.MemberRoleChange{SourceRef: "member_role_change:123", ActorUserID: 99})
		if got != userID {
			t.Fatalf("notification user = %d, want %d", got, userID)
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

func TestAppendMemberRoleChangeFailureRollsBackCallerTransaction(t *testing.T) {
	db, mock := newNotificationSQLMock(t)
	repo := newWorkspaceRoleNotificationTestRepo(db)
	userID := int64(42)
	member := &WorkspaceMember{ID: 3, WorkspaceID: 2, UserID: &userID, Email: "member@example.com", Role: biz.RoleManager}
	workspace := &Workspace{ID: 2, Type: biz.WorkspaceTypeEnterprise, Label: "Acme"}

	mock.ExpectBegin()
	expectRoleChangeActor(mock, "Alex", "alex@example.com")
	mock.ExpectQuery(`INSERT INTO "notifications"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).WillReturnError(errors.New("outbox unavailable"))
	mock.ExpectRollback()

	err := db.WithContext(context.Background()).Transaction(func(tx *gorm.DB) error {
		_, err := repo.appendMemberRoleChange(tx, member, workspace, biz.RoleMember, &biz.MemberRoleChange{SourceRef: "member_role_change:123", ActorUserID: 99})
		return err
	})
	if err == nil {
		t.Fatal("expected outbox failure")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateMemberRollsBackRoleMutationWhenMailOutboxFails(t *testing.T) {
	db, mock := newNotificationSQLMock(t)
	repo := newWorkspaceRoleNotificationTestRepo(db)
	userID := int64(42)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "workspace_members" WHERE id = \$1 AND workspace_id = \$2.*FOR UPDATE`).
		WithArgs(int64(3), int64(2), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "workspace_id", "user_id", "email", "role", "status"}).
			AddRow(int64(3), int64(2), userID, "member@example.com", biz.RoleManager, biz.MemberActive))
	mock.ExpectQuery(`SELECT "type","owner_user_id","label" FROM "workspaces" WHERE id = \$1`).
		WithArgs(int64(2), 1).
		WillReturnRows(sqlmock.NewRows([]string{"type", "owner_user_id", "label"}).
			AddRow(biz.WorkspaceTypeEnterprise, int64(1), "Acme"))
	mock.ExpectExec(`UPDATE "workspace_members" SET "role"=\$1,"updated_at"=\$2 WHERE id = \$3 AND workspace_id = \$4`).
		WithArgs(biz.RoleMember, sqlmock.AnyArg(), int64(3), int64(2)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	expectRoleChangeActor(mock, "Alex", "alex@example.com")
	mock.ExpectQuery(`INSERT INTO "notifications"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	mock.ExpectQuery(`INSERT INTO "event_outbox"`).WillReturnError(errors.New("outbox unavailable"))
	mock.ExpectRollback()

	_, err := repo.UpdateMember(context.Background(), 2, 3, map[string]any{"role": biz.RoleMember}, &biz.MemberRoleChange{SourceRef: "member_role_change:123", ActorUserID: 99})
	if err == nil {
		t.Fatal("expected outbox failure to roll back role mutation")
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestUpdateMemberDoesNotNotifyWhenLockedRoleAlreadyMatches(t *testing.T) {
	db, mock := newNotificationSQLMock(t)
	repo := newWorkspaceRoleNotificationTestRepo(db)
	userID := int64(42)

	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT \* FROM "workspace_members" WHERE id = \$1 AND workspace_id = \$2.*FOR UPDATE`).
		WithArgs(int64(3), int64(2), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "workspace_id", "user_id", "email", "role", "status"}).
			AddRow(int64(3), int64(2), userID, "member@example.com", biz.RoleMember, biz.MemberActive))
	mock.ExpectQuery(`SELECT "type","owner_user_id","label" FROM "workspaces" WHERE id = \$1`).
		WithArgs(int64(2), 1).
		WillReturnRows(sqlmock.NewRows([]string{"type", "owner_user_id", "label"}).
			AddRow(biz.WorkspaceTypeEnterprise, int64(1), "Acme"))
	mock.ExpectCommit()
	mock.ExpectQuery(`SELECT \* FROM "workspace_members" WHERE id = \$1 AND workspace_id = \$2`).
		WithArgs(int64(3), int64(2), 1).
		WillReturnRows(sqlmock.NewRows([]string{"id", "workspace_id", "user_id", "email", "role", "status"}).
			AddRow(int64(3), int64(2), userID, "member@example.com", biz.RoleMember, biz.MemberActive))

	member, err := repo.UpdateMember(context.Background(), 2, 3, map[string]any{"role": biz.RoleMember}, &biz.MemberRoleChange{SourceRef: "member_role_change:123", ActorUserID: 99})
	if err != nil {
		t.Fatal(err)
	}
	if member.Role != biz.RoleMember || member.PreviousRole != "" {
		t.Fatalf("member = %+v", member)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestAppendMemberRoleChangeSeparatesSiteAndEmailEligibility(t *testing.T) {
	tests := []struct {
		name     string
		userID   *int64
		email    string
		wantSite bool
		wantMail bool
	}{
		{name: "site only for invalid email", userID: ptrInt64(42), email: "invalid", wantSite: true},
		{name: "mail only for pending account", email: "invitee@example.com", wantMail: true},
		{name: "neither without account or email", email: "invalid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock := newNotificationSQLMock(t)
			repo := newWorkspaceRoleNotificationTestRepo(db)
			if tt.wantSite || tt.wantMail {
				expectRoleChangeActor(mock, "Alex", "alex@example.com")
			}
			if tt.wantSite {
				mock.ExpectQuery(`INSERT INTO "notifications"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
			}
			if tt.wantMail {
				mock.ExpectQuery(`INSERT INTO "event_outbox"`).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(2))
			}
			_, err := repo.appendMemberRoleChange(db.Session(&gorm.Session{SkipDefaultTransaction: true}), &WorkspaceMember{
				ID: 3, WorkspaceID: 2, UserID: tt.userID, Email: tt.email, Role: biz.RoleManager,
			}, &Workspace{ID: 2, Type: biz.WorkspaceTypeEnterprise, Label: "Acme"}, biz.RoleMember, &biz.MemberRoleChange{SourceRef: "member_role_change:123", ActorUserID: 99})
			if err != nil {
				t.Fatal(err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func ptrInt64(value int64) *int64 { return &value }

func expectRoleChangeActor(mock sqlmock.Sqlmock, name, email string) {
	mock.ExpectQuery(`SELECT "name","email" FROM "users" WHERE id = \$1 LIMIT \$2`).
		WithArgs(int64(99), 1).
		WillReturnRows(sqlmock.NewRows([]string{"name", "email"}).AddRow(name, email))
}
