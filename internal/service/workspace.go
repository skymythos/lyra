package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
	pkgjwt "github.com/apigo-labs/gateway-control-plane/pkg/jwt"
)

// WorkspaceService exposes workspace + minimal member HTTP handlers (§2, §3.1).
type WorkspaceService struct {
	uc             *biz.WorkspaceUsecase
	jwtSecret      string
	accessSessions accessSessionValidator
}

type accessSessionValidator interface {
	ValidateAccessSession(context.Context, *pkgjwt.Claims) error
}

// NewWorkspaceService constructs the workspace service.
func NewWorkspaceService(uc *biz.WorkspaceUsecase, authUC *biz.AuthUsecase, authConf *conf.Auth) *WorkspaceService {
	secret := ""
	if authConf != nil {
		secret = authConf.JWTSecret
	}
	return &WorkspaceService{uc: uc, jwtSecret: secret, accessSessions: authUC}
}

type workspaceView struct {
	ID                  string                  `json:"id"`
	Label               string                  `json:"label"`
	Type                string                  `json:"type"`
	Role                string                  `json:"role"`
	Timezone            string                  `json:"timezone"`
	BalanceUsd          *float64                `json:"balance_usd,omitempty"`
	MonthSpendUsd       *float64                `json:"month_spend_usd,omitempty"`
	APIKeyCount         *int64                  `json:"api_key_count,omitempty"`
	MemberCount         *int64                  `json:"member_count,omitempty"`
	APIKeyDefaultLimits *apiKeyDefaultLimitView `json:"api_key_default_limits,omitempty"`
	Settings            map[string]any          `json:"settings,omitempty"`
	CreatedAt           string                  `json:"created_at"`
}

type apiKeyDefaultLimitView struct {
	DayLimitUsd *float64 `json:"day_limit_usd"`
	D7LimitUsd  *float64 `json:"d7_limit_usd"`
	D30LimitUsd *float64 `json:"d30_limit_usd"`
}

func centsPtrToUsd(c *int64) *float64 {
	if c == nil {
		return nil
	}
	v := money.CentsToUSD(*c)
	return &v
}

func toWorkspaceView(ws *biz.Workspace) workspaceView {
	v := workspaceView{
		ID:        idcodec.Encode(idcodec.PrefixWorkspace, ws.ID),
		Label:     ws.Label,
		Type:      ws.Type,
		Role:      ws.Role,
		Timezone:  ws.Timezone,
		CreatedAt: ws.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
	}
	if ws.Role != biz.RoleMember {
		balance := money.CentsToUSD(ws.BalanceUsdCents)
		spend := money.CentsToUSD(ws.MonthSpendUsdCents)
		v.BalanceUsd, v.MonthSpendUsd = &balance, &spend
		v.APIKeyCount, v.MemberCount = &ws.APIKeyCount, &ws.MemberCount
	}
	if ws.Role != biz.RoleMember && ws.APIKeyDefaultLimits != nil {
		v.APIKeyDefaultLimits = &apiKeyDefaultLimitView{
			DayLimitUsd: centsPtrToUsd(ws.APIKeyDefaultLimits.DayLimitUsdCents),
			D7LimitUsd:  centsPtrToUsd(ws.APIKeyDefaultLimits.D7LimitUsdCents),
			D30LimitUsd: centsPtrToUsd(ws.APIKeyDefaultLimits.D30LimitUsdCents),
		}
	}
	if ws.Role != biz.RoleMember && ws.Settings != nil {
		v.Settings = map[string]any{
			"premium_model_guard_enabled": ws.Settings.PremiumModelGuardEnabled,
			"billing_window":              ws.Settings.BillingWindow,
		}
	}
	return v
}

// List handles GET /api/v1/workspace/list (§2.1).
func (s *WorkspaceService) List(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	items, err := s.uc.List(ctx, userID)
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]workspaceView, 0, len(items))
	for _, ws := range items {
		views = append(views, toWorkspaceView(ws))
	}
	return success(ctx, map[string]any{"items": views})
}

// Get handles GET /api/v1/workspace/get?workspace_id= (§2.2).
func (s *WorkspaceService) Get(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	ws, err := s.uc.Get(ctx, userID, wsID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toWorkspaceView(ws))
}

type createWorkspaceRequest struct {
	Label    string `json:"label"`
	SeatPlan string `json:"seat_plan"`
}

