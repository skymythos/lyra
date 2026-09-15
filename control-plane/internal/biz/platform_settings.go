package biz

import (
	"context"
	"errors"
	"net/mail"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
)

var (
	ErrAccountEmailExists     = errors.New("account email already exists")
	ErrMemberLifecycleChanged = errors.New("member lifecycle changed concurrently")
)

const DefaultPlatformTimezone = "Asia/Shanghai"

type APIKeyDefaultLimits struct {
	DayLimitUsdCents *int64 `json:"day_limit_usd_cents,omitempty"`
	D7LimitUsdCents  *int64 `json:"d7_limit_usd_cents,omitempty"`
	D30LimitUsdCents *int64 `json:"d30_limit_usd_cents,omitempty"`
}

type PlatformFeatureSettings struct {
	PremiumModelGuardEnabled bool     `json:"premium_model_guard_enabled"`
	PremiumModels            []string `json:"premium_models,omitempty"`
	BillingWindow            string   `json:"billing_window,omitempty"`
}

type PlatformSettings struct {
	CreatorUserID       int64
	Label               string
	Timezone            string
	APIKeyDefaultLimits *APIKeyDefaultLimits
	Settings            *PlatformFeatureSettings
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

type Member struct {
	UserID            int64
	Name              string
	Email             string
	AvatarURL         string
	Role              string
	AccountStatus     string
	AccessStatus      string
	MonthSpendUSD     string
	DayLimitUsdCents  *int64
	D7LimitUsdCents   *int64
	D30LimitUsdCents  *int64
	LimitsAnchor      time.Time
	JoinedAt          time.Time
	LastActiveAt      *time.Time
	RemovedAt         *time.Time
	IsPlatformCreator bool
}

type PlatformRepo interface {
	GetSettings(context.Context) (*PlatformSettings, error)
	UpdateSettings(context.Context, map[string]any) (*PlatformSettings, error)
	ListMembers(context.Context, MemberListFilter, int, int) ([]*Member, int64, error)
	GetMember(context.Context, int64) (*Member, error)
	CreateMemberAccount(context.Context, NewUserInput) (*Member, error)
	UpdateMember(context.Context, int64, map[string]any) (*Member, error)
	SetMemberAccessStatus(context.Context, int64, string) (*Member, int64, error)
	RemoveMemberAccess(context.Context, int64) (int64, error)
}

type PlatformUsecase struct {
	repo     PlatformRepo
	identity *IdentityUsecase
}

func NewPlatformUsecase(repo PlatformRepo, identity *IdentityUsecase) *PlatformUsecase {
	return &PlatformUsecase{repo: repo, identity: identity}
}

func NormalizePlatformTimezone(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" || value == "Local" {
		return "", apierr.New(apierr.ValidationFailed, "timezone must be a valid IANA timezone")
	}
	location, err := time.LoadLocation(value)
	if err != nil {
		return "", apierr.New(apierr.ValidationFailed, "timezone must be a valid IANA timezone")
	}
	return location.String(), nil
}

func PlatformTimezoneOrDefault(value string) string {
	if timezone, err := NormalizePlatformTimezone(value); err == nil {
		return timezone
	}
	return DefaultPlatformTimezone
}

func (uc *PlatformUsecase) GetSettings(ctx context.Context, actorUserID int64) (*PlatformSettings, error) {
	if _, err := uc.identity.Resolve(ctx, actorUserID); err != nil {
		return nil, err
	}
	settings, err := uc.repo.GetSettings(ctx)
	if err != nil {
		return nil, err
	}
	if settings == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "platform settings not found")
	}
	return settings, nil
}

type UpdatePlatformSettingsInput struct {
	Label                  *string
	Timezone               *string
	SetAPIKeyDefaultLimits bool
	APIKeyDefaultLimits    *APIKeyDefaultLimits
	Settings               *PlatformFeatureSettings
}

