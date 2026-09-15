package biz

import (
	"context"
	"testing"
)

type platformRepoStub struct {
	members        map[int64]*Member
	lastFields     map[string]any
	lastNewMember  NewUserInput
	lastListFilter MemberListFilter
}

func (r *platformRepoStub) GetSettings(context.Context) (*PlatformSettings, error) {
	return &PlatformSettings{CreatorUserID: 1, Label: "Mars", Timezone: "UTC"}, nil
}
func (r *platformRepoStub) UpdateSettings(_ context.Context, fields map[string]any) (*PlatformSettings, error) {
	r.lastFields = fields
	return &PlatformSettings{CreatorUserID: 1, Label: "Mars", Timezone: "UTC"}, nil
}
func (r *platformRepoStub) ListMembers(_ context.Context, filter MemberListFilter, _, _ int) ([]*Member, int64, error) {
	r.lastListFilter = filter
	return nil, 0, nil
}
func (r *platformRepoStub) GetMember(_ context.Context, id int64) (*Member, error) {
	return r.members[id], nil
}
func (r *platformRepoStub) CreateMemberAccount(_ context.Context, in NewUserInput) (*Member, error) {
	r.lastNewMember = in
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
	if _, _, err := uc.ListMembers(context.Background(), 2, MemberListFilter{AccessStatus: "all"}, 0, 20); err == nil {
		t.Fatal("member was allowed to list all users")
	}
}

func TestListMembersRejectsInvalidRoleAndPassesFilters(t *testing.T) {
	repo := &platformRepoStub{members: map[int64]*Member{1: {
		UserID: 1, Role: RoleAdmin, AccountStatus: "active", AccessStatus: AccessActive,
	}}}
	uc := NewPlatformUsecase(repo, NewIdentityUsecase(identityRepoStub{1: {UserID: 1, Role: RoleAdmin}}))
	ctx := context.Background()

	if _, _, err := uc.ListMembers(ctx, 1, MemberListFilter{Role: "owner"}, 0, 20); err == nil {
		t.Fatal("invalid role accepted")
	}

	filter := MemberListFilter{Query: "  ann  ", AccessStatus: AccessActive, Role: RoleAdmin}
	if _, _, err := uc.ListMembers(ctx, 1, filter, 0, 20); err != nil {
		t.Fatal(err)
	}
	if repo.lastListFilter.Query != "ann" || repo.lastListFilter.AccessStatus != AccessActive || repo.lastListFilter.Role != RoleAdmin {
		t.Fatalf("filters not propagated: %+v", repo.lastListFilter)
	}
}

func TestCreateMemberAccountAppliesRoleAndAccessStatus(t *testing.T) {
	repo := &platformRepoStub{members: map[int64]*Member{1: {
		UserID: 1, Role: RoleAdmin, AccountStatus: "active", AccessStatus: AccessActive,
	}}}
	identity := NewIdentityUsecase(identityRepoStub{1: {UserID: 1, Role: RoleAdmin}})
	uc := NewPlatformUsecase(repo, identity)
	ctx := context.Background()

	if _, err := uc.CreateMemberAccount(ctx, CreateMemberAccountInput{
		ActorUserID: 1, Name: "Ann", Email: "ann@example.com", Password: "password1",
		Role: RoleAdmin, AccessStatus: AccessSuspended,
	}); err != nil {
		t.Fatal(err)
	}
	if repo.lastNewMember.Role != RoleAdmin || repo.lastNewMember.AccessStatus != AccessSuspended {
		t.Fatalf("role/access_status not propagated: %+v", repo.lastNewMember)
	}

	if _, err := uc.CreateMemberAccount(ctx, CreateMemberAccountInput{
		ActorUserID: 1, Name: "Ann", Email: "ann2@example.com", Password: "password1", Role: "owner",
	}); err == nil {
		t.Fatal("invalid role accepted")
	}
	if _, err := uc.CreateMemberAccount(ctx, CreateMemberAccountInput{
		ActorUserID: 1, Name: "Ann", Email: "ann3@example.com", Password: "password1", AccessStatus: "disabled",
	}); err == nil {
		t.Fatal("invalid access_status accepted")
	}

	if _, err := uc.CreateMemberAccount(ctx, CreateMemberAccountInput{
		ActorUserID: 1, Name: "Ann", Email: "ann4@example.com", Password: "password1",
	}); err != nil {
		t.Fatal(err)
	}
	if repo.lastNewMember.Role != RoleMember || repo.lastNewMember.AccessStatus != AccessActive {
		t.Fatalf("empty role/access_status must default to member/active: %+v", repo.lastNewMember)
	}
}

func TestCreateMemberAccountPropagatesSpendLimits(t *testing.T) {
	repo := &platformRepoStub{members: map[int64]*Member{1: {
		UserID: 1, Role: RoleAdmin, AccountStatus: "active", AccessStatus: AccessActive,
	}}}
	identity := NewIdentityUsecase(identityRepoStub{1: {UserID: 1, Role: RoleAdmin}})
	uc := NewPlatformUsecase(repo, identity)
	ctx := context.Background()
	day, d30 := int64(1000), int64(20000)

	if _, err := uc.CreateMemberAccount(ctx, CreateMemberAccountInput{
		ActorUserID: 1, Name: "Ann", Email: "ann5@example.com", Password: "password1",
		SpendLimitsProvided: true, DayLimitUsdCents: &day, D30LimitUsdCents: &d30,
	}); err != nil {
		t.Fatal(err)
	}
	got := repo.lastNewMember
	if !got.SpendLimitsProvided || got.DayLimitUsdCents == nil || *got.DayLimitUsdCents != 1000 ||
		got.D7LimitUsdCents != nil || got.D30LimitUsdCents == nil || *got.D30LimitUsdCents != 20000 {
		t.Fatalf("spend limits not propagated: %+v", got)
	}

	if _, err := uc.CreateMemberAccount(ctx, CreateMemberAccountInput{
		ActorUserID: 1, Name: "Ann", Email: "ann6@example.com", Password: "password1",
	}); err != nil {
		t.Fatal(err)
	}
	if repo.lastNewMember.SpendLimitsProvided {
		t.Fatal("no-limit input must leave SpendLimitsProvided false")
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
