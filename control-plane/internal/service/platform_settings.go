package service

import (
	"encoding/json"
	"errors"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type apiKeyDefaultLimitView struct {
	DayLimitUsd *float64 `json:"day_limit_usd"`
	D7LimitUsd  *float64 `json:"d7_limit_usd"`
	D30LimitUsd *float64 `json:"d30_limit_usd"`
}

func centsPtrToUsd(value *int64) *float64 {
	if value == nil {
		return nil
	}
	converted := money.CentsToUSD(*value)
	return &converted
}

// optionalSpendLimitCents converts an optional USD decimal string into cents.
// A nil or empty value stays nil, meaning "no limit".
func optionalSpendLimitCents(value *string, field string) (*int64, error) {
	if value == nil || *value == "" {
		return nil, nil
	}
	amount, err := money.ParseDecimal(*value)
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, field+" must be a decimal USD string")
	}
	cents, err := exactUSDCents(&amount, field, false)
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, err.Error())
	}
	return &cents, nil
}

type platformSettingsView struct {
	Label               string                  `json:"label"`
	Timezone            string                  `json:"timezone"`
	APIKeyDefaultLimits *apiKeyDefaultLimitView `json:"api_key_default_limits,omitempty"`
	Settings            map[string]any          `json:"settings,omitempty"`
}

func toPlatformSettingsView(settings *biz.PlatformSettings) platformSettingsView {
	view := platformSettingsView{Label: settings.Label, Timezone: settings.Timezone}
	if settings.APIKeyDefaultLimits != nil {
		view.APIKeyDefaultLimits = &apiKeyDefaultLimitView{
			DayLimitUsd: centsPtrToUsd(settings.APIKeyDefaultLimits.DayLimitUsdCents),
			D7LimitUsd:  centsPtrToUsd(settings.APIKeyDefaultLimits.D7LimitUsdCents),
			D30LimitUsd: centsPtrToUsd(settings.APIKeyDefaultLimits.D30LimitUsdCents),
		}
	}
	if settings.Settings != nil {
		view.Settings = map[string]any{"premium_model_guard_enabled": settings.Settings.PremiumModelGuardEnabled}
	}
	return view
}

func (s *PlatformService) GetSettings(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	settings, err := s.platform.GetSettings(ctx, userID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toPlatformSettingsView(settings))
}

type updatePlatformSettingsRequest struct {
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

func (s *PlatformService) UpdateSettings(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req updatePlatformSettingsRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	in := biz.UpdatePlatformSettingsInput{Label: req.Label, Timezone: req.Timezone}
	if req.APIKeyDefaultLimits != nil {
		day, dayErr := parseOptionalUSDCents(req.APIKeyDefaultLimits.DayLimitUsd, "day_limit_usd")
		week, weekErr := parseOptionalUSDCents(req.APIKeyDefaultLimits.D7LimitUsd, "d7_limit_usd")
		month, monthErr := parseOptionalUSDCents(req.APIKeyDefaultLimits.D30LimitUsd, "d30_limit_usd")
		if err := errors.Join(dayErr, weekErr, monthErr); err != nil {
			return fail(ctx, apierr.New(apierr.ValidationFailed, err.Error()))
		}
		in.SetAPIKeyDefaultLimits = true
		in.APIKeyDefaultLimits = &biz.APIKeyDefaultLimits{DayLimitUsdCents: day, D7LimitUsdCents: week, D30LimitUsdCents: month}
	}
	if req.Settings != nil && req.Settings.PremiumModelGuardEnabled != nil {
		in.Settings = &biz.PlatformFeatureSettings{PremiumModelGuardEnabled: *req.Settings.PremiumModelGuardEnabled}
	}
	settings, err := s.platform.UpdateSettings(ctx, userID, in)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toPlatformSettingsView(settings))
}

func (s *PlatformService) ListMembers(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	query := ctx.Query()
	page := pagination.Normalize(atoiDefault(query.Get("page"), 1), atoiDefault(query.Get("page_size"), 20))
	members, total, err := s.platform.ListMembers(ctx, userID, biz.MemberListFilter{
		Query:        query.Get("q"),
		AccessStatus: query.Get("access_status"),
		Role:         query.Get("role"),
		Sort:         query.Get("sort"),
		Order:        query.Get("order"),
	}, page.Offset(), page.Limit())
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]memberView, 0, len(members))
	for _, member := range members {
		views = append(views, toMemberView(member))
	}
	return success(ctx, pagination.NewPage(views, total, page))
}

type createMemberAccountRequest struct {
	Name         string  `json:"name"`
	Email        string  `json:"email"`
	Password     string  `json:"password"`
	Locale       string  `json:"locale"`
	Role         string  `json:"role"`
	AccessStatus string  `json:"access_status"`
	DayLimitUsd  *string `json:"day_limit_usd"`
	D7LimitUsd   *string `json:"d7_limit_usd"`
	D30LimitUsd  *string `json:"d30_limit_usd"`
}