// Create handles POST /api/v1/workspace/create (§2.4).
func (s *WorkspaceService) Create(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req createWorkspaceRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	ws, err := s.uc.Create(ctx, biz.CreateWorkspaceInput{Label: req.Label, OwnerUserID: userID})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toWorkspaceView(ws))
}

type updateWorkspaceRequest struct {
	WorkspaceID         string  `json:"workspace_id"`
	Label               *string `json:"label"`
	Timezone            *string `json:"timezone"`
	APIKeyDefaultLimits *struct {
		DayLimitUsd json.RawMessage `json:"day_limit_usd"`
		D7LimitUsd  json.RawMessage `json:"d7_limit_usd"`
		D30LimitUsd json.RawMessage `json:"d30_limit_usd"`
	} `json:"api_key_default_limits"`
	Settings *struct {
		PremiumModelGuardEnabled *bool `json:"premium_model_guard_enabled"`
	} `json:"settings"`
}

// Update handles POST /api/v1/workspace/update (§2.3).
func (s *WorkspaceService) Update(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req updateWorkspaceRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	in := biz.UpdateWorkspaceInput{Label: req.Label, Timezone: req.Timezone}
	if req.APIKeyDefaultLimits != nil {
		day, dayErr := parseOptionalUSDCents(req.APIKeyDefaultLimits.DayLimitUsd, "day_limit_usd")
		week, weekErr := parseOptionalUSDCents(req.APIKeyDefaultLimits.D7LimitUsd, "d7_limit_usd")
		month, monthErr := parseOptionalUSDCents(req.APIKeyDefaultLimits.D30LimitUsd, "d30_limit_usd")
		if err := errors.Join(dayErr, weekErr, monthErr); err != nil {
			return fail(ctx, apierr.New(apierr.ValidationFailed, err.Error()))
		}
		in.SetAPIKeyDefaultLimits = true
		in.APIKeyDefaultLimits = &biz.APIKeyDefaultLimits{
			DayLimitUsdCents: day,
			D7LimitUsdCents:  week,
			D30LimitUsdCents: month,
		}
	}
	if req.Settings != nil && req.Settings.PremiumModelGuardEnabled != nil {
		in.Settings = &biz.WorkspaceSettings{PremiumModelGuardEnabled: *req.Settings.PremiumModelGuardEnabled}
	}
	ws, err := s.uc.Update(ctx, userID, wsID, in)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toWorkspaceView(ws))
}

// ListMembers handles GET /api/v1/member/list (§3.1).
func (s *WorkspaceService) ListMembers(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 20))
	members, total, err := s.uc.ListMembers(ctx, userID, wsID, q.Get("q"), q.Get("status"), page.Offset(), page.Limit())
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]memberView, 0, len(members))
	for _, m := range members {
		views = append(views, toMemberView(m))
	}
	return success(ctx, pagination.NewPage(views, total, page))
}

// --- Member write ops (§3.2 - §3.6) ----------------------------------------

type inviteMemberRequest struct {
	WorkspaceID string `json:"workspace_id"`
	Email       string `json:"email"`
	Name        string `json:"name"`
	Role        string `json:"role"`
}

// InviteMember handles POST /api/v1/member/invite (§3.2).
func (s *WorkspaceService) InviteMember(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req inviteMemberRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	res, err := s.uc.InviteMember(ctx, biz.InviteMemberInput{
		InviterUserID: userID,
		WorkspaceID:   wsID,
		Email:         req.Email,
		Name:          req.Name,
		Role:          req.Role,
	})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{
		"member":       toMemberView(res.Member),
		"email_queued": res.EmailQueued,
	})
}

type updateMemberRequest struct {
	WorkspaceID string  `json:"workspace_id"`
	MemberID    string  `json:"member_id"`
	Role        *string `json:"role"`
	Status      *string `json:"status"`
}

// UpdateMember handles POST /api/v1/member/update (§3.3).
func (s *WorkspaceService) UpdateMember(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req updateMemberRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, mid, derr := decodeWSMember(req.WorkspaceID, req.MemberID)
	if derr != nil {
		return fail(ctx, derr)
	}
	m, err := s.uc.UpdateMember(ctx, biz.UpdateMemberInput{
		ActorUserID: userID,
		WorkspaceID: wsID,
		MemberID:    mid,
		Role:        req.Role,
		Status:      req.Status,
	})
	if err != nil {
		return fail(ctx, err)
	}
	ctx.Response().Header().Set("X-Audit-Before-Role", m.PreviousRole)
	ctx.Response().Header().Set("X-Audit-Before-Status", m.PreviousStatus)
	return success(ctx, toMemberView(m))
}