func (uc *PlatformUsecase) UpdateSettings(ctx context.Context, actorUserID int64, in UpdatePlatformSettingsInput) (*PlatformSettings, error) {
	if _, err := uc.identity.RequireAdmin(ctx, actorUserID); err != nil {
		return nil, err
	}
	fields := map[string]any{}
	if in.Label != nil {
		label := strings.TrimSpace(*in.Label)
		if label == "" {
			return nil, apierr.New(apierr.ValidationFailed, "label is required")
		}
		fields["label"] = label
	}
	if in.Timezone != nil {
		timezone, err := NormalizePlatformTimezone(*in.Timezone)
		if err != nil {
			return nil, err
		}
		fields["timezone"] = timezone
	}
	if in.SetAPIKeyDefaultLimits {
		fields["api_key_default_limits"] = in.APIKeyDefaultLimits
	}
	if in.Settings != nil {
		fields["settings"] = in.Settings
	}
	return uc.repo.UpdateSettings(ctx, fields)
}

// Legal member-list sort keys. Empty keeps the default join order.
const (
	MemberSortMonthSpendUsd = "month_spend_usd"
	MemberSortAsc           = "asc"
	MemberSortDesc          = "desc"
)

// MemberListFilter is the optional member-list query. Empty Query matches all
// names; AccessStatus/Role "all" or empty skip those predicates.
type MemberListFilter struct {
	Query        string
	AccessStatus string
	Role         string
	Sort         string
	Order        string
}

func (uc *PlatformUsecase) ListMembers(ctx context.Context, actorUserID int64, filter MemberListFilter, offset, limit int) ([]*Member, int64, error) {
	if _, err := uc.identity.RequireAdmin(ctx, actorUserID); err != nil {
		return nil, 0, err
	}
	if filter.AccessStatus != "" && filter.AccessStatus != "all" && filter.AccessStatus != AccessActive && filter.AccessStatus != AccessSuspended {
		return nil, 0, apierr.New(apierr.ValidationFailed, "invalid access_status")
	}
	if filter.Role != "" && filter.Role != "all" && filter.Role != RoleAdmin && filter.Role != RoleMember {
		return nil, 0, apierr.New(apierr.ValidationFailed, "invalid role")
	}
	if filter.Sort != "" && filter.Sort != MemberSortMonthSpendUsd {
		return nil, 0, apierr.New(apierr.ValidationFailed, "invalid sort")
	}
	if filter.Order != "" && filter.Order != MemberSortAsc && filter.Order != MemberSortDesc {
		return nil, 0, apierr.New(apierr.ValidationFailed, "invalid order")
	}
	filter.Query = strings.TrimSpace(filter.Query)
	return uc.repo.ListMembers(ctx, filter, offset, limit)
}

func (uc *PlatformUsecase) ResolveAssignableUser(ctx context.Context, actorUserID, targetUserID int64) (*Member, error) {
	identity, err := uc.identity.Resolve(ctx, actorUserID)
	if err != nil {
		return nil, err
	}
	if !identity.IsAdmin() && actorUserID != targetUserID {
		return nil, apierr.New(apierr.PermissionDenied, "cannot assign resources to another user")
	}
	member, err := uc.repo.GetMember(ctx, targetUserID)
	if err != nil {
		return nil, err
	}
	if member == nil || member.AccountStatus != "active" || member.AccessStatus != AccessActive || member.RemovedAt != nil {
		return nil, apierr.New(apierr.ResourceNotFound, "active user not found")
	}
	return member, nil
}

type CreateMemberAccountInput struct {
	ActorUserID         int64
	Name                string
	Email               string
	Password            string
	Locale              string
	Role                string
	AccessStatus        string
	SpendLimitsProvided bool
	DayLimitUsdCents    *int64
	D7LimitUsdCents     *int64
	D30LimitUsdCents    *int64
}