func (s *PlatformService) CreateMemberAccount(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req createMemberAccountRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	var raw map[string]json.RawMessage
	if err := bindJSON(ctx, &raw); err != nil {
		return fail(ctx, err)
	}
	limitsProvided := false
	for _, field := range []string{"day_limit_usd", "d7_limit_usd", "d30_limit_usd"} {
		if _, ok := raw[field]; ok {
			limitsProvided = true
			break
		}
	}
	day, err := optionalSpendLimitCents(req.DayLimitUsd, "day_limit_usd")
	if err != nil {
		return fail(ctx, err)
	}
	d7, err := optionalSpendLimitCents(req.D7LimitUsd, "d7_limit_usd")
	if err != nil {
		return fail(ctx, err)
	}
	d30, err := optionalSpendLimitCents(req.D30LimitUsd, "d30_limit_usd")
	if err != nil {
		return fail(ctx, err)
	}
	member, err := s.platform.CreateMemberAccount(ctx, biz.CreateMemberAccountInput{
		ActorUserID: userID, Name: req.Name, Email: req.Email, Password: req.Password, Locale: req.Locale,
		Role: req.Role, AccessStatus: req.AccessStatus,
		SpendLimitsProvided: limitsProvided,
		DayLimitUsdCents:    day, D7LimitUsdCents: d7, D30LimitUsdCents: d30,
	})
	if errors.Is(err, biz.ErrAccountEmailExists) {
		err = apierr.New(apierr.EmailTaken, "account email already exists")
	}
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"member": toMemberView(member)})
}

type updateMemberRequest struct {
	UserID       string  `json:"user_id"`
	Name         *string `json:"name"`
	Email        *string `json:"email"`
	Role         *string `json:"role"`
	AccessStatus *string `json:"access_status"`
}

func (s *PlatformService) UpdateMember(ctx transporthttp.Context) error {
	actorUserID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req updateMemberRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	targetUserID, err := idcodec.Decode(idcodec.PrefixUser, req.UserID)
	if err != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid user_id"))
	}
	member, err := s.platform.UpdateMember(ctx, biz.UpdateMemberInput{
		ActorUserID: actorUserID, UserID: targetUserID, Name: req.Name, Email: req.Email,
		Role: req.Role, AccessStatus: req.AccessStatus,
	})
	if errors.Is(err, biz.ErrAccountEmailExists) {
		err = apierr.New(apierr.EmailTaken, "account email already exists")
	}
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toMemberView(member))
}

type removeMemberRequest struct {
	UserID string `json:"user_id"`
}

func (s *PlatformService) RemoveMember(ctx transporthttp.Context) error {
	actorUserID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req removeMemberRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	targetUserID, err := idcodec.Decode(idcodec.PrefixUser, req.UserID)
	if err != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid user_id"))
	}
	revoked, err := s.platform.RemoveMember(ctx, actorUserID, targetUserID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"ok": true, "revoked_key_count": revoked})
}

type memberView struct {
	UserID            string  `json:"user_id"`
	Name              string  `json:"name"`
	Email             string  `json:"email"`
	AvatarURL         string  `json:"avatar_url,omitempty"`
	Role              string  `json:"role"`
	AccountStatus     string  `json:"account_status"`
	AccessStatus      string  `json:"access_status"`
	MonthSpendUsd     float64 `json:"month_spend_usd"`
	JoinedAt          string  `json:"joined_at"`
	LastActiveAt      *string `json:"last_active_at,omitempty"`
	RemovedAt         *string `json:"removed_at,omitempty"`
	IsPlatformCreator bool    `json:"is_platform_creator"`
}

func toMemberView(member *biz.Member) memberView {
	amount, _ := money.ParseDecimal(member.MonthSpendUSD)
	view := memberView{
		UserID: idcodec.Encode(idcodec.PrefixUser, member.UserID), Name: member.Name, Email: member.Email,
		AvatarURL: member.AvatarURL, Role: member.Role, AccountStatus: member.AccountStatus, AccessStatus: member.AccessStatus,
		MonthSpendUsd:     amount.Float64(),
		JoinedAt:          member.JoinedAt.UTC().Format("2006-01-02T15:04:05Z"),
		IsPlatformCreator: member.IsPlatformCreator,
	}
	if member.LastActiveAt != nil {
		value := member.LastActiveAt.UTC().Format("2006-01-02T15:04:05Z")
		view.LastActiveAt = &value
	}
	if member.RemovedAt != nil {
		value := member.RemovedAt.UTC().Format("2006-01-02T15:04:05Z")
		view.RemovedAt = &value
	}
	return view
}