type memberRefRequest struct {
	WorkspaceID string `json:"workspace_id"`
	MemberID    string `json:"member_id"`
}

// RemoveMember handles POST /api/v1/member/remove (§3.4).
func (s *WorkspaceService) RemoveMember(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req memberRefRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, mid, derr := decodeWSMember(req.WorkspaceID, req.MemberID)
	if derr != nil {
		return fail(ctx, derr)
	}
	revoked, err := s.uc.RemoveMember(ctx, userID, wsID, mid)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"ok": true, "revoked_key_count": revoked})
}

// AdminSetMemberStatus handles the trusted internal admin member status
// mutation. Authentication is enforced by the internal server's token filter;
// the usecase still protects owners and disables keys on suspension.
func (s *WorkspaceService) AdminSetMemberStatus(ctx transporthttp.Context) error {
	var req updateMemberRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, mid, derr := decodeWSMember(req.WorkspaceID, req.MemberID)
	if derr != nil {
		return fail(ctx, derr)
	}
	if req.Status == nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "status is required"))
	}
	member, revoked, err := s.uc.AdminSetMemberStatus(ctx, wsID, mid, *req.Status)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{
		"member":            toMemberView(member),
		"revoked_key_count": revoked,
	})
}

// AdminRemoveMember handles logical member removal from the trusted internal
// admin surface. Historical membership remains available for billing/log joins.
func (s *WorkspaceService) AdminRemoveMember(ctx transporthttp.Context) error {
	var req memberRefRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, mid, derr := decodeWSMember(req.WorkspaceID, req.MemberID)
	if derr != nil {
		return fail(ctx, derr)
	}
	revoked, err := s.uc.AdminRemoveMember(ctx, wsID, mid)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"ok": true, "revoked_key_count": revoked})
}

// ResendInvite handles POST /api/v1/member/resend_invite (§3.5).
func (s *WorkspaceService) ResendInvite(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req memberRefRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, mid, derr := decodeWSMember(req.WorkspaceID, req.MemberID)
	if derr != nil {
		return fail(ctx, derr)
	}
	expiresAt, err := s.uc.ResendInvite(ctx, userID, wsID, mid)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{
		"queued":     true,
		"expires_at": expiresAt.UTC().Format(time.RFC3339),
	})
}

type acceptInviteRequest struct {
	InviteToken string `json:"invite_token"`
	InviteID    string `json:"invite_id"`
}

// AcceptInvite handles POST /api/v1/member/accept_invite (§3.6). This route is
// registered public (no JWT filter) — an unauthenticated caller receives
// requires_login=true. When a Bearer token is present in the Authorization
// header we parse it inline (using the platform JWT secret) so both
// authenticated and unauthenticated callers work.
func (s *WorkspaceService) AcceptInvite(ctx transporthttp.Context) error {
	var req acceptInviteRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	var inviteID int64
	if req.InviteID != "" {
		var err error
		inviteID, err = idcodec.Decode(idcodec.PrefixInvite, req.InviteID)
		if err != nil {
			return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid invite_id"))
		}
	}
	uid, err := s.resolveBearerUser(ctx, ctx.Request().Header.Get("Authorization"))
	if err != nil {
		return fail(ctx, err)
	}
	res, err := s.uc.AcceptInvite(ctx, biz.AcceptInviteInput{
		Token:         req.InviteToken,
		InviteID:      inviteID,
		CurrentUserID: uid,
	})
	if err != nil {
		return fail(ctx, err)
	}
	resp := map[string]any{"requires_login": res.RequiresLogin}
	if res.Workspace != nil {
		resp["workspace"] = toWorkspaceView(res.Workspace)
	}
	if res.Member != nil {
		resp["member"] = toMemberView(res.Member)
	}
	return success(ctx, resp)
}

type myInviteWorkspaceView struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Type  string `json:"type"`
}

