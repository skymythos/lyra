package biz

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
)

// WorkspaceType enumerates account kinds.
const (
	WorkspaceTypePersonal   = "personal"
	WorkspaceTypeEnterprise = "enterprise"
)

// ErrInviteDecisionChanged is returned by the persistence layer when another
// terminal action wins the accept/reject race after biz validation.
var ErrInviteDecisionChanged = errors.New("invite decision already changed")

// ErrMemberLifecycleChanged is returned when a member changes role or
// lifecycle state after the usecase pre-check but before the repository locks
// the row. Callers should surface it as a conflict and ask the operator to
// refresh instead of weakening owner/access invariants.
var ErrMemberLifecycleChanged = errors.New("member lifecycle changed concurrently")

// Member roles / statuses.
const (
	RoleOwner   = "owner"
	RoleAdmin   = "admin"
	RoleManager = "manager"
	RoleMember  = "member"

	MemberActive    = "active"
	MemberInvited   = "invited"
	MemberSuspended = "suspended"
)

// MaxEnterpriseWorkspacesPerUser caps how many enterprise workspaces a single
// user may create (§2.4 boundary).
const MaxEnterpriseWorkspacesPerUser = 5

const DefaultWorkspaceTimezone = "Asia/Shanghai"

// Workspace is the biz-layer view of an account.
type Workspace struct {
	ID                  int64
	Type                string
	Label               string
	OwnerUserID         int64
	OwnerEmail          string
	OwnerName           string
	Role                string // the requesting user's role in this workspace
	BalanceUsdCents     int64
	MonthSpendUsdCents  int64
	APIKeyCount         int64
	MemberCount         int64
	Timezone            string
	APIKeyDefaultLimits *APIKeyDefaultLimits
	Settings            *WorkspaceSettings
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// NormalizeWorkspaceTimezone validates and normalizes a workspace IANA timezone.
func NormalizeWorkspaceTimezone(value string) (string, error) {
	timezone := strings.TrimSpace(value)
	if timezone == "" || timezone == "Local" {
		return "", apierr.New(apierr.ValidationFailed, "timezone must be a valid IANA timezone")
	}
	location, err := time.LoadLocation(timezone)
	if err != nil {
		return "", apierr.New(apierr.ValidationFailed, "timezone must be a valid IANA timezone")
	}
	return location.String(), nil
}

// WorkspaceTimezoneOrDefault returns a valid IANA timezone, falling back when
// user profile data is absent or malformed.
func WorkspaceTimezoneOrDefault(value string) string {
	timezone, err := NormalizeWorkspaceTimezone(value)
	if err != nil {
		return DefaultWorkspaceTimezone
	}
	return timezone
}

// APIKeyDefaultLimits is the workspace-level creation template for API-key
// spend caps.
type APIKeyDefaultLimits struct {
	DayLimitUsdCents *int64 `json:"day_limit_usd_cents,omitempty"`
	D7LimitUsdCents  *int64 `json:"d7_limit_usd_cents,omitempty"`
	D30LimitUsdCents *int64 `json:"d30_limit_usd_cents,omitempty"`
}

// WorkspaceSettings holds workspace-level toggles.
type WorkspaceSettings struct {
	PremiumModelGuardEnabled bool     `json:"premium_model_guard_enabled"`
	PremiumModels            []string `json:"premium_models,omitempty"`
	BillingWindow            string   `json:"billing_window,omitempty"`
}

// Member is a workspace member row (§2.2 / §3).
type Member struct {
	ID                 int64
	WorkspaceID        int64
	UserID             int64
	Name               string
	Email              string
	Role               string
	Status             string
	PreviousRole       string
	PreviousStatus     string
	MonthSpendUsdCents int64
	DayLimitUsdCents   *int64
	D7LimitUsdCents    *int64
	D30LimitUsdCents   *int64
	LimitsAnchor       *time.Time
	JoinedAt           *time.Time
	LastActiveAt       *time.Time
	RemovedAt          *time.Time
	Invite             *Invite
	IsWorkspaceCreator bool
}

type WorkspaceAccess struct {
	Role      string
	MemberID  int64
	IsCreator bool
}

// WorkspaceRepo is the persistence port for workspaces + membership.
type WorkspaceRepo interface {
	// ListForUser returns all workspaces the user is an active member of, with
	// the user's role and aggregate counters populated.
	ListForUser(ctx context.Context, userID int64) ([]*Workspace, error)
	// Get returns a workspace by id (counters populated), or nil.
	Get(ctx context.Context, workspaceID int64) (*Workspace, error)
	// WorkspaceTimezone returns only the authoritative server-side IANA timezone.
	// Catalog presentation uses this narrow lookup to avoid loading counters.
	WorkspaceTimezone(ctx context.Context, workspaceID int64) (string, error)
	// MemberRole returns the active membership role for (user, workspace), or
	// ("", false) when the user is not an active member.
	MemberRole(ctx context.Context, userID, workspaceID int64) (string, bool, error)
	MemberRoleByID(ctx context.Context, workspaceID, memberID int64) (string, bool, error)
	MemberAccess(ctx context.Context, userID, workspaceID int64) (*WorkspaceAccess, error)
	Create(ctx context.Context, ws *Workspace, ownerUserID int64, ownerEmail, ownerName string) (*Workspace, error)
	Update(ctx context.Context, workspaceID int64, fields map[string]any) (*Workspace, error)
	CountEnterpriseOwned(ctx context.Context, userID int64) (int64, error)
	// ListMembers returns members of a workspace (single-row for personal).
	ListMembers(ctx context.Context, workspaceID int64, query string, status string, offset, limit int) ([]*Member, int64, error)

	// GetMember returns a single member row (any status), or nil.
	GetMember(ctx context.Context, workspaceID, memberID int64) (*Member, error)
	// GetMemberByEmail returns a member (any status) by email, or nil.
	GetMemberByEmail(ctx context.Context, workspaceID int64, email string) (*Member, error)
	// CountActiveOwners returns the count of active owners in a workspace.
	CountActiveOwners(ctx context.Context, workspaceID int64) (int64, error)
	// CreateInvitedMember + CreateInvite atomically write a new invited
	// member row and the associated invite token record.
	CreateInvitedMember(ctx context.Context, m *Member, invite *Invite) error
	// UpdateMember applies fields to a member row within one workspace. When a
	// role change is supplied, the repository atomically appends its delivery
	// records after confirming the locked row's role actually changed.
	UpdateMember(ctx context.Context, workspaceID, memberID int64, fields map[string]any, roleChange *MemberRoleChange) (*Member, error)
	// SetMemberStatus atomically applies membership status and disables active
	// keys when suspending. It clears logical-removal state.
	SetMemberStatus(ctx context.Context, workspaceID, memberID int64, status string) (*Member, int64, error)
	// RemoveMemberAccess atomically marks the row logically removed, disables
	// active keys and revokes any pending invite.
	RemoveMemberAccess(ctx context.Context, workspaceID, memberID int64) (int64, error)
	// ReinviteRemovedMember reuses the historical member row and creates a new
	// invite atomically, avoiding the workspace/email uniqueness conflict.
	ReinviteRemovedMember(ctx context.Context, member *Member, invite *Invite) error
	// GetInvite returns an invite by token hash, or nil.
	GetInviteByHash(ctx context.Context, tokenHash string) (*Invite, error)
	// GetInviteByMember returns the current invite for a member row, or nil.
	GetInviteByMember(ctx context.Context, memberID int64) (*Invite, error)
	// ListMyInvites returns invitations addressed to the authenticated account
	// email. status is a derived recipient status, not a stored member status.
	ListMyInvites(ctx context.Context, email, status string, now time.Time, offset, limit int) ([]*MyInvite, int64, error)
	// GetMyInviteByID returns recipient-facing invite details only when the
	// invite is addressed to email.
	GetMyInviteByID(ctx context.Context, inviteID int64, email string) (*MyInvite, error)
	// UserEmail returns the normalized account email used to ensure only the
	// intended recipient can consume an invite token.
	UserEmail(ctx context.Context, userID int64) (string, error)
	// UserDisplayName returns the server-owned display label for an actor. The
	// repository falls back to the account email when users.name is blank.
	UserDisplayName(ctx context.Context, userID int64) (string, error)
	// MarkInviteResentAndEnqueue atomically replaces the token, bumps resend
	// bookkeeping, and appends the corresponding mail intent to the outbox.
	MarkInviteResentAndEnqueue(ctx context.Context, inviteID int64, tokenHash string, expiresAt time.Time, mail MailIntent) error
	// RejectInvite atomically records the recipient decision when the invite is
	// still pending. The member row remains invited so an admin may resend it.
	RejectInvite(ctx context.Context, inviteID int64, email string, now time.Time) (bool, error)
	// ConsumeInvite marks an invite accepted and activates the member row.
	ConsumeInvite(ctx context.Context, inviteID, memberID, userID int64) error
	// BackfillMemberDefaultAPIKeys provisions the protected default key for
	// active historical memberships that predate this invariant.
	BackfillMemberDefaultAPIKeys(ctx context.Context) (int64, error)
}

// Invite is the biz view of a pending workspace invitation (§2.2).
type Invite struct {
	ID           int64
	WorkspaceID  int64
	MemberID     int64
	Email        string
	InvitedBy    int64
	ExpiresAt    time.Time
	AcceptedAt   *time.Time
	RejectedAt   *time.Time
	RevokedAt    *time.Time
	ResentCount  int
	LastResentAt *time.Time
	CreatedAt    time.Time

	// TokenHash is sha256(signed token); the token itself is only returned
	// to the caller once by InviteMember for the invitation email.
	TokenHash string
}

// MyInvite is the recipient-facing projection used by the website invitation
// center. It deliberately excludes the persisted token hash.
type MyInvite struct {
	Invite      *Invite
	Workspace   *Workspace
	Role        string
	InviterName string
}

const (
	InviteStatusPending  = "pending"
	InviteStatusAccepted = "accepted"
	InviteStatusRejected = "rejected"
	InviteStatusRevoked  = "revoked"
	InviteStatusExpired  = "expired"
)

// MyInviteStatus derives the single public state. Terminal decisions take
// precedence over expiry so historical records remain stable.
func MyInviteStatus(inv *Invite, now time.Time) string {
	if inv.AcceptedAt != nil {
		return InviteStatusAccepted
	}
	if inv.RejectedAt != nil {
		return InviteStatusRejected
	}
	if inv.RevokedAt != nil {
		return InviteStatusRevoked
	}
	if !inv.ExpiresAt.After(now) {
		return InviteStatusExpired
	}
	return InviteStatusPending
}

func validMyInviteStatus(status string) bool {
	switch status {
	case "", "all", InviteStatusPending, InviteStatusAccepted, InviteStatusRejected, InviteStatusRevoked, InviteStatusExpired:
		return true
	default:
		return false
	}
}

// WorkspaceACLCache is an optional short-TTL cache for membership checks.
type WorkspaceACLCache interface {
	GetAccess(ctx context.Context, userID, workspaceID int64) (access *WorkspaceAccess, ok bool, generation int64)
	SetAccess(ctx context.Context, userID, workspaceID int64, access *WorkspaceAccess, expectedGeneration int64) bool
	Invalidate(ctx context.Context, userID, workspaceID int64)
}

// InviteTokenSigner mints and parses the signed short-JWT invite tokens (§3.6).
type InviteTokenSigner interface {
	Sign(memberID, workspaceID int64, expiresAt time.Time) (string, error)
	// Parse returns (memberID, workspaceID) or an error.
	Parse(token string) (memberID, workspaceID int64, err error)
}

// InviteMailer queues an invitation email for the tclaw-admin delivery worker.
type InviteMailer interface {
	SendInvite(ctx context.Context, email, token, inviterName, workspaceLabel, timezone string) error
}

type MailIntent struct {
	Kind      string
	To        string
	SourceRef string
	ExpiresAt time.Time
	Timezone  string
	Vars      map[string]string
}

// WorkspaceUsecase implements workspace CRUD and membership assertion.
type WorkspaceUsecase struct {
	repo        WorkspaceRepo
	acl         WorkspaceACLCache
	signer      InviteTokenSigner
	mailer      InviteMailer
	provisioner *StripeCustomerProvisioner
	log         *log.Helper
}

// NewWorkspaceUsecase constructs the workspace usecase. acl / signer / mailer
// / provisioner may be nil in unit tests.
func NewWorkspaceUsecase(repo WorkspaceRepo, acl WorkspaceACLCache, signer InviteTokenSigner, mailer InviteMailer, provisioner *StripeCustomerProvisioner, logger log.Logger) *WorkspaceUsecase {
	return &WorkspaceUsecase{
		repo: repo, acl: acl, signer: signer, mailer: mailer,
		provisioner: provisioner, log: log.NewHelper(logger),
	}
}

// AssertMember verifies the user is an active member of the workspace and
// returns their role. Used as the first step of every workspace-scoped biz
// call. Returns WORKSPACE_FORBIDDEN otherwise. Backed by a 60s ACL cache.
func (uc *WorkspaceUsecase) AssertMember(ctx context.Context, userID, workspaceID int64) (string, error) {
	access, err := uc.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return "", err
	}
	return access.Role, nil
}

