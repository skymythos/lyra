package biz

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type workspaceTestRepo struct {
	roles            map[[2]int64]string // (userID, wsID) -> role
	accesses         map[[2]int64]*WorkspaceAccess
	enterpriseOwned  int64
	created          *Workspace
	invitedMember    *Member
	invite           *Invite
	member           *Member
	memberByEmail    *Member
	resentMarks      int
	resentTokenHash  string
	resentExpiresAt  time.Time
	resendQueueErr   error
	userEmail        string
	userDisplayName  string
	userDisplayErr   error
	displayLookups   []int64
	resentMail       MailIntent
	inviteConsumed   bool
	myInvites        []*MyInvite
	inviteRejected   bool
	memberUpdates    map[string]any
	updateWorkspace  int64
	disabledKeys     int64
	inviteRevoked    bool
	lifecycleErr     error
	workspace        *Workspace
	memberRoleChange *MemberRoleChange
	workspaceFields  map[string]any
}

var _ WorkspaceRepo = (*workspaceTestRepo)(nil)

func newWorkspaceTestRepo() *workspaceTestRepo {
	return &workspaceTestRepo{
		roles:           map[[2]int64]string{},
		accesses:        map[[2]int64]*WorkspaceAccess{},
		userDisplayName: "Workspace Owner",
	}
}

func (r *workspaceTestRepo) ListForUser(_ context.Context, userID int64) ([]*Workspace, error) {
	var out []*Workspace
	for k, role := range r.roles {
		if k[0] == userID {
			out = append(out, &Workspace{ID: k[1], Type: WorkspaceTypePersonal, Role: role})
		}
	}
	return out, nil
}

func (r *workspaceTestRepo) Get(_ context.Context, wsID int64) (*Workspace, error) {
	if r.workspace != nil {
		return r.workspace, nil
	}
	return &Workspace{ID: wsID, Type: WorkspaceTypeEnterprise, Label: "WS"}, nil
}

func (r *workspaceTestRepo) WorkspaceTimezone(_ context.Context, _ int64) (string, error) {
	if r.workspace == nil {
		return DefaultWorkspaceTimezone, nil
	}
	return WorkspaceTimezoneOrDefault(r.workspace.Timezone), nil
}

func (r *workspaceTestRepo) MemberRole(_ context.Context, userID, wsID int64) (string, bool, error) {
	role, ok := r.roles[[2]int64{userID, wsID}]
	return role, ok, nil
}

func (r *workspaceTestRepo) MemberRoleByID(_ context.Context, wsID, memberID int64) (string, bool, error) {
	if r.member == nil || r.member.WorkspaceID != wsID || r.member.ID != memberID {
		return "", false, nil
	}
	return r.member.Role, true, nil
}

func (r *workspaceTestRepo) MemberAccess(_ context.Context, userID, wsID int64) (*WorkspaceAccess, error) {
	if access, ok := r.accesses[[2]int64{userID, wsID}]; ok {
		return access, nil
	}
	role, ok := r.roles[[2]int64{userID, wsID}]
	if !ok {
		return nil, nil
	}
	return &WorkspaceAccess{Role: role, MemberID: 777, IsCreator: role == RoleOwner || role == RoleAdmin}, nil
}

func (r *workspaceTestRepo) Create(_ context.Context, ws *Workspace, ownerUserID int64, _, _ string) (*Workspace, error) {
	ws.ID = 9999
	r.created = ws
	return ws, nil
}

func (r *workspaceTestRepo) Update(_ context.Context, wsID int64, fields map[string]any) (*Workspace, error) {
	r.workspaceFields = fields
	ws := &Workspace{ID: wsID, Type: WorkspaceTypeEnterprise}
	if v, ok := fields["label"].(string); ok {
		ws.Label = v
	}
	if v, ok := fields["timezone"].(string); ok {
		ws.Timezone = v
	}
	if v, ok := fields["api_key_default_limits"].(*APIKeyDefaultLimits); ok {
		ws.APIKeyDefaultLimits = v
	}
	return ws, nil
}

func (r *workspaceTestRepo) CountEnterpriseOwned(_ context.Context, _ int64) (int64, error) {
	return r.enterpriseOwned, nil
}

func (r *workspaceTestRepo) ListMembers(_ context.Context, wsID int64, _, _ string, _, _ int) ([]*Member, int64, error) {
	return []*Member{{ID: 1, WorkspaceID: wsID, Role: RoleOwner, Status: MemberActive}}, 1, nil
}

func (r *workspaceTestRepo) GetMember(_ context.Context, wsID, memberID int64) (*Member, error) {
	return r.member, nil
}

func (r *workspaceTestRepo) GetMemberByEmail(_ context.Context, wsID int64, email string) (*Member, error) {
	return r.memberByEmail, nil
}

func (r *workspaceTestRepo) CountActiveOwners(_ context.Context, wsID int64) (int64, error) {
	return 1, nil
}

func (r *workspaceTestRepo) CreateInvitedMember(_ context.Context, m *Member, inv *Invite) error {
	r.invitedMember = m
	r.invite = inv
	return nil
}

func (r *workspaceTestRepo) ReinviteRemovedMember(_ context.Context, m *Member, inv *Invite) error {
	r.invitedMember = m
	r.invite = inv
	return nil
}

func (r *workspaceTestRepo) UpdateMember(_ context.Context, workspaceID int64, memberID int64, fields map[string]any, roleChange *MemberRoleChange) (*Member, error) {
	r.updateWorkspace = workspaceID
	r.memberUpdates = fields
	r.memberRoleChange = roleChange
	updated := *r.member
	updated.ID = memberID
	if status, ok := fields["status"].(string); ok {
		updated.Status = status
	}
	if role, ok := fields["role"].(string); ok {
		updated.PreviousRole = updated.Role
		updated.Role = role
	}
	return &updated, nil
}