type myInviteView struct {
	ID          string                `json:"id"`
	Workspace   myInviteWorkspaceView `json:"workspace"`
	Role        string                `json:"role"`
	InviterName string                `json:"inviter_name,omitempty"`
	Status      string                `json:"status"`
	InvitedAt   string                `json:"invited_at"`
	ExpiresAt   string                `json:"expires_at"`
	LastSentAt  string                `json:"last_sent_at"`
	ResendCount int                   `json:"resend_count"`
}

func toMyInviteView(item *biz.MyInvite, now time.Time) myInviteView {
	lastSentAt := item.Invite.CreatedAt
	if item.Invite.LastResentAt != nil {
		lastSentAt = *item.Invite.LastResentAt
	}
	return myInviteView{
		ID: idcodec.Encode(idcodec.PrefixInvite, item.Invite.ID),
		Workspace: myInviteWorkspaceView{
			ID:    idcodec.Encode(idcodec.PrefixWorkspace, item.Workspace.ID),
			Label: item.Workspace.Label,
			Type:  item.Workspace.Type,
		},
		Role:        item.Role,
		InviterName: item.InviterName,
		Status:      biz.MyInviteStatus(item.Invite, now),
		InvitedAt:   item.Invite.CreatedAt.UTC().Format(time.RFC3339),
		ExpiresAt:   item.Invite.ExpiresAt.UTC().Format(time.RFC3339),
		LastSentAt:  lastSentAt.UTC().Format(time.RFC3339),
		ResendCount: item.Invite.ResentCount,
	}
}

// ListMyInvites handles GET /api/v1/member/my_invites for the authenticated
// recipient. The account email is always derived server-side.
func (s *WorkspaceService) ListMyInvites(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 20))
	items, total, err := s.uc.ListMyInvites(ctx, userID, q.Get("status"), page.Offset(), page.Limit())
	if err != nil {
		return fail(ctx, err)
	}
	now := time.Now()
	views := make([]myInviteView, 0, len(items))
	for _, item := range items {
		views = append(views, toMyInviteView(item, now))
	}
	return success(ctx, pagination.NewPage(views, total, page))
}

// GetMyInvite handles GET /api/v1/member/my_invite/get. invite_id and
// invite_token are mutually exclusive; the token form maps email deep links to
// the recipient-safe external invite record.
func (s *WorkspaceService) GetMyInvite(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	var inviteID int64
	if enc := q.Get("invite_id"); enc != "" {
		inviteID, err = idcodec.Decode(idcodec.PrefixInvite, enc)
		if err != nil {
			return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid invite_id"))
		}
	}
	item, err := s.uc.GetMyInvite(ctx, userID, inviteID, q.Get("invite_token"))
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toMyInviteView(item, time.Now()))
}

type myInviteRefRequest struct {
	InviteID string `json:"invite_id"`
}

// RejectMyInvite handles POST /api/v1/member/my_invite/reject.
func (s *WorkspaceService) RejectMyInvite(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req myInviteRefRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	inviteID, err := idcodec.Decode(idcodec.PrefixInvite, req.InviteID)
	if err != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid invite_id"))
	}
	item, err := s.uc.RejectMyInvite(ctx, userID, inviteID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toMyInviteView(item, time.Now()))
}

// resolveBearerUser keeps the invite route callable before login, but treats a
// supplied credential exactly like every protected endpoint: malformed,
// revoked, stale, inactive, or insufficient-MFA sessions fail closed.
func (s *WorkspaceService) resolveBearerUser(ctx context.Context, authHeader string) (int64, error) {
	authHeader = strings.TrimSpace(authHeader)
	if authHeader == "" {
		return 0, nil
	}
	if !strings.HasPrefix(authHeader, "Bearer ") || strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer ")) == "" {
		return 0, apierr.New(apierr.InvalidToken, "invalid access token")
	}
	token := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
	claims, err := pkgjwt.ParseToken(s.jwtSecret, token)
	if err != nil || s.accessSessions == nil || s.accessSessions.ValidateAccessSession(ctx, claims) != nil {
		return 0, apierr.New(apierr.InvalidToken, "invalid or expired token")
	}
	uid, err := idcodec.Decode(idcodec.PrefixUser, claims.UserID)
	if err != nil {
		return 0, apierr.New(apierr.InvalidToken, "invalid access token subject")
	}
	return uid, nil
}