func (uc *WorkspaceUsecase) ResolveAccess(ctx context.Context, userID, workspaceID int64) (*WorkspaceAccess, error) {
	var cacheGeneration int64
	if uc.acl != nil {
		if access, ok, generation := uc.acl.GetAccess(ctx, userID, workspaceID); ok {
			if access == nil {
				return nil, apierr.New(apierr.WorkspaceForbidden, "not a member of this workspace")
			}
			return access, nil
		} else {
			cacheGeneration = generation
		}
	}
	access, err := uc.repo.MemberAccess(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	if uc.acl != nil {
		uc.acl.SetAccess(ctx, userID, workspaceID, access, cacheGeneration)
	}
	if access == nil {
		return nil, apierr.New(apierr.WorkspaceForbidden, "not a member of this workspace")
	}
	return access, nil
}

func (uc *WorkspaceUsecase) requireManager(ctx context.Context, userID, workspaceID int64) (string, error) {
	access, err := uc.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return "", err
	}
	if access.Role != RoleManager && access.Role != RoleAdmin && !(access.Role == RoleOwner && access.IsCreator) {
		return "", apierr.New(apierr.PermissionDenied, "requires workspace manager")
	}
	return access.Role, nil
}

func (uc *WorkspaceUsecase) RequireTopupAdmin(ctx context.Context, userID, workspaceID int64) error {
	access, err := uc.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return err
	}
	if access.Role != RoleAdmin && !(access.Role == RoleOwner && access.IsCreator) {
		return apierr.New(apierr.PermissionDenied, "requires workspace admin")
	}
	return nil
}