func (r *workspaceTestRepo) SetMemberStatus(_ context.Context, workspaceID, memberID int64, status string) (*Member, int64, error) {
	if r.lifecycleErr != nil {
		return nil, 0, r.lifecycleErr
	}
	r.memberUpdates = map[string]any{"status": status}
	updated := *r.member
	updated.Status = status
	return &updated, r.disabledKeys, nil
}

func (r *workspaceTestRepo) RemoveMemberAccess(_ context.Context, workspaceID, memberID int64) (int64, error) {
	if r.lifecycleErr != nil {
		return 0, r.lifecycleErr
	}
	now := time.Now()
	r.memberUpdates = map[string]any{"status": MemberSuspended, "removed_at": now}
	r.inviteRevoked = true
	return r.disabledKeys, nil
}

func (r *workspaceTestRepo) GetInviteByHash(_ context.Context, hash string) (*Invite, error) {
	if r.invite == nil {
		return nil, nil
	}
	if r.invite.TokenHash != "" && r.invite.TokenHash != hash {
		return nil, nil
	}
	return r.invite, nil
}

func (r *workspaceTestRepo) GetInviteByMember(_ context.Context, memberID int64) (*Invite, error) {
	return r.invite, nil
}

func (r *workspaceTestRepo) ListMyInvites(_ context.Context, email, status string, now time.Time, offset, limit int) ([]*MyInvite, int64, error) {
	items := make([]*MyInvite, 0, len(r.myInvites))
	for _, item := range r.myInvites {
		if NormalizeEmail(item.Invite.Email) != NormalizeEmail(email) {
			continue
		}
		if status != "" && status != "all" && MyInviteStatus(item.Invite, now) != status {
			continue
		}
		items = append(items, item)
	}
	total := len(items)
	if offset >= total {
		return nil, int64(total), nil
	}
	end := offset + limit
	if end > total {
		end = total
	}
	return items[offset:end], int64(total), nil
}

func (r *workspaceTestRepo) GetMyInviteByID(_ context.Context, inviteID int64, email string) (*MyInvite, error) {
	for _, item := range r.myInvites {
		if item.Invite.ID == inviteID && NormalizeEmail(item.Invite.Email) == NormalizeEmail(email) {
			return item, nil
		}
	}
	if r.invite != nil && r.invite.ID == inviteID && NormalizeEmail(r.invite.Email) == NormalizeEmail(email) {
		return &MyInvite{Invite: r.invite, Workspace: &Workspace{ID: r.invite.WorkspaceID}, Role: RoleMember}, nil
	}
	return nil, nil
}

func (r *workspaceTestRepo) UserEmail(_ context.Context, _ int64) (string, error) {
	return r.userEmail, nil
}

func (r *workspaceTestRepo) UserDisplayName(_ context.Context, userID int64) (string, error) {
	r.displayLookups = append(r.displayLookups, userID)
	return r.userDisplayName, r.userDisplayErr
}

func (r *workspaceTestRepo) MarkInviteResentAndEnqueue(_ context.Context, inviteID int64, tokenHash string, expiresAt time.Time, mail MailIntent) error {
	if r.resendQueueErr != nil {
		return r.resendQueueErr
	}
	r.resentMarks++
	r.resentTokenHash = tokenHash
	r.resentExpiresAt = expiresAt
	r.resentMail = mail
	if r.invite != nil {
		r.invite.TokenHash = tokenHash
		r.invite.ExpiresAt = expiresAt
		r.invite.RejectedAt = nil
	}
	return nil
}

func (r *workspaceTestRepo) RejectInvite(_ context.Context, inviteID int64, email string, now time.Time) (bool, error) {
	item, _ := r.GetMyInviteByID(context.Background(), inviteID, email)
	if item == nil || MyInviteStatus(item.Invite, now) != InviteStatusPending {
		return false, nil
	}
	item.Invite.RejectedAt = &now
	r.inviteRejected = true
	return true, nil
}

func (r *workspaceTestRepo) ConsumeInvite(_ context.Context, inviteID, memberID, userID int64) error {
	r.inviteConsumed = true
	return nil
}

func (r *workspaceTestRepo) BackfillMemberDefaultAPIKeys(context.Context) (int64, error) {
	return 0, nil
}

func newTestWorkspaceUsecase() (*WorkspaceUsecase, *workspaceTestRepo) {
	repo := newWorkspaceTestRepo()
	return NewWorkspaceUsecase(repo, nil, nil, nil, nil, log.NewStdLogger(io.Discard)), repo
}

func TestAssertMemberForbidsNonMember(t *testing.T) {
	uc, _ := newTestWorkspaceUsecase()
	_, err := uc.AssertMember(context.Background(), 1, 2)
	if apierr.From(err).Code != apierr.WorkspaceForbidden {
		t.Fatalf("expected WORKSPACE_FORBIDDEN, got %d", apierr.From(err).Code)
	}
}

func TestAssertMemberReturnsRole(t *testing.T) {
	uc, repo := newTestWorkspaceUsecase()
	repo.roles[[2]int64{1, 2}] = RoleAdmin
	role, err := uc.AssertMember(context.Background(), 1, 2)
	if err != nil || role != RoleAdmin {
		t.Fatalf("AssertMember = %q, %v", role, err)
	}
}

