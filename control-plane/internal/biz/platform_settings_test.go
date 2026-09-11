package biz

import (
	"context"
	"testing"
)

type platformRepoStub struct {
	members    map[int64]*Member
	lastFields map[string]any
}

func (r *platformRepoStub) GetSettings(context.Context) (*PlatformSettings, error) {
	return &PlatformSettings{CreatorUserID: 1, Label: "Mars", Timezone: "UTC"}, nil
}
func (r *platformRepoStub) UpdateSettings(_ context.Context, fields map[string]any) (*PlatformSettings, error) {
	r.lastFields = fields
	return &PlatformSettings{CreatorUserID: 1, Label: "Mars", Timezone: "UTC"}, nil
}
func (r *platformRepoStub) ListMembers(context.Context, string, string, int, int) ([]*Member, int64, error) {
	return nil, 0, nil
}
func (r *platformRepoStub) GetMember(_ context.Context, id int64) (*Member, error) {
	return r.members[id], nil
}
func (r *platformRepoStub) CreateMemberAccount(_ context.Context, in NewUserInput) (*Member, error) {
	return &Member{UserID: 2, Email: in.Email, Name: in.Name, Role: RoleMember, AccessStatus: AccessActive}, nil
}
func (r *platformRepoStub) UpdateMember(_ context.Context, id int64, fields map[string]any) (*Member, error) {
	r.lastFields = fields
	m := *r.members[id]
	if role, ok := fields["role"].(string); ok {
		m.Role = role
	}
	return &m, nil
}
func (r *platformRepoStub) SetMemberAccessStatus(_ context.Context, id int64, status string) (*Member, int64, error) {
	m := *r.members[id]
	m.AccessStatus = status
	return &m, 1, nil
}
func (r *platformRepoStub) RemoveMemberAccess(context.Context, int64) (int64, error) { return 1, nil }

type identityRepoStub map[int64]*UserIdentity

func (r identityRepoStub) ResolveUserIdentity(_ context.Context, id int64) (*UserIdentity, error) {
	return r[id], nil
}

func TestPlatformUsecaseRequiresAdminForMemberList(t *testing.T) {
	identity := NewIdentityUsecase(identityRepoStub{2: {UserID: 2, Role: RoleMember}})
	uc := NewPlatformUsecase(&platformRepoStub{}, identity)
	if _, _, err := uc.ListMembers(context.Background(), 2, "", "all", 0, 20); err == nil {
		t.Fatal("member was allowed to list all users")
	}
}

func TestPlatformCreatorCannotBeSuspended(t *testing.T) {
	repo := &platformRepoStub{members: map[int64]*Member{1: {
		UserID: 1, Role: RoleAdmin, AccountStatus: "active", AccessStatus: AccessActive, IsPlatformCreator: true,
	}}}
	uc := NewPlatformUsecase(repo, NewIdentityUsecase(identityRepoStub{1: {UserID: 1, Role: RoleAdmin}}))
	status := AccessSuspended
	if _, err := uc.UpdateMember(context.Background(), UpdateMemberInput{ActorUserID: 1, UserID: 1, AccessStatus: &status}); err == nil {
		t.Fatal("platform creator suspension was accepted")
	}
}

func TestResolveAssignableUserScopesMembersToSelf(t *testing.T) {
	repo := &platformRepoStub{members: map[int64]*Member{3: {
		UserID: 3, Role: RoleMember, AccountStatus: "active", AccessStatus: AccessActive,
	}}}
	uc := NewPlatformUsecase(repo, NewIdentityUsecase(identityRepoStub{2: {UserID: 2, Role: RoleMember}}))
	if _, err := uc.ResolveAssignableUser(context.Background(), 2, 3); err == nil {
		t.Fatal("member was allowed to target another user")
	}
}