// RequireBillingExportAccess centralizes the workspace-type and role gate for
// exporting workspace-wide billing data.
func (uc *WorkspaceUsecase) RequireBillingExportAccess(ctx context.Context, userID, workspaceID int64) error {
	_, err := uc.RequireBillingExportWorkspace(ctx, userID, workspaceID)
	return err
}

// RequireBillingExportWorkspace authorizes billing export access and returns
// the same Workspace snapshot whose timezone must define every export range.
func (uc *WorkspaceUsecase) RequireBillingExportWorkspace(ctx context.Context, userID, workspaceID int64) (*Workspace, error) {
	access, err := uc.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	ws, err := uc.repo.Get(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if ws == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "workspace not found")
	}
	allowed := (ws.Type == WorkspaceTypePersonal && access.Role == RoleOwner && access.IsCreator) ||
		(ws.Type == WorkspaceTypeEnterprise && (access.Role == RoleAdmin || access.Role == RoleManager))
	if !allowed {
		return nil, apierr.New(apierr.PermissionDenied, "billing export requires workspace billing access")
	}
	ws.Timezone = WorkspaceTimezoneOrDefault(ws.Timezone)
	return ws, nil
}

// CanViewWorkspaceHealth centralizes the aggregate observability boundary.
// Personal creators and enterprise managers/admins may see Workspace-wide
// health; enterprise members and owners receive only their own exact usage.
func (uc *WorkspaceUsecase) CanViewWorkspaceHealth(ctx context.Context, workspaceID int64, access *WorkspaceAccess) (bool, error) {
	if access == nil {
		return false, nil
	}
	ws, err := uc.repo.Get(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	if ws == nil {
		return false, apierr.New(apierr.ResourceNotFound, "workspace not found")
	}
	if ws.Type == WorkspaceTypePersonal {
		return access.Role == RoleOwner && access.IsCreator, nil
	}
	return access.Role == RoleAdmin || access.Role == RoleManager, nil
}

// List returns all workspaces the user belongs to (§2.1).
func (uc *WorkspaceUsecase) List(ctx context.Context, userID int64) ([]*Workspace, error) {
	return uc.repo.ListForUser(ctx, userID)
}

// Get returns a single workspace after asserting membership (§2.2).
func (uc *WorkspaceUsecase) Get(ctx context.Context, userID, workspaceID int64) (*Workspace, error) {
	role, err := uc.AssertMember(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	ws, err := uc.repo.Get(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if ws == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "workspace not found")
	}
	ws.Role = role
	return ws, nil
}

// IsEnterprise resolves workspace type without a member identity. It is
// intentionally narrow so trusted internal administration can normalize
// enterprise-only persistence compatibility fields without exposing an
// unchecked general-purpose workspace read.
func (uc *WorkspaceUsecase) IsEnterprise(ctx context.Context, workspaceID int64) (bool, error) {
	ws, err := uc.repo.Get(ctx, workspaceID)
	if err != nil {
		return false, err
	}
	if ws == nil {
		return false, apierr.New(apierr.ResourceNotFound, "workspace not found")
	}
	return ws.Type == WorkspaceTypeEnterprise, nil
}

// CreateInput is the workspace/create request (§2.4).
type CreateWorkspaceInput struct {
	Label       string
	OwnerUserID int64
	OwnerEmail  string
	OwnerName   string
}

// Create provisions a new enterprise workspace (§2.4).
func (uc *WorkspaceUsecase) Create(ctx context.Context, in CreateWorkspaceInput) (*Workspace, error) {
	label := strings.TrimSpace(in.Label)
	if label == "" || len(label) > 128 {
		return nil, apierr.New(apierr.ValidationFailed, "label must be 1-128 characters")
	}
	owned, err := uc.repo.CountEnterpriseOwned(ctx, in.OwnerUserID)
	if err != nil {
		return nil, err
	}
	if owned >= MaxEnterpriseWorkspacesPerUser {
		return nil, apierr.New(apierr.Conflict, "enterprise workspace limit reached").
			WithDetails(map[string]any{"max": MaxEnterpriseWorkspacesPerUser})
	}
	ws := &Workspace{Type: WorkspaceTypeEnterprise, Label: label, OwnerUserID: in.OwnerUserID}
	created, err := uc.repo.Create(ctx, ws, in.OwnerUserID, in.OwnerEmail, in.OwnerName)
	if err != nil {
		return nil, err
	}
	// Best-effort Stripe customer for the enterprise workspace.
	_ = uc.provisioner.Ensure(ctx, created.ID, created.OwnerEmail, label, "enterprise")
	// Re-read so counters (member_count=1 owner, wallet balance) reflect the seed.
	if full, gerr := uc.repo.Get(ctx, created.ID); gerr == nil && full != nil {
		full.Role = RoleAdmin
		return full, nil
	}
	created.Role = RoleAdmin
	return created, nil
}

// UpdateWorkspaceInput is the workspace/update request (§2.3).
type UpdateWorkspaceInput struct {
	Label                  *string
	Timezone               *string
	APIKeyDefaultLimits    *APIKeyDefaultLimits
	SetAPIKeyDefaultLimits bool
	Settings               *WorkspaceSettings
}

// Update mutates workspace label / API-key default template / settings (§2.3).
func (uc *WorkspaceUsecase) Update(ctx context.Context, userID, workspaceID int64, in UpdateWorkspaceInput) (*Workspace, error) {
	if _, err := uc.requireManager(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	ws, err := uc.repo.Get(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if ws == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "workspace not found")
	}

	fields := map[string]any{}
	if in.Label != nil {
		label := strings.TrimSpace(*in.Label)
		if label == "" || len(label) > 128 {
			return nil, apierr.New(apierr.ValidationFailed, "label must be 1-128 characters")
		}
		fields["label"] = label
	}
	if in.Timezone != nil {
		timezone, err := NormalizeWorkspaceTimezone(*in.Timezone)
		if err != nil {
			return nil, err
		}
		fields["timezone"] = timezone
	}
	if in.SetAPIKeyDefaultLimits {
		if err := validateLimitPyramid(in.APIKeyDefaultLimits); err != nil {
			return nil, err
		}
		fields["api_key_default_limits"] = in.APIKeyDefaultLimits
	}
	if in.Settings != nil {
		fields["settings"] = in.Settings
	}
	if len(fields) == 0 {
		ws.Role, _ = uc.AssertMember(ctx, userID, workspaceID)
		return ws, nil
	}
	updated, err := uc.repo.Update(ctx, workspaceID, fields)
	if err != nil {
		return nil, err
	}
	if in.Label != nil {
		uc.provisioner.SyncProfile(ctx, workspaceID, updated.Label, updated.Type)
	}
	updated.Role, _ = uc.AssertMember(ctx, userID, workspaceID)
	return updated, nil
}

// validateLimitPyramid enforces day <= week <= month (§2.3).
func validateLimitPyramid(l *APIKeyDefaultLimits) *apierr.AppError {
	if l == nil {
		return nil
	}
	d, w, m := l.DayLimitUsdCents, l.D7LimitUsdCents, l.D30LimitUsdCents
	for _, value := range []*int64{d, w, m} {
		if value != nil && *value < 0 {
			return apierr.New(apierr.ValidationFailed, "spend limits must be non-negative")
		}
	}
	if d != nil && w != nil && *d > *w {
		return apierr.New(apierr.ValidationFailed, "day limit must be <= week limit")
	}
	if w != nil && m != nil && *w > *m {
		return apierr.New(apierr.ValidationFailed, "week limit must be <= month limit")
	}
	if d != nil && m != nil && *d > *m {
		return apierr.New(apierr.ValidationFailed, "day limit must be <= month limit")
	}
	return nil
}

// ListMembers returns workspace members (§3.1). Membership asserted by caller.
func (uc *WorkspaceUsecase) ListMembers(ctx context.Context, userID, workspaceID int64, query, status string, offset, limit int) ([]*Member, int64, error) {
	access, err := uc.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return nil, 0, err
	}
	if access.Role == RoleMember {
		return nil, 0, apierr.New(apierr.PermissionDenied, "members cannot list workspace members")
	}
	members, total, err := uc.repo.ListMembers(ctx, workspaceID, query, status, offset, limit)
	if err != nil {
		return nil, 0, err
	}
	ws, err := uc.repo.Get(ctx, workspaceID)
	if err != nil {
		return nil, 0, err
	}
	if ws != nil && ws.Type == WorkspaceTypeEnterprise {
		for _, member := range members {
			member.IsWorkspaceCreator = member.UserID != 0 && member.UserID == ws.OwnerUserID
		}
	}
	return members, total, nil
}