func TestEnterpriseRoleMatrixAndCreatorImmutability(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.roles[[2]int64{1, 9}] = RoleAdmin
	repo.roles[[2]int64{2, 9}] = RoleManager
	repo.roles[[2]int64{3, 9}] = RoleMember
	repo.roles[[2]int64{4, 9}] = RoleAdmin
	repo.accesses[[2]int64{1, 9}] = &WorkspaceAccess{Role: RoleAdmin, MemberID: 771, IsCreator: true}
	repo.accesses[[2]int64{4, 9}] = &WorkspaceAccess{Role: RoleAdmin, MemberID: 774, IsCreator: false}
	repo.workspace = &Workspace{ID: 9, Type: WorkspaceTypeEnterprise, OwnerUserID: 1}
	uc := NewWorkspaceUsecase(repo, nil, nil, nil, nil, log.NewStdLogger(io.Discard))
	if _, err := uc.requireManager(context.Background(), 2, 9); err != nil {
		t.Fatalf("manager denied: %v", err)
	}
	if _, err := uc.InviteMember(context.Background(), InviteMemberInput{InviterUserID: 2, WorkspaceID: 9, Email: "x@example.com", Role: RoleAdmin}); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("admin invite role error = %v", err)
	}
	if _, _, err := uc.ListMembers(context.Background(), 3, 9, "", "", 0, 20); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("member ListMembers error = %v", err)
	}
	repo.member = &Member{ID: 11, WorkspaceID: 9, UserID: 1, Role: RoleAdmin, Status: MemberActive}
	role := RoleManager
	if _, err := uc.UpdateMember(context.Background(), UpdateMemberInput{ActorUserID: 1, WorkspaceID: 9, MemberID: 11, Role: &role}); apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("creator role update error = %v", err)
	}
	repo.member = &Member{ID: 12, WorkspaceID: 9, UserID: 3, Role: RoleMember, Status: MemberActive}
	role = RoleAdmin
	member, err := uc.UpdateMember(context.Background(), UpdateMemberInput{ActorUserID: 4, WorkspaceID: 9, MemberID: 12, Role: &role})
	if err != nil || member.Role != RoleAdmin {
		t.Fatalf("admin promote member = %#v, %v", member, err)
	}
	if member.PreviousRole != RoleMember || member.PreviousStatus != MemberActive {
		t.Fatalf("member audit before snapshot = (%q, %q)", member.PreviousRole, member.PreviousStatus)
	}
	repo.member = &Member{ID: 13, WorkspaceID: 9, UserID: 4, Role: RoleAdmin, Status: MemberActive}
	role = RoleMember
	member, err = uc.UpdateMember(context.Background(), UpdateMemberInput{ActorUserID: 1, WorkspaceID: 9, MemberID: 13, Role: &role})
	if err != nil || member.Role != RoleMember {
		t.Fatalf("admin demote non-creator admin = %#v, %v", member, err)
	}
	repo.member = &Member{ID: 13, WorkspaceID: 9, UserID: 4, Role: RoleAdmin, Status: MemberActive}
	if _, err := uc.UpdateMember(context.Background(), UpdateMemberInput{ActorUserID: 2, WorkspaceID: 9, MemberID: 13, Role: &role}); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("manager demote admin error = %v", err)
	}
	if _, err := uc.RemoveMember(context.Background(), 2, 9, 13); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("manager remove admin error = %v", err)
	}
	repo.member = &Member{ID: 12, WorkspaceID: 9, UserID: 3, Role: RoleMember, Status: MemberActive}
	role = RoleAdmin
	if _, err := uc.UpdateMember(context.Background(), UpdateMemberInput{ActorUserID: 2, WorkspaceID: 9, MemberID: 12, Role: &role}); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("manager promote admin error = %v", err)
	}
	if err := uc.RequireTopupAdmin(context.Background(), 1, 9); err != nil {
		t.Fatalf("creator admin topup denied: %v", err)
	}
	if err := uc.RequireTopupAdmin(context.Background(), 4, 9); err != nil {
		t.Fatalf("non-creator admin topup denied: %v", err)
	}
	for _, userID := range []int64{2, 3} {
		if err := uc.RequireTopupAdmin(context.Background(), userID, 9); apierr.From(err).Code != apierr.PermissionDenied {
			t.Fatalf("user %d topup error = %v", userID, err)
		}
	}
	repo.roles[[2]int64{5, 9}] = RoleOwner
	repo.accesses[[2]int64{5, 9}] = &WorkspaceAccess{Role: RoleOwner, MemberID: 778, IsCreator: false}
	if _, err := uc.requireManager(context.Background(), 5, 9); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("non-creator owner manager error = %v", err)
	}
	if err := uc.RequireTopupAdmin(context.Background(), 5, 9); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("non-creator owner topup error = %v", err)
	}
}

func TestAdminSetMemberStatusSuspendsMemberAndDisablesKeys(t *testing.T) {
	uc, repo := newTestWorkspaceUsecase()
	repo.member = &Member{ID: 3, WorkspaceID: 2, UserID: 9, Role: RoleMember, Status: MemberActive}
	repo.disabledKeys = 2

	member, revoked, err := uc.AdminSetMemberStatus(context.Background(), 2, 3, MemberSuspended)
	if err != nil {
		t.Fatalf("AdminSetMemberStatus error = %v", err)
	}
	if member.Status != MemberSuspended || revoked != 2 {
		t.Fatalf("member/revoked = %#v/%d", member, revoked)
	}
	if got := repo.memberUpdates["status"]; got != MemberSuspended {
		t.Fatalf("stored status = %#v", got)
	}
}

func TestAdminMemberMutationsProtectOwner(t *testing.T) {
	uc, repo := newTestWorkspaceUsecase()
	repo.member = &Member{ID: 3, WorkspaceID: 2, UserID: 9, Role: RoleOwner, Status: MemberActive}

	if _, _, err := uc.AdminSetMemberStatus(context.Background(), 2, 3, MemberSuspended); apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("suspend owner error = %v", err)
	}
	if _, err := uc.AdminRemoveMember(context.Background(), 2, 3); apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("remove owner error = %v", err)
	}
}

