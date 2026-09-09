package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// SpendBudgetLimits are administrator-owned fixed-period USD caps. Nil means
// unlimited; zero disables positive-cost admission for that period.
type SpendBudgetLimits struct {
	DayLimitUsdCents *int64
	D7LimitUsdCents  *int64
	D30LimitUsdCents *int64
}

type SpendBudgetPeriod struct {
	PeriodDays               int
	LimitUsdCents            *int64
	SpentUSD, ReservedUSD    string
	RemainingUSD             *string
	PeriodStartedAt, ResetAt time.Time
}

type MemberSpendBudget struct {
	WorkspaceID, MemberID int64
	LimitsAnchor          time.Time
	Periods               []SpendBudgetPeriod
}

type APIKeySpendBudget struct {
	WorkspaceID, APIKeyID int64
	MemberID              int64
	LimitsAnchor          time.Time
	Periods               []SpendBudgetPeriod
}

type SpendBudgetRepo interface {
	GetMemberSpendBudget(context.Context, int64, int64, time.Time) (*MemberSpendBudget, error)
	GetAPIKeySpendBudget(context.Context, int64, int64, time.Time) (*APIKeySpendBudget, error)
	UpdateMemberSpendBudget(context.Context, int64, int64, SpendBudgetLimits) error
}

func (uc *SpendBudgetUsecase) GetAPIKey(ctx context.Context, actorUserID, workspaceID, apiKeyID int64) (*APIKeySpendBudget, error) {
	access, err := uc.workspaces.MemberAccess(ctx, actorUserID, workspaceID)
	if err != nil {
		return nil, err
	}
	if access == nil {
		return nil, apierr.New(apierr.WorkspaceForbidden, "not a member of this workspace")
	}
	result, err := uc.repo.GetAPIKeySpendBudget(ctx, workspaceID, apiKeyID, uc.now().UTC())
	if err != nil {
		return nil, err
	}
	if access.Role == RoleMember && result.MemberID != access.MemberID {
		return nil, apierr.New(apierr.PermissionDenied, "members may only view their own API key spend budget")
	}
	return result, nil
}

type SpendBudgetUsecase struct {
	repo       SpendBudgetRepo
	workspaces WorkspaceRepo
	now        func() time.Time
}

func NewSpendBudgetUsecase(repo SpendBudgetRepo, workspaces WorkspaceRepo) *SpendBudgetUsecase {
	return &SpendBudgetUsecase{repo: repo, workspaces: workspaces, now: time.Now}
}

func (uc *SpendBudgetUsecase) GetMember(ctx context.Context, actorUserID, workspaceID, memberID int64) (*MemberSpendBudget, error) {
	access, err := uc.workspaces.MemberAccess(ctx, actorUserID, workspaceID)
	if err != nil {
		return nil, err
	}
	if access == nil {
		return nil, apierr.New(apierr.WorkspaceForbidden, "not a member of this workspace")
	}
	if access.Role == RoleMember && access.MemberID != memberID {
		return nil, apierr.New(apierr.PermissionDenied, "members may only view their own spend budget")
	}
	return uc.repo.GetMemberSpendBudget(ctx, workspaceID, memberID, uc.now().UTC())
}

func (uc *SpendBudgetUsecase) UpdateMember(ctx context.Context, actorUserID, workspaceID, memberID int64, limits SpendBudgetLimits) (*MemberSpendBudget, error) {
	access, err := uc.workspaces.MemberAccess(ctx, actorUserID, workspaceID)
	if err != nil {
		return nil, err
	}
	if access == nil || (access.Role != RoleAdmin && !(access.Role == RoleOwner && access.IsCreator)) {
		return nil, apierr.New(apierr.PermissionDenied, "only a workspace administrator may update member spend budgets")
	}
	if err := validateSpendBudgetLimits(limits); err != nil {
		return nil, err
	}
	if err := uc.repo.UpdateMemberSpendBudget(ctx, workspaceID, memberID, limits); err != nil {
		return nil, err
	}
	return uc.repo.GetMemberSpendBudget(ctx, workspaceID, memberID, uc.now().UTC())
}

func validateSpendBudgetLimits(l SpendBudgetLimits) *apierr.AppError {
	for _, value := range []*int64{l.DayLimitUsdCents, l.D7LimitUsdCents, l.D30LimitUsdCents} {
		if value != nil && *value < 0 {
			return apierr.New(apierr.ValidationFailed, "spend limits must be non-negative")
		}
	}
	return nil
}