// ResolveAssignableMember returns the active account behind a member selected
// by a workspace manager. It is intentionally narrower than exposing the
// repository so cross-domain assignments cannot target invited, suspended, or
// logically removed memberships.
func (uc *WorkspaceUsecase) ResolveAssignableMember(ctx context.Context, actorUserID, workspaceID, memberID int64) (*Member, error) {
	if _, err := uc.requireManager(ctx, actorUserID, workspaceID); err != nil {
		return nil, err
	}
	member, err := uc.repo.GetMember(ctx, workspaceID, memberID)
	if err != nil {
		return nil, err
	}
	if member == nil || member.ID != memberID || member.WorkspaceID != workspaceID {
		return nil, apierr.New(apierr.ResourceNotFound, "workspace member not found")
	}
	if member.Status != MemberActive || member.RemovedAt != nil || member.UserID == 0 {
		return nil, apierr.New(apierr.Conflict, "API keys can only be assigned to active members")
	}
	return member, nil
}

// --- Member write operations (§3.2 - §3.6) ---------------------------------

// InviteMemberInput carries the invite request (§3.2).
type InviteMemberInput struct {
	InviterUserID int64
	WorkspaceID   int64
	Email         string
	Name          string
	Role          string
}

// InviteMemberResult holds the created member row and its signed invite token.
type InviteMemberResult struct {
	Member      *Member
	Invite      *Invite
	Token       string
	EmailQueued bool
}