func TestUpdateMemberRejectsCombinedRoleAndStatusMutation(t *testing.T) {
	uc, repo := newTestWorkspaceUsecase()
	repo.roles[[2]int64{1, 2}] = RoleOwner
	repo.member = &Member{ID: 3, WorkspaceID: 2, UserID: 9, Role: RoleMember, Status: MemberActive}
	role := RoleOwner
	status := MemberSuspended

	_, err := uc.UpdateMember(context.Background(), UpdateMemberInput{
		ActorUserID: 1, WorkspaceID: 2, MemberID: 3, Role: &role, Status: &status,
	})
	if apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("combined mutation error = %v", err)
	}
}

func TestUpdateMemberPassesWorkspaceScopeToRepo(t *testing.T) {
	uc, repo := newTestWorkspaceUsecase()
	repo.roles[[2]int64{1, 9}] = RoleManager
	repo.member = &Member{ID: 3, WorkspaceID: 9, UserID: 7, Role: RoleMember, Status: MemberActive}
	role := RoleManager

	if _, err := uc.UpdateMember(context.Background(), UpdateMemberInput{
		ActorUserID: 1, WorkspaceID: 9, MemberID: 3, Role: &role,
	}); err != nil {
		t.Fatalf("UpdateMember error = %v", err)
	}
	if repo.updateWorkspace != 9 {
		t.Fatalf("repo workspace scope = %d, want 9", repo.updateWorkspace)
	}
}

func TestUpdateMemberRequestsEnterpriseRoleChangeNotificationOnlyForActualChange(t *testing.T) {
	uc, repo := newTestWorkspaceUsecase()
	repo.roles[[2]int64{1, 9}] = RoleAdmin
	repo.member = &Member{ID: 3, WorkspaceID: 9, UserID: 7, Email: "member@example.com", Role: RoleMember, Status: MemberActive}
	repo.workspace = &Workspace{ID: 9, Type: WorkspaceTypeEnterprise, Label: "Acme"}
	role := RoleManager

	member, err := uc.UpdateMember(context.Background(), UpdateMemberInput{
		ActorUserID: 1, WorkspaceID: 9, MemberID: 3, Role: &role,
	})
	if err != nil {
		t.Fatal(err)
	}
	if member.Role != RoleManager || member.PreviousRole != RoleMember {
		t.Fatalf("member = %+v", member)
	}
	if repo.memberRoleChange == nil || repo.memberRoleChange.SourceRef == "" || repo.memberRoleChange.ActorUserID != 1 {
		t.Fatalf("role change intent = %+v", repo.memberRoleChange)
	}

	repo.member = member
	repo.memberUpdates = nil
	repo.memberRoleChange = nil
	if _, err := uc.UpdateMember(context.Background(), UpdateMemberInput{
		ActorUserID: 1, WorkspaceID: 9, MemberID: 3, Role: &role,
	}); err != nil {
		t.Fatal(err)
	}
	if repo.memberUpdates != nil || repo.memberRoleChange != nil {
		t.Fatalf("no-op role update wrote fields=%v change=%+v", repo.memberUpdates, repo.memberRoleChange)
	}
}

func TestAdminRemoveMemberUsesLogicalRemovalAndRevokesKeys(t *testing.T) {
	uc, repo := newTestWorkspaceUsecase()
	repo.member = &Member{ID: 3, WorkspaceID: 2, UserID: 9, Role: RoleMember, Status: MemberActive}
	repo.disabledKeys = 4

	revoked, err := uc.AdminRemoveMember(context.Background(), 2, 3)
	if err != nil {
		t.Fatalf("AdminRemoveMember error = %v", err)
	}
	if revoked != 4 || repo.memberUpdates["status"] != MemberSuspended || !repo.inviteRevoked {
		t.Fatalf("revoked/status = %d/%#v", revoked, repo.memberUpdates["status"])
	}
}

func TestAdminMemberMutationsMapConcurrentLifecycleChangeToConflict(t *testing.T) {
	uc, repo := newTestWorkspaceUsecase()
	repo.member = &Member{ID: 3, WorkspaceID: 2, UserID: 4, Role: RoleMember, Status: MemberActive}
	repo.lifecycleErr = ErrMemberLifecycleChanged

	if _, _, err := uc.AdminSetMemberStatus(context.Background(), 2, 3, MemberSuspended); apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("set status error code = %v, want conflict", apierr.From(err).Code)
	}
	if _, err := uc.AdminRemoveMember(context.Background(), 2, 3); apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("remove error code = %v, want conflict", apierr.From(err).Code)
	}
}

func TestUpdateRequiresAdmin(t *testing.T) {
	uc, repo := newTestWorkspaceUsecase()
	repo.roles[[2]int64{1, 2}] = RoleMember
	label := "New"
	_, err := uc.Update(context.Background(), 1, 2, UpdateWorkspaceInput{Label: &label})
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("expected PERMISSION_DENIED for member role, got %d", apierr.From(err).Code)
	}
}