func decodeWSMember(wsEnc, memberEnc string) (int64, int64, error) {
	wsID, err := idcodec.Decode(idcodec.PrefixWorkspace, wsEnc)
	if err != nil {
		return 0, 0, apierr.New(apierr.ValidationFailed, "invalid workspace_id")
	}
	mid, err := idcodec.Decode(idcodec.PrefixMember, memberEnc)
	if err != nil {
		return 0, 0, apierr.New(apierr.ValidationFailed, "invalid member_id")
	}
	return wsID, mid, nil
}

type memberView struct {
	ID                 string  `json:"id"`
	UserID             string  `json:"user_id"`
	Name               string  `json:"name"`
	Email              string  `json:"email"`
	Role               string  `json:"role"`
	Status             string  `json:"status"`
	MonthSpendUsd      float64 `json:"month_spend_usd"`
	JoinedAt           *string `json:"joined_at,omitempty"`
	LastActiveAt       *string `json:"last_active_at,omitempty"`
	RemovedAt          *string `json:"removed_at,omitempty"`
	InviteStatus       string  `json:"invite_status"`
	InviteExpiresAt    *string `json:"invite_expires_at,omitempty"`
	InviteLastSentAt   *string `json:"invite_last_sent_at,omitempty"`
	InviteResendCount  int     `json:"invite_resend_count"`
	IsWorkspaceCreator bool    `json:"is_workspace_creator"`
	RoleLocked         bool    `json:"role_locked"`
}

func toMemberView(m *biz.Member) memberView {
	v := memberView{
		ID:                 idcodec.Encode(idcodec.PrefixMember, m.ID),
		Name:               m.Name,
		Email:              m.Email,
		Role:               m.Role,
		Status:             m.Status,
		MonthSpendUsd:      money.CentsToUSD(m.MonthSpendUsdCents),
		IsWorkspaceCreator: m.IsWorkspaceCreator,
		RoleLocked:         m.IsWorkspaceCreator,
	}
	if m.UserID != 0 {
		v.UserID = idcodec.Encode(idcodec.PrefixUser, m.UserID)
	}
	if m.JoinedAt != nil {
		s := m.JoinedAt.UTC().Format("2006-01-02T15:04:05Z")
		v.JoinedAt = &s
	}
	if m.LastActiveAt != nil {
		s := m.LastActiveAt.UTC().Format("2006-01-02T15:04:05Z")
		v.LastActiveAt = &s
	}
	if m.RemovedAt != nil {
		s := m.RemovedAt.UTC().Format("2006-01-02T15:04:05Z")
		v.RemovedAt = &s
	}
	v.InviteStatus = memberInviteStatus(m, time.Now())
	if m.Invite != nil {
		expires := m.Invite.ExpiresAt.UTC().Format(time.RFC3339)
		v.InviteExpiresAt = &expires
		lastSent := m.Invite.CreatedAt
		if m.Invite.LastResentAt != nil {
			lastSent = *m.Invite.LastResentAt
		}
		formatted := lastSent.UTC().Format(time.RFC3339)
		v.InviteLastSentAt = &formatted
		v.InviteResendCount = m.Invite.ResentCount
	}
	return v
}

func memberInviteStatus(m *biz.Member, now time.Time) string {
	if m.Status == biz.MemberActive {
		return "accepted"
	}
	if m.Status == biz.MemberSuspended {
		return "suspended"
	}
	if m.Invite == nil {
		return "pending"
	}
	if m.Invite.AcceptedAt != nil {
		return "accepted"
	}
	if m.Invite.RejectedAt != nil {
		return "rejected"
	}
	if m.Invite.RevokedAt != nil {
		return "revoked"
	}
	if !m.Invite.ExpiresAt.After(now) {
		return "expired"
	}
	return "pending"
}

// --- shared workspace-context helpers --------------------------------------

// workspaceIDFromQuery resolves the explicit Workspace context. JWT org_id is
// a login/default-selection hint, never the authoritative request scope.
func workspaceIDFromQuery(ctx transporthttp.Context) (int64, error) {
	enc := ctx.Query().Get("workspace_id")
	if enc == "" {
		return 0, apierr.New(apierr.ValidationFailed, "workspace_id is required")
	}
	id, err := idcodec.Decode(idcodec.PrefixWorkspace, enc)
	if err != nil {
		return 0, apierr.New(apierr.ValidationFailed, "invalid workspace_id")
	}
	return id, nil
}