// inviteTTL is the invite token's validity window (§3.2 note).
const inviteTTL = 7 * 24 * time.Hour

// InviteMember creates an invited member row + invite token and mails it (§3.2).
func (uc *WorkspaceUsecase) InviteMember(ctx context.Context, in InviteMemberInput) (*InviteMemberResult, error) {
	role, err := uc.requireManager(ctx, in.InviterUserID, in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	_ = role
	if in.Role != RoleManager && in.Role != RoleMember {
		return nil, apierr.New(apierr.ValidationFailed, "role must be manager or member")
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if email == "" {
		return nil, apierr.New(apierr.ValidationFailed, "email is required")
	}
	ws, err := uc.repo.Get(ctx, in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if ws == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "workspace not found")
	}
	if ws.Type == WorkspaceTypePersonal {
		return nil, apierr.New(apierr.ValidationFailed, "personal workspace does not accept invites")
	}
	inviterName, err := uc.repo.UserDisplayName(ctx, in.InviterUserID)
	if err != nil {
		return nil, err
	}
	// Same-email dup check.
	existing, err := uc.repo.GetMemberByEmail(ctx, in.WorkspaceID, email)
	if err != nil {
		return nil, err
	}
	reinviteRemoved := false
	if existing != nil {
		switch existing.Status {
		case MemberActive:
			return nil, apierr.New(apierr.MemberAlreadyJoined, "member already joined")
		case MemberInvited:
			return nil, apierr.New(apierr.EmailAlreadyInvited, "member already invited; use resend_invite")
		}
		if existing.RemovedAt == nil {
			return nil, apierr.New(apierr.Conflict, "member is suspended; reactivate the existing member")
		}
		reinviteRemoved = true
	}

	memberID := newID()
	if reinviteRemoved {
		memberID = existing.ID
	}
	inviteID := newID()
	now := time.Now()
	expiresAt := now.Add(inviteTTL)

	token, err := uc.signer.Sign(memberID, in.WorkspaceID, expiresAt)
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "sign invite").WithCause(err)
	}

	member := &Member{
		ID:          memberID,
		WorkspaceID: in.WorkspaceID,
		Email:       email,
		Name:        strings.TrimSpace(in.Name),
		Role:        in.Role,
		Status:      MemberInvited,
	}
	invite := &Invite{
		ID:          inviteID,
		WorkspaceID: in.WorkspaceID,
		MemberID:    memberID,
		Email:       email,
		InvitedBy:   in.InviterUserID,
		ExpiresAt:   expiresAt,
		CreatedAt:   now,
	}
	// token_hash used to look up on resend; store sha256(token).
	invite.TokenHash = crypto.HashSHA256(token)

	if reinviteRemoved {
		err = uc.repo.ReinviteRemovedMember(ctx, member, invite)
	} else {
		err = uc.repo.CreateInvitedMember(ctx, member, invite)
	}
	if err != nil {
		return nil, err
	}
	emailQueued := false
	if uc.mailer != nil {
		if err := uc.mailer.SendInvite(ctx, email, token, inviterName, ws.Label, WorkspaceTimezoneOrDefault(ws.Timezone)); err != nil {
			uc.log.Errorw(
				"msg", "queue workspace invite email failed",
				"workspace_id", in.WorkspaceID,
				"invite_id", invite.ID,
				"err", err,
			)
		} else {
			emailQueued = true
		}
	} else {
		uc.log.Infow(
			"msg", "workspace invite created without mailer",
			"workspace_id", in.WorkspaceID,
			"invite_id", invite.ID,
		)
	}
	return &InviteMemberResult{Member: member, Invite: invite, Token: token, EmailQueued: emailQueued}, nil
}

// UpdateMemberInput carries the member/update request (§3.3).
type UpdateMemberInput struct {
	ActorUserID int64
	WorkspaceID int64
	MemberID    int64
	Role        *string
	Status      *string
}