func (uc *PlatformUsecase) CreateMemberAccount(ctx context.Context, in CreateMemberAccountInput) (*Member, error) {
	if _, err := uc.identity.RequireAdmin(ctx, in.ActorUserID); err != nil {
		return nil, err
	}
	email := NormalizeEmail(in.Email)
	parsed, err := mail.ParseAddress(email)
	if err != nil || parsed.Address != email {
		return nil, apierr.New(apierr.ValidationFailed, "invalid email")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, apierr.New(apierr.ValidationFailed, "name is required")
	}
	if passwordErr := validatePassword(in.Password); passwordErr != nil {
		return nil, passwordErr
	}
	hash, err := crypto.HashPassword(in.Password)
	if err != nil {
		return nil, err
	}
	locale := in.Locale
	if locale != "zh-CN" && locale != "en-US" {
		locale = "en-US"
	}
	role := in.Role
	if role == "" {
		role = RoleMember
	}
	if role != RoleAdmin && role != RoleMember {
		return nil, apierr.New(apierr.ValidationFailed, "invalid role")
	}
	accessStatus := in.AccessStatus
	if accessStatus == "" {
		accessStatus = AccessActive
	}
	if accessStatus != AccessActive && accessStatus != AccessSuspended {
		return nil, apierr.New(apierr.ValidationFailed, "invalid access_status")
	}
	return uc.repo.CreateMemberAccount(ctx, NewUserInput{
		Email: email, Name: name, PasswordHash: hash, Locale: locale,
		Timezone: DefaultPlatformTimezone, Role: role, AccessStatus: accessStatus,
		SpendLimitsProvided: in.SpendLimitsProvided,
		DayLimitUsdCents:    in.DayLimitUsdCents,
		D7LimitUsdCents:     in.D7LimitUsdCents,
		D30LimitUsdCents:    in.D30LimitUsdCents,
	})
}

type UpdateMemberInput struct {
	ActorUserID  int64
	UserID       int64
	Name         *string
	Email        *string
	Role         *string
	AccessStatus *string
}

func (uc *PlatformUsecase) UpdateMember(ctx context.Context, in UpdateMemberInput) (*Member, error) {
	if _, err := uc.identity.RequireAdmin(ctx, in.ActorUserID); err != nil {
		return nil, err
	}
	member, err := uc.repo.GetMember(ctx, in.UserID)
	if err != nil {
		return nil, err
	}
	if member == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "member not found")
	}
	fields := map[string]any{}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			return nil, apierr.New(apierr.ValidationFailed, "name is required")
		}
		fields["name"] = name
	}
	if in.Email != nil {
		email := NormalizeEmail(*in.Email)
		parsed, err := mail.ParseAddress(email)
		if err != nil || parsed.Address != email {
			return nil, apierr.New(apierr.ValidationFailed, "invalid email")
		}
		fields["email"] = email
		fields["email_normalized"] = email
	}
	if in.Role != nil {
		if *in.Role != RoleAdmin && *in.Role != RoleMember {
			return nil, apierr.New(apierr.ValidationFailed, "invalid role")
		}
		if member.IsPlatformCreator && *in.Role != RoleAdmin {
			return nil, apierr.New(apierr.Conflict, "platform creator role cannot be changed")
		}
		fields["role"] = *in.Role
	}
	if in.AccessStatus != nil {
		if *in.AccessStatus != AccessActive && *in.AccessStatus != AccessSuspended {
			return nil, apierr.New(apierr.ValidationFailed, "invalid access_status")
		}
		if member.IsPlatformCreator && *in.AccessStatus != AccessActive {
			return nil, apierr.New(apierr.PlatformCreatorProtected, "platform creator access cannot be suspended")
		}
		if in.ActorUserID == in.UserID && *in.AccessStatus != AccessActive {
			return nil, apierr.New(apierr.SelfSuspensionForbidden, "current administrator cannot suspend itself")
		}
		return uc.setAccessStatus(ctx, in.UserID, *in.AccessStatus, fields)
	}
	return uc.repo.UpdateMember(ctx, in.UserID, fields)
}

func (uc *PlatformUsecase) setAccessStatus(ctx context.Context, userID int64, status string, fields map[string]any) (*Member, error) {
	if len(fields) > 0 {
		if _, err := uc.repo.UpdateMember(ctx, userID, fields); err != nil {
			return nil, err
		}
	}
	member, _, err := uc.repo.SetMemberAccessStatus(ctx, userID, status)
	return member, err
}

func (uc *PlatformUsecase) RemoveMember(ctx context.Context, actorUserID, userID int64) (int64, error) {
	if _, err := uc.identity.RequireAdmin(ctx, actorUserID); err != nil {
		return 0, err
	}
	member, err := uc.repo.GetMember(ctx, userID)
	if err != nil {
		return 0, err
	}
	if member == nil {
		return 0, apierr.New(apierr.ResourceNotFound, "member not found")
	}
	if member.IsPlatformCreator {
		return 0, apierr.New(apierr.Conflict, "platform creator cannot be removed")
	}
	if actorUserID == userID {
		return 0, apierr.New(apierr.Conflict, "current administrator cannot remove itself")
	}
	return uc.repo.RemoveMemberAccess(ctx, userID)
}