func TestWorkspaceTimezoneValidationAndUpdatePermissions(t *testing.T) {
	if got := WorkspaceTimezoneOrDefault("Not/AZone"); got != DefaultWorkspaceTimezone {
		t.Fatalf("fallback timezone = %q", got)
	}
	if got := WorkspaceTimezoneOrDefault("Local"); got != DefaultWorkspaceTimezone {
		t.Fatalf("host-dependent Local fallback timezone = %q", got)
	}
	if got, err := NormalizeWorkspaceTimezone(" America/New_York "); err != nil || got != "America/New_York" {
		t.Fatalf("normalized timezone = %q, %v", got, err)
	}
	if _, err := NormalizeWorkspaceTimezone("Local"); err == nil {
		t.Fatal("host-dependent Local timezone accepted")
	}

	uc, repo := newTestWorkspaceUsecase()
	repo.roles[[2]int64{1, 2}] = RoleManager
	timezone := "America/New_York"
	updated, err := uc.Update(context.Background(), 1, 2, UpdateWorkspaceInput{Timezone: &timezone})
	if err != nil || updated.Timezone != timezone {
		t.Fatalf("manager timezone update = %#v, %v", updated, err)
	}
	invalid := "Not/AZone"
	if _, err := uc.Update(context.Background(), 1, 2, UpdateWorkspaceInput{Timezone: &invalid}); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("invalid timezone error = %v", err)
	}
	repo.roles[[2]int64{2, 2}] = RoleMember
	if _, err := uc.Update(context.Background(), 2, 2, UpdateWorkspaceInput{Timezone: &timezone}); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("member timezone update error = %v", err)
	}
}

func TestUpdateLabelSynchronizesStripeCustomerName(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.roles[[2]int64{1, 2}] = RoleAdmin
	gw := &fakeCustomerGateway{}
	billingRepo := &fakeBillingRepo{existing: &PaymentMethod{WorkspaceID: 2, StripeCustomerID: "cus_2"}}
	provisioner := NewStripeCustomerProvisioner(gw, billingRepo, log.NewStdLogger(io.Discard))
	uc := NewWorkspaceUsecase(repo, nil, nil, nil, provisioner, log.NewStdLogger(io.Discard))

	label := "New Workspace"
	if _, err := uc.Update(context.Background(), 1, 2, UpdateWorkspaceInput{Label: &label}); err != nil {
		t.Fatalf("Update() error = %v", err)
	}
	if len(gw.updates) != 1 || gw.updates[0].CustomerID != "cus_2" || gw.updates[0].WorkspaceName != label {
		t.Fatalf("Stripe name updates = %+v", gw.updates)
	}
}

func TestCreateEnforcesEnterpriseLimit(t *testing.T) {
	uc, repo := newTestWorkspaceUsecase()
	repo.enterpriseOwned = MaxEnterpriseWorkspacesPerUser
	_, err := uc.Create(context.Background(), CreateWorkspaceInput{Label: "X", OwnerUserID: 1})
	if apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("expected CONFLICT at workspace limit, got %d", apierr.From(err).Code)
	}
}

type workspaceTestInviteSigner struct{}

func (workspaceTestInviteSigner) Sign(_, _ int64, _ time.Time) (string, error) {
	return "signed-invite-token", nil
}

func (workspaceTestInviteSigner) Parse(string) (int64, int64, error) {
	return 3, 2, nil
}

type workspaceRecordingInviteSigner struct {
	memberID    int64
	workspaceID int64
}

func (s *workspaceRecordingInviteSigner) Sign(memberID, workspaceID int64, _ time.Time) (string, error) {
	s.memberID = memberID
	s.workspaceID = workspaceID
	return "signed-unregistered-invite-token", nil
}

func (s *workspaceRecordingInviteSigner) Parse(string) (int64, int64, error) {
	return s.memberID, s.workspaceID, nil
}

type workspaceTestInviteMailer struct {
	err error
}

func (m workspaceTestInviteMailer) SendInvite(context.Context, string, string, string, string, string) error {
	return m.err
}

type workspaceInviteMailCall struct {
	email          string
	token          string
	inviterName    string
	workspaceLabel string
	timezone       string
}

type workspaceRecordingInviteMailer struct {
	calls []workspaceInviteMailCall
}

func (m *workspaceRecordingInviteMailer) SendInvite(_ context.Context, email, token, inviterName, workspaceLabel, timezone string) error {
	m.calls = append(m.calls, workspaceInviteMailCall{
		email:          email,
		token:          token,
		inviterName:    inviterName,
		workspaceLabel: workspaceLabel,
		timezone:       timezone,
	})
	return nil
}

func TestInviteMemberUsesServerOwnedInviterDisplayName(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.roles[[2]int64{1, 2}] = RoleOwner
	repo.userDisplayName = "Trusted Admin"
	mailer := &workspaceRecordingInviteMailer{}
	uc := NewWorkspaceUsecase(
		repo,
		nil,
		workspaceTestInviteSigner{},
		mailer,
		nil,
		log.NewStdLogger(io.Discard),
	)

	result, err := uc.InviteMember(context.Background(), InviteMemberInput{
		InviterUserID: 1,
		WorkspaceID:   2,
		Email:         "member@example.com",
		Role:          RoleMember,
	})
	if err != nil {
		t.Fatalf("InviteMember error = %v", err)
	}
	if !result.EmailQueued || len(mailer.calls) != 1 {
		t.Fatalf("email queued/calls = %v/%d, want true/1", result.EmailQueued, len(mailer.calls))
	}
	if got := mailer.calls[0]; got.inviterName != "Trusted Admin" ||
		got.email != "member@example.com" || got.workspaceLabel != "WS" || got.timezone != DefaultWorkspaceTimezone {
		t.Fatalf("invite mail call = %+v", got)
	}
	if len(repo.displayLookups) != 1 || repo.displayLookups[0] != 1 {
		t.Fatalf("display lookups = %v, want [1]", repo.displayLookups)
	}
}