// UpdateMember flips role / status on a member row (§3.3).
func (uc *WorkspaceUsecase) UpdateMember(ctx context.Context, in UpdateMemberInput) (*Member, error) {
	actorRole, err := uc.requireManager(ctx, in.ActorUserID, in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	target, err := uc.repo.GetMember(ctx, in.WorkspaceID, in.MemberID)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, apierr.New(apierr.MemberNotFound, "member not found")
	}
	previousRole, previousStatus := target.Role, target.Status
	ws, err := uc.repo.Get(ctx, in.WorkspaceID)
	if err != nil {
		return nil, err
	}
	if ws != nil && ws.Type == WorkspaceTypeEnterprise && target.UserID == ws.OwnerUserID &&
		(in.Role != nil || (in.Status != nil && *in.Status != target.Status)) {
		return nil, apierr.New(apierr.Conflict, "enterprise creator membership is immutable")
	}
	if ws != nil && ws.Type == WorkspaceTypePersonal && target.Role == RoleOwner && in.Role != nil {
		return nil, apierr.New(apierr.Conflict, "personal workspace owner role is immutable")
	}
	if in.Role != nil && in.Status != nil {
		return nil, apierr.New(apierr.ValidationFailed, "role and status must be updated separately")
	}
	if actorRole != RoleAdmin && target.Role == RoleAdmin &&
		(in.Role != nil || (in.Status != nil && *in.Status != target.Status)) {
		return nil, apierr.New(apierr.PermissionDenied, "only workspace admin can modify an admin")
	}
	fields := map[string]any{}
	var roleChange *MemberRoleChange
	if in.Role != nil {
		newRole := *in.Role
		if newRole != RoleAdmin && newRole != RoleManager && newRole != RoleMember {
			return nil, apierr.New(apierr.ValidationFailed, "invalid role")
		}
		if newRole == RoleAdmin && actorRole != RoleAdmin {
			return nil, apierr.New(apierr.PermissionDenied, "only workspace admin can grant admin role")
		}
		if newRole == RoleAdmin && (ws == nil || ws.Type != WorkspaceTypeEnterprise) {
			return nil, apierr.New(apierr.ValidationFailed, "admin role is only valid for enterprise workspace members")
		}
		if newRole != target.Role {
			fields["role"] = newRole
			if ws != nil && ws.Type == WorkspaceTypeEnterprise {
				roleChange = &MemberRoleChange{
					SourceRef:   "member_role_change:" + strconv.FormatInt(newID(), 10),
					ActorUserID: in.ActorUserID,
				}
			}
		}
	}
	if in.Status != nil {
		st := *in.Status
		if st != MemberActive && st != MemberSuspended {
			return nil, apierr.New(apierr.ValidationFailed, "invalid status")
		}
		if target.Role == RoleOwner && st != target.Status {
			return nil, apierr.New(apierr.Conflict, "cannot change owner status; transfer ownership first")
		}
		if target.RemovedAt != nil {
			return nil, apierr.New(apierr.Conflict, "removed member must be invited again")
		}
		if st == MemberActive && target.UserID == 0 {
			return nil, apierr.New(apierr.Conflict, "cannot activate a member before the invite is accepted")
		}
	}
	if len(fields) == 0 && in.Status == nil {
		target.PreviousRole = previousRole
		target.PreviousStatus = previousStatus
		return target, nil
	}
	updated := target
	if len(fields) > 0 {
		updated, err = uc.repo.UpdateMember(ctx, in.WorkspaceID, in.MemberID, fields, roleChange)
		if err != nil {
			if errors.Is(err, ErrMemberLifecycleChanged) {
				return nil, apierr.New(apierr.Conflict, "member changed; refresh and retry")
			}
			return nil, err
		}
	}
	if in.Status != nil && *in.Status != target.Status {
		updated, _, err = uc.repo.SetMemberStatus(ctx, in.WorkspaceID, in.MemberID, *in.Status)
		if err != nil {
			if errors.Is(err, ErrMemberLifecycleChanged) {
				return nil, apierr.New(apierr.Conflict, "member changed; refresh and retry")
			}
			return nil, err
		}
	}
	// Invalidate ACL cache when role/status changes.
	if uc.acl != nil && target.UserID != 0 {
		uc.acl.Invalidate(ctx, target.UserID, in.WorkspaceID)
	}
	if updated.PreviousRole == "" {
		updated.PreviousRole = previousRole
	}
	updated.PreviousStatus = previousStatus
	return updated, nil
}

// AdminSetMemberStatus applies a member status change from the trusted internal
// admin surface. It deliberately bypasses workspace actor-role lookup while
// preserving the same owner, invite, API-key and ACL invariants as the public
// owner/admin endpoint.
func (uc *WorkspaceUsecase) AdminSetMemberStatus(ctx context.Context, workspaceID, memberID int64, status string) (*Member, int64, error) {
	if status != MemberActive && status != MemberSuspended {
		return nil, 0, apierr.New(apierr.ValidationFailed, "status must be active or suspended")
	}
	target, err := uc.repo.GetMember(ctx, workspaceID, memberID)
	if err != nil {
		return nil, 0, err
	}
	if target == nil {
		return nil, 0, apierr.New(apierr.MemberNotFound, "member not found")
	}
	ws, err := uc.repo.Get(ctx, workspaceID)
	if err != nil {
		return nil, 0, err
	}
	if ws != nil && ws.Type == WorkspaceTypeEnterprise && target.UserID == ws.OwnerUserID && status != target.Status {
		return nil, 0, apierr.New(apierr.Conflict, "enterprise creator membership is immutable")
	}
	if target.Role == RoleOwner && status != target.Status {
		return nil, 0, apierr.New(apierr.Conflict, "cannot change owner status; transfer ownership first")
	}
	if target.RemovedAt != nil {
		return nil, 0, apierr.New(apierr.Conflict, "removed member must be invited again")
	}
	if status == MemberActive && target.UserID == 0 {
		return nil, 0, apierr.New(apierr.Conflict, "cannot activate a member before the invite is accepted")
	}
	if target.Status == status {
		return target, 0, nil
	}
	updated, revoked, err := uc.repo.SetMemberStatus(ctx, workspaceID, memberID, status)
	if err != nil {
		if errors.Is(err, ErrMemberLifecycleChanged) {
			return nil, 0, apierr.New(apierr.Conflict, "member changed; refresh and retry")
		}
		return nil, 0, err
	}
	if uc.acl != nil && target.UserID != 0 {
		uc.acl.Invalidate(ctx, target.UserID, workspaceID)
	}
	return updated, revoked, nil
}

// RemoveMember kicks a member and disables their keys (§3.4).
func (uc *WorkspaceUsecase) RemoveMember(ctx context.Context, actorUserID, workspaceID, memberID int64) (int64, error) {
	actorRole, err := uc.requireManager(ctx, actorUserID, workspaceID)
	if err != nil {
		return 0, err
	}
	target, err := uc.repo.GetMember(ctx, workspaceID, memberID)
	if err != nil {
		return 0, err
	}
	if target == nil {
		return 0, apierr.New(apierr.MemberNotFound, "member not found")
	}
	if actorRole != RoleAdmin && target.Role == RoleAdmin {
		return 0, apierr.New(apierr.PermissionDenied, "only workspace admin can remove an admin")
	}
	return uc.removeMember(ctx, workspaceID, memberID)
}

