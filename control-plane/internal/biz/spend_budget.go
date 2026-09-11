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

type UserSpendBudget struct {
	UserID       int64
	LimitsAnchor time.Time
	Periods      []SpendBudgetPeriod
}

type APIKeySpendBudget struct {
	APIKeyID, UserID int64
	LimitsAnchor     time.Time
	Periods          []SpendBudgetPeriod
}

type SpendBudgetRepo interface {
	GetUserSpendBudget(context.Context, int64, time.Time) (*UserSpendBudget, error)
	GetAPIKeySpendBudget(context.Context, int64, time.Time) (*APIKeySpendBudget, error)
	UpdateUserSpendBudget(context.Context, int64, SpendBudgetLimits) error
}

func (uc *SpendBudgetUsecase) GetAPIKey(ctx context.Context, actorUserID, apiKeyID int64) (*APIKeySpendBudget, error) {
	scope, err := uc.identities.ResolveUserScope(ctx, actorUserID)
	if err != nil {
		return nil, err
	}
	result, err := uc.repo.GetAPIKeySpendBudget(ctx, apiKeyID, uc.now().UTC())
	if err != nil {
		return nil, err
	}
	if !scope.AllUsers && result.UserID != scope.ActorUserID {
		return nil, apierr.New(apierr.PermissionDenied, "members may only view their own API key spend budget")
	}
	return result, nil
}

type SpendBudgetUsecase struct {
	repo       SpendBudgetRepo
	identities *IdentityUsecase
	now        func() time.Time
}

func NewSpendBudgetUsecase(repo SpendBudgetRepo, identities *IdentityUsecase) *SpendBudgetUsecase {
	return &SpendBudgetUsecase{repo: repo, identities: identities, now: time.Now}
}

func (uc *SpendBudgetUsecase) GetUser(ctx context.Context, actorUserID, userID int64) (*UserSpendBudget, error) {
	scope, err := uc.identities.ResolveUserScope(ctx, actorUserID)
	if err != nil {
		return nil, err
	}
	if !scope.AllUsers && scope.ActorUserID != userID {
		return nil, apierr.New(apierr.PermissionDenied, "members may only view their own spend budget")
	}
	return uc.repo.GetUserSpendBudget(ctx, userID, uc.now().UTC())
}

func (uc *SpendBudgetUsecase) UpdateUser(ctx context.Context, actorUserID, userID int64, limits SpendBudgetLimits) (*UserSpendBudget, error) {
	if _, err := uc.identities.RequireAdmin(ctx, actorUserID); err != nil {
		return nil, err
	}
	if err := validateSpendBudgetLimits(limits); err != nil {
		return nil, err
	}
	if err := uc.repo.UpdateUserSpendBudget(ctx, userID, limits); err != nil {
		return nil, err
	}
	return uc.repo.GetUserSpendBudget(ctx, userID, uc.now().UTC())
}

func validateSpendBudgetLimits(l SpendBudgetLimits) *apierr.AppError {
	for _, value := range []*int64{l.DayLimitUsdCents, l.D7LimitUsdCents, l.D30LimitUsdCents} {
		if value != nil && *value < 0 {
			return apierr.New(apierr.ValidationFailed, "spend limits must be non-negative")
		}
	}
	return nil
}