func TestInviteMemberReportsEmailDeliveryFailure(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.roles[[2]int64{1, 2}] = RoleOwner
	uc := NewWorkspaceUsecase(
		repo,
		nil,
		workspaceTestInviteSigner{},
		workspaceTestInviteMailer{err: errors.New("mail channel unavailable")},
		nil,
		log.NewStdLogger(io.Discard),
	)

	result, err := uc.InviteMember(context.Background(), InviteMemberInput{
		InviterUserID: 1,
		WorkspaceID:   2,
		Email:         "member@example.com",
		Role:          RoleMember,
	})
	if err != nil {
		t.Fatalf("InviteMember error = %v", err)
	}
	if result.EmailQueued {
		t.Fatal("email_queued must be false when the outbox rejects the event")
	}
	if repo.invitedMember == nil || repo.invite == nil {
		t.Fatal("the pending invitation must remain persisted for resend")
	}
}

func TestInviteMemberReusesLogicallyRemovedRow(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.roles[[2]int64{1, 2}] = RoleOwner
	removedAt := time.Now().Add(-time.Hour)
	repo.memberByEmail = &Member{
		ID: 77, WorkspaceID: 2, UserID: 9, Email: "member@example.com",
		Role: RoleMember, Status: MemberSuspended, RemovedAt: &removedAt,
	}
	uc := NewWorkspaceUsecase(repo, nil, workspaceTestInviteSigner{}, nil, nil, log.NewStdLogger(io.Discard))

	result, err := uc.InviteMember(context.Background(), InviteMemberInput{
		InviterUserID: 1, WorkspaceID: 2, Email: "member@example.com", Role: RoleMember,
	})
	if err != nil {
		t.Fatalf("InviteMember error = %v", err)
	}
	if result.Member.ID != 77 || repo.invitedMember == nil || repo.invitedMember.ID != 77 {
		t.Fatalf("reinvited member = %#v/%#v", result.Member, repo.invitedMember)
	}
}

func TestInviteMemberRequiresAuthenticatedAdmin(t *testing.T) {
	tests := []struct {
		name   string
		userID int64
		role   string
	}{
		{name: "unauthenticated", userID: 0},
		{name: "ordinary member", userID: 7, role: RoleMember},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := newWorkspaceTestRepo()
			if tt.role != "" {
				repo.roles[[2]int64{tt.userID, 2}] = tt.role
			}
			uc := NewWorkspaceUsecase(
				repo,
				nil,
				workspaceTestInviteSigner{},
				workspaceTestInviteMailer{},
				nil,
				log.NewStdLogger(io.Discard),
			)

			_, err := uc.InviteMember(context.Background(), InviteMemberInput{
				InviterUserID: tt.userID,
				WorkspaceID:   2,
				Email:         "new-user@example.com",
				Role:          RoleMember,
			})
			if err == nil {
				t.Fatal("InviteMember must reject callers without an authenticated admin membership")
			}
			if repo.invitedMember != nil || repo.invite != nil {
				t.Fatal("a rejected caller must not create an invitation")
			}
		})
	}
}

func TestUnregisteredInviteRequiresSameEmailAccountBeforeAcceptance(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.roles[[2]int64{1, 2}] = RoleOwner
	signer := &workspaceRecordingInviteSigner{}
	uc := NewWorkspaceUsecase(
		repo,
		nil,
		signer,
		workspaceTestInviteMailer{},
		nil,
		log.NewStdLogger(io.Discard),
	)

	result, err := uc.InviteMember(context.Background(), InviteMemberInput{
		InviterUserID: 1,
		WorkspaceID:   2,
		Email:         "new-user@example.com",
		Role:          RoleMember,
	})
	if err != nil {
		t.Fatalf("InviteMember error = %v", err)
	}
	if result.Member.UserID != 0 || result.Member.Status != MemberInvited {
		t.Fatalf("unregistered invite member = %#v", result.Member)
	}

	unauthenticated, err := uc.AcceptInvite(context.Background(), AcceptInviteInput{Token: result.Token})
	if err != nil {
		t.Fatalf("unauthenticated AcceptInvite error = %v", err)
	}
	if !unauthenticated.RequiresLogin || repo.inviteConsumed {
		t.Fatal("an unauthenticated invitee must be asked to register or sign in without consuming the invite")
	}

	// Simulate registration/login with the invited email. A non-zero user ID is
	// only available after authentication; the email binding is rechecked by the usecase.
	repo.member = result.Member
	repo.userEmail = "new-user@example.com"
	accepted, err := uc.AcceptInvite(context.Background(), AcceptInviteInput{
		Token:         result.Token,
		CurrentUserID: 9,
	})
	if err != nil {
		t.Fatalf("registered invitee AcceptInvite error = %v", err)
	}
	if accepted.RequiresLogin || !repo.inviteConsumed {
		t.Fatal("the authenticated account with the invited email must be able to accept")
	}
}

func TestResendInviteReturnsDeliveryFailure(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.roles[[2]int64{1, 2}] = RoleOwner
	repo.member = &Member{ID: 3, WorkspaceID: 2, Email: "member@example.com", Status: MemberInvited}
	repo.invite = &Invite{ID: 4, WorkspaceID: 2, MemberID: 3, Email: "member@example.com"}
	repo.resendQueueErr = errors.New("outbox unavailable")
	uc := NewWorkspaceUsecase(
		repo,
		nil,
		workspaceTestInviteSigner{},
		workspaceTestInviteMailer{err: errors.New("mail channel unavailable")},
		nil,
		log.NewStdLogger(io.Discard),
	)

	_, err := uc.ResendInvite(context.Background(), 1, 2, 3)
	if got := apierr.From(err).Code; got != apierr.UpstreamError {
		t.Fatalf("error code = %d, want UpstreamError(%d)", got, apierr.UpstreamError)
	}
	if repo.resentMarks != 0 {
		t.Fatal("failed delivery must not consume the resend quota")
	}
}