// AdminRemoveMember performs the platform's logical-removal contract from the
// trusted internal admin surface. Historical rows remain queryable; access is
// revoked by suspending the member and disabling active keys.
func (uc *WorkspaceUsecase) AdminRemoveMember(ctx context.Context, workspaceID, memberID int64) (int64, error) {
	return uc.removeMember(ctx, workspaceID, memberID)
}

func (uc *WorkspaceUsecase) removeMember(ctx context.Context, workspaceID, memberID int64) (int64, error) {
	target, err := uc.repo.GetMember(ctx, workspaceID, memberID)
	if err != nil {
		return 0, err
	}
	if target == nil {
		return 0, apierr.New(apierr.MemberNotFound, "member not found")
	}
	ws, err := uc.repo.Get(ctx, workspaceID)
	if err != nil {
		return 0, err
	}
	if target.Role == RoleOwner || (ws != nil && ws.Type == WorkspaceTypeEnterprise && target.UserID == ws.OwnerUserID) {
		return 0, apierr.New(apierr.Conflict, "cannot remove owner; transfer ownership first")
	}
	revoked, err := uc.repo.RemoveMemberAccess(ctx, workspaceID, memberID)
	if err != nil {
		if errors.Is(err, ErrMemberLifecycleChanged) {
			return 0, apierr.New(apierr.Conflict, "member changed; refresh and retry")
		}
		return 0, err
	}
	if uc.acl != nil && target.UserID != 0 {
		uc.acl.Invalidate(ctx, target.UserID, workspaceID)
	}
	return revoked, nil
}

// resendCap / resendWindow throttle §3.5.
const (
	inviteResendCap    = 5
	inviteResendWindow = 24 * time.Hour
)

// ResendInvite bumps the invite counter and re-mails the token (§3.5).
func (uc *WorkspaceUsecase) ResendInvite(ctx context.Context, actorUserID, workspaceID, memberID int64) (time.Time, error) {
	if _, err := uc.requireManager(ctx, actorUserID, workspaceID); err != nil {
		return time.Time{}, err
	}
	target, err := uc.repo.GetMember(ctx, workspaceID, memberID)
	if err != nil {
		return time.Time{}, err
	}
	if target == nil {
		return time.Time{}, apierr.New(apierr.MemberNotFound, "member not found")
	}
	if target.Status != MemberInvited {
		return time.Time{}, apierr.New(apierr.Conflict, "member is not in invited status")
	}
	// Fetch the current invite record via the member's known token hash --
	// but repos don't have GetInviteByMember. We store invites addressed by
	// member id in the same table; we can derive next-available window from
	// resent_count on that row. We fetch by scanning invites via the member's
	// last invite hash (not tracked here). Simpler: repo carries the extra
	// resent bookkeeping directly.
	inv, err := uc.repo.GetInviteByMember(ctx, memberID)
	if err != nil {
		return time.Time{}, err
	}
	if inv == nil {
		return time.Time{}, apierr.New(apierr.MemberNotFound, "invite not found")
	}
	// Rate-limit: at most 5 resends per 24h window.
	if inv.ResentCount >= inviteResendCap && inv.LastResentAt != nil &&
		time.Since(*inv.LastResentAt) < inviteResendWindow {
		next := inv.LastResentAt.Add(inviteResendWindow)
		return next, apierr.New(apierr.RateLimited, "resend limit reached").
			WithDetails(map[string]any{"next_available_at": next.UTC().Format(time.RFC3339)})
	}
	inviterName, err := uc.repo.UserDisplayName(ctx, actorUserID)
	if err != nil {
		return time.Time{}, err
	}
	// Mint a new token that superseeds the old (extend expiry).
	newExpires := time.Now().Add(inviteTTL)
	token, err := uc.signer.Sign(memberID, workspaceID, newExpires)
	if err != nil {
		return time.Time{}, apierr.New(apierr.InternalError, "sign invite").WithCause(err)
	}
	ws, _ := uc.repo.Get(ctx, workspaceID)
	label := ""
	if ws != nil {
		label = ws.Label
	}
	mail := MailIntent{
		Kind:      "workspace.invite",
		To:        target.Email,
		ExpiresAt: newExpires,
		Timezone:  WorkspaceTimezoneOrDefault(ws.Timezone),
		Vars: map[string]string{
			"token":           token,
			"inviter_name":    inviterName,
			"workspace_label": label,
		},
	}
	if err := uc.repo.MarkInviteResentAndEnqueue(ctx, inv.ID, crypto.HashSHA256(token), newExpires, mail); err != nil {
		return time.Time{}, apierr.New(apierr.UpstreamError, "invite email queue failed").
			WithCause(err).
			WithDetails(map[string]any{"reason": "mail_queue_failed"})
	}
	return newExpires, nil
}

// ListMyInvites returns invitations addressed to the authenticated account.
func (uc *WorkspaceUsecase) ListMyInvites(ctx context.Context, userID int64, status string, offset, limit int) ([]*MyInvite, int64, error) {
	status = strings.ToLower(strings.TrimSpace(status))
	if !validMyInviteStatus(status) {
		return nil, 0, apierr.New(apierr.ValidationFailed, "invalid invite status")
	}
	email, err := uc.repo.UserEmail(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	return uc.repo.ListMyInvites(ctx, NormalizeEmail(email), status, time.Now(), offset, limit)
}

// GetMyInvite resolves one recipient-facing invitation by either external ID
// or signed email token. Exactly one locator is required.
func (uc *WorkspaceUsecase) GetMyInvite(ctx context.Context, userID, inviteID int64, token string) (*MyInvite, error) {
	hasID := inviteID != 0
	hasToken := strings.TrimSpace(token) != ""
	if hasID == hasToken {
		return nil, apierr.New(apierr.ValidationFailed, "provide exactly one of invite_id or invite_token")
	}
	email, err := uc.repo.UserEmail(ctx, userID)
	if err != nil {
		return nil, err
	}
	email = NormalizeEmail(email)
	if hasToken {
		memberID, workspaceID, err := uc.signer.Parse(token)
		if err != nil {
			return nil, apierr.New(apierr.InviteTokenInvalid, "invite token invalid or expired")
		}
		inv, err := uc.repo.GetInviteByHash(ctx, crypto.HashSHA256(token))
		if err != nil {
			return nil, err
		}
		if inv == nil || inv.MemberID != memberID || inv.WorkspaceID != workspaceID {
			return nil, apierr.New(apierr.InviteTokenInvalid, "invite unavailable")
		}
		inviteID = inv.ID
	}
	item, err := uc.repo.GetMyInviteByID(ctx, inviteID, email)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "invite not found")
	}
	return item, nil
}