func TestResendInvitePersistsReplacementTokenAndExpiry(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.roles[[2]int64{1, 2}] = RoleOwner
	repo.member = &Member{ID: 3, WorkspaceID: 2, Email: "member@example.com", Status: MemberInvited}
	repo.invite = &Invite{ID: 4, WorkspaceID: 2, MemberID: 3, Email: "member@example.com"}
	uc := NewWorkspaceUsecase(
		repo,
		nil,
		workspaceTestInviteSigner{},
		workspaceTestInviteMailer{},
		nil,
		log.NewStdLogger(io.Discard),
	)

	before := time.Now().Add(inviteTTL - time.Minute)
	if _, err := uc.ResendInvite(context.Background(), 1, 2, 3); err != nil {
		t.Fatalf("ResendInvite error = %v", err)
	}
	if repo.resentMarks != 1 {
		t.Fatalf("resent marks = %d, want 1", repo.resentMarks)
	}
	if len(repo.displayLookups) != 1 || repo.displayLookups[0] != 1 {
		t.Fatalf("display lookups = %v, want [1]", repo.displayLookups)
	}
	if got := repo.resentMail.Vars["inviter_name"]; got != "Workspace Owner" {
		t.Fatalf("resent inviter_name = %q, want Workspace Owner", got)
	}
	if repo.resentTokenHash != "4e883c0d6783e83b1be47fa2ab1b93d28b0ee0d45aaf45674863ba5db4a40a13" {
		t.Fatalf("replacement token hash = %q", repo.resentTokenHash)
	}
	if !repo.resentExpiresAt.After(before) {
		t.Fatalf("replacement expiry = %v, want after %v", repo.resentExpiresAt, before)
	}
	repo.userEmail = "member@example.com"
	if _, err := uc.AcceptInvite(context.Background(), AcceptInviteInput{Token: "signed-invite-token", CurrentUserID: 9}); err != nil {
		t.Fatalf("replacement token was not accepted: %v", err)
	}
	if !repo.inviteConsumed {
		t.Fatal("replacement token must consume the invite")
	}
}

func TestAcceptInviteRejectsSupersededToken(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.member = &Member{ID: 3, WorkspaceID: 2, Email: "invited@example.com", Status: MemberInvited}
	repo.invite = &Invite{
		ID: 4, WorkspaceID: 2, MemberID: 3, Email: "invited@example.com", TokenHash: "replacement-token-hash",
	}
	repo.userEmail = "invited@example.com"
	uc := NewWorkspaceUsecase(repo, nil, workspaceTestInviteSigner{}, nil, nil, log.NewStdLogger(io.Discard))

	_, err := uc.AcceptInvite(context.Background(), AcceptInviteInput{Token: "signed-invite-token", CurrentUserID: 9})
	if got := apierr.From(err).Code; got != apierr.InviteTokenInvalid {
		t.Fatalf("error code = %d, want InviteTokenInvalid(%d)", got, apierr.InviteTokenInvalid)
	}
	if repo.inviteConsumed {
		t.Fatal("a superseded token must not consume the invite")
	}
}

func TestAcceptInviteRejectsDifferentAccountEmail(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.member = &Member{ID: 3, WorkspaceID: 2, Email: "invited@example.com", Status: MemberInvited}
	repo.invite = &Invite{ID: 4, WorkspaceID: 2, MemberID: 3, Email: "invited@example.com"}
	repo.userEmail = "other@example.com"
	uc := NewWorkspaceUsecase(repo, nil, workspaceTestInviteSigner{}, nil, nil, log.NewStdLogger(io.Discard))

	_, err := uc.AcceptInvite(context.Background(), AcceptInviteInput{Token: "signed-invite-token", CurrentUserID: 9})
	if got := apierr.From(err).Code; got != apierr.PermissionDenied {
		t.Fatalf("error code = %d, want PermissionDenied(%d)", got, apierr.PermissionDenied)
	}
	if repo.inviteConsumed {
		t.Fatal("a different account email must not consume the invite")
	}
}

func TestAcceptInviteRejectsRevokedInvite(t *testing.T) {
	repo := newWorkspaceTestRepo()
	revokedAt := time.Now()
	repo.member = &Member{ID: 3, WorkspaceID: 2, Email: "invited@example.com", Status: MemberInvited}
	repo.invite = &Invite{
		ID: 4, WorkspaceID: 2, MemberID: 3, Email: "invited@example.com", RevokedAt: &revokedAt,
	}
	repo.userEmail = "invited@example.com"
	uc := NewWorkspaceUsecase(repo, nil, workspaceTestInviteSigner{}, nil, nil, log.NewStdLogger(io.Discard))

	_, err := uc.AcceptInvite(context.Background(), AcceptInviteInput{Token: "signed-invite-token", CurrentUserID: 9})
	if got := apierr.From(err).Code; got != apierr.InviteTokenInvalid {
		t.Fatalf("error code = %d, want InviteTokenInvalid(%d)", got, apierr.InviteTokenInvalid)
	}
	if repo.inviteConsumed {
		t.Fatal("a revoked invite must not be consumed")
	}
}

func TestListMyInvitesIsBoundToAuthenticatedEmail(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.userEmail = " Invited@Example.com "
	now := time.Now()
	repo.myInvites = []*MyInvite{
		{Invite: &Invite{ID: 1, Email: "invited@example.com", ExpiresAt: now.Add(time.Hour)}, Workspace: &Workspace{ID: 10}},
		{Invite: &Invite{ID: 2, Email: "other@example.com", ExpiresAt: now.Add(time.Hour)}, Workspace: &Workspace{ID: 20}},
	}
	uc := NewWorkspaceUsecase(repo, nil, workspaceTestInviteSigner{}, nil, nil, log.NewStdLogger(io.Discard))

	items, total, err := uc.ListMyInvites(context.Background(), 9, InviteStatusPending, 0, 20)
	if err != nil {
		t.Fatalf("ListMyInvites error = %v", err)
	}
	if total != 1 || len(items) != 1 || items[0].Invite.ID != 1 {
		t.Fatalf("ListMyInvites = %#v, total %d", items, total)
	}
}

func TestGetMyInviteByTokenMapsOnlyForRecipient(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.userEmail = "invited@example.com"
	repo.invite = &Invite{
		ID: 4, WorkspaceID: 2, MemberID: 3, Email: "invited@example.com",
		ExpiresAt: time.Now().Add(time.Hour),
	}
	repo.myInvites = []*MyInvite{{
		Invite: repo.invite, Workspace: &Workspace{ID: 2, Label: "Team"}, Role: RoleMember,
	}}
	uc := NewWorkspaceUsecase(repo, nil, workspaceTestInviteSigner{}, nil, nil, log.NewStdLogger(io.Discard))

	item, err := uc.GetMyInvite(context.Background(), 9, 0, "signed-invite-token")
	if err != nil {
		t.Fatalf("GetMyInvite error = %v", err)
	}
	if item.Invite.ID != 4 || item.Workspace.Label != "Team" {
		t.Fatalf("GetMyInvite = %#v", item)
	}

	repo.userEmail = "other@example.com"
	if _, err := uc.GetMyInvite(context.Background(), 9, 0, "signed-invite-token"); apierr.From(err).Code != apierr.ResourceNotFound {
		t.Fatalf("different recipient error = %v", err)
	}
}

func TestRejectMyInviteAndAcceptByIDAreMutuallyExclusive(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.userEmail = "invited@example.com"
	repo.member = &Member{ID: 3, WorkspaceID: 2, Email: "invited@example.com", Status: MemberInvited}
	repo.invite = &Invite{
		ID: 4, WorkspaceID: 2, MemberID: 3, Email: "invited@example.com",
		ExpiresAt: time.Now().Add(time.Hour),
	}
	repo.myInvites = []*MyInvite{{Invite: repo.invite, Workspace: &Workspace{ID: 2}, Role: RoleMember}}
	uc := NewWorkspaceUsecase(repo, nil, workspaceTestInviteSigner{}, nil, nil, log.NewStdLogger(io.Discard))

	item, err := uc.RejectMyInvite(context.Background(), 9, 4)
	if err != nil {
		t.Fatalf("RejectMyInvite error = %v", err)
	}
	if !repo.inviteRejected || MyInviteStatus(item.Invite, time.Now()) != InviteStatusRejected {
		t.Fatalf("rejected item = %#v", item)
	}
	_, err = uc.AcceptInvite(context.Background(), AcceptInviteInput{InviteID: 4, CurrentUserID: 9})
	if apierr.From(err).Code != apierr.InviteTokenInvalid || repo.inviteConsumed {
		t.Fatalf("accept rejected invite error = %v, consumed = %v", err, repo.inviteConsumed)
	}
}

func TestAcceptMyInviteByID(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.userEmail = "invited@example.com"
	repo.member = &Member{ID: 3, WorkspaceID: 2, Email: "invited@example.com", Status: MemberInvited}
	repo.invite = &Invite{
		ID: 4, WorkspaceID: 2, MemberID: 3, Email: "invited@example.com",
		ExpiresAt: time.Now().Add(time.Hour),
	}
	repo.myInvites = []*MyInvite{{Invite: repo.invite, Workspace: &Workspace{ID: 2}, Role: RoleMember}}
	uc := NewWorkspaceUsecase(repo, nil, workspaceTestInviteSigner{}, nil, nil, log.NewStdLogger(io.Discard))

	result, err := uc.AcceptInvite(context.Background(), AcceptInviteInput{InviteID: 4, CurrentUserID: 9})
	if err != nil {
		t.Fatalf("AcceptInvite by ID error = %v", err)
	}
	if result.RequiresLogin || !repo.inviteConsumed {
		t.Fatalf("AcceptInvite by ID result = %#v, consumed = %v", result, repo.inviteConsumed)
	}
}

func TestUpdateAllowsAPIKeyDefaultTemplateOnPersonal(t *testing.T) {
	repo := newWorkspaceTestRepo()
	repo.roles[[2]int64{1, 2}] = RoleOwner
	personalUC := NewWorkspaceUsecase(&personalWSRepo{workspaceTestRepo: repo}, nil, nil, nil, nil, log.NewStdLogger(io.Discard))
	_, err := personalUC.Update(context.Background(), 1, 2, UpdateWorkspaceInput{
		SetAPIKeyDefaultLimits: true,
		APIKeyDefaultLimits:    &APIKeyDefaultLimits{},
	})
	if err != nil {
		t.Fatalf("personal workspace template update failed: %v", err)
	}
}

type personalWSRepo struct {
	*workspaceTestRepo
}

func (r *personalWSRepo) Get(_ context.Context, wsID int64) (*Workspace, error) {
	return &Workspace{ID: wsID, Type: WorkspaceTypePersonal}, nil
}

func TestLimitPyramidValidation(t *testing.T) {
	day, week, month := int64(5000), int64(2000), int64(1000)
	err := validateLimitPyramid(&APIKeyDefaultLimits{
		DayLimitUsdCents: &day,
		D7LimitUsdCents:  &week,
		D30LimitUsdCents: &month,
	})
	if err == nil {
		t.Fatalf("expected pyramid violation (day>week)")
	}
}