// RejectMyInvite atomically records a recipient rejection. The pending member
// row remains reusable for an administrator resend.
func (uc *WorkspaceUsecase) RejectMyInvite(ctx context.Context, userID, inviteID int64) (*MyInvite, error) {
	email, err := uc.repo.UserEmail(ctx, userID)
	if err != nil {
		return nil, err
	}
	email = NormalizeEmail(email)
	item, err := uc.repo.GetMyInviteByID(ctx, inviteID, email)
	if err != nil {
		return nil, err
	}
	if item == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "invite not found")
	}
	now := time.Now()
	if MyInviteStatus(item.Invite, now) != InviteStatusPending {
		return nil, apierr.New(apierr.Conflict, "invite is not pending")
	}
	updated, err := uc.repo.RejectInvite(ctx, inviteID, email, now)
	if err != nil {
		return nil, err
	}
	if !updated {
		return nil, apierr.New(apierr.Conflict, "invite decision already changed")
	}
	item.Invite.RejectedAt = &now
	return item, nil
}

// AcceptInviteInput carries the accept_invite request (§3.6).
type AcceptInviteInput struct {
	Token         string
	InviteID      int64
	CurrentUserID int64 // 0 when caller is not authenticated yet
}

// AcceptInviteResult carries the result of an accept: the workspace/member
// pair on success, or RequiresLogin=true when no session is present.
type AcceptInviteResult struct {
	Workspace     *Workspace
	Member        *Member
	RequiresLogin bool
}

// AcceptInvite activates the invited member row when the caller is signed in;
// otherwise returns requires_login=true (§3.6).
func (uc *WorkspaceUsecase) AcceptInvite(ctx context.Context, in AcceptInviteInput) (*AcceptInviteResult, error) {
	hasToken := strings.TrimSpace(in.Token) != ""
	hasID := in.InviteID != 0
	if hasToken == hasID {
		return nil, apierr.New(apierr.ValidationFailed, "provide exactly one of invite_token or invite_id")
	}
	var memberID, workspaceID int64
	var inv *Invite
	var err error
	if hasToken {
		memberID, workspaceID, err = uc.signer.Parse(in.Token)
		if err != nil {
			return nil, apierr.New(apierr.InviteTokenInvalid, "invite token invalid or expired")
		}
		if in.CurrentUserID == 0 {
			return &AcceptInviteResult{RequiresLogin: true}, nil
		}
	} else if in.CurrentUserID == 0 {
		return nil, apierr.New(apierr.Unauthenticated, "not authenticated")
	}
	accountEmail, err := uc.repo.UserEmail(ctx, in.CurrentUserID)
	if err != nil {
		return nil, err
	}
	accountEmail = NormalizeEmail(accountEmail)
	if hasID {
		item, err := uc.repo.GetMyInviteByID(ctx, in.InviteID, accountEmail)
		if err != nil {
			return nil, err
		}
		if item == nil {
			return nil, apierr.New(apierr.InviteTokenInvalid, "invite unavailable")
		}
		inv = item.Invite
		memberID, workspaceID = inv.MemberID, inv.WorkspaceID
	}
	member, err := uc.repo.GetMember(ctx, workspaceID, memberID)
	if err != nil {
		return nil, err
	}
	if member == nil {
		return nil, apierr.New(apierr.InviteTokenInvalid, "invite target not found")
	}
	if NormalizeEmail(accountEmail) != NormalizeEmail(member.Email) {
		return nil, apierr.New(apierr.PermissionDenied, "sign in with the invited email address").
			WithDetails(map[string]any{"reason": "invite_email_mismatch"})
	}
	if member.Status == MemberActive {
		return nil, apierr.New(apierr.MemberAlreadyJoined, "member already joined")
	}
	if member.Status != MemberInvited {
		return nil, apierr.New(apierr.InviteTokenInvalid, "invite unavailable")
	}
	if hasToken {
		inv, err = uc.repo.GetInviteByHash(ctx, crypto.HashSHA256(in.Token))
		if err != nil {
			return nil, err
		}
	}
	if inv == nil || inv.MemberID != memberID || inv.WorkspaceID != workspaceID ||
		inv.AcceptedAt != nil || inv.RejectedAt != nil || inv.RevokedAt != nil || !inv.ExpiresAt.After(time.Now()) {
		return nil, apierr.New(apierr.InviteTokenInvalid, "invite unavailable")
	}
	if err := uc.repo.ConsumeInvite(ctx, inv.ID, memberID, in.CurrentUserID); err != nil {
		if errors.Is(err, ErrInviteDecisionChanged) {
			return nil, apierr.New(apierr.InviteTokenInvalid, "invite unavailable")
		}
		return nil, err
	}
	if uc.acl != nil {
		uc.acl.Invalidate(ctx, in.CurrentUserID, workspaceID)
	}
	ws, err := uc.repo.Get(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	// Fetch the freshly activated member.
	member, _ = uc.repo.GetMember(ctx, workspaceID, memberID)
	return &AcceptInviteResult{Workspace: ws, Member: member, RequiresLogin: false}, nil
}
