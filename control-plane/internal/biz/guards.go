package biz

import (
	"context"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// UsageGuards is the biz view of the usage_guards row (§7.5).
type UsageGuards struct {
	MonthlyBudgetUsdCents    *int64
	PremiumModelGuardEnabled bool
	PremiumModels            []string
	BillingWindow            string
}

const PlatformCalendarMonth = "calendar_month"

// GuardsRepo persists usage_guards (§7.5 / §7.6).
type GuardsRepo interface {
	Get(ctx context.Context) (*UsageGuards, error)
	Upsert(ctx context.Context, g *UsageGuards) (*UsageGuards, error)
	CurrentMonthSpendUsdCents(context.Context) (int64, error)
}

// GuardsUsecase serves the usage-guards surface.
type GuardsUsecase struct {
	repo     GuardsRepo
	identity *IdentityUsecase
	log      *log.Helper
}

// NewGuardsUsecase constructs the usecase.
func NewGuardsUsecase(repo GuardsRepo, identity *IdentityUsecase, logger log.Logger) *GuardsUsecase {
	return &GuardsUsecase{repo: repo, identity: identity, log: log.NewHelper(logger)}
}

// GuardsReadResult is the aggregated §7.5 payload: guard config + this month's
// spend.
type GuardsReadResult struct {
	Guards             *UsageGuards
	MonthSpendUsdCents int64
}

// Get returns the guards + current platform calendar-month spend (§7.5).
func (uc *GuardsUsecase) Get(ctx context.Context, userID int64) (*GuardsReadResult, error) {
	if _, err := uc.identity.RequireAdmin(ctx, userID); err != nil {
		return nil, err
	}
	g, err := uc.repo.Get(ctx)
	if err != nil {
		return nil, err
	}
	if g == nil {
		g = &UsageGuards{BillingWindow: PlatformCalendarMonth}
	}
	return uc.readResult(ctx, g)
}

func (uc *GuardsUsecase) readResult(ctx context.Context, g *UsageGuards) (*GuardsReadResult, error) {
	res := &GuardsReadResult{Guards: g}
	spend, err := uc.repo.CurrentMonthSpendUsdCents(ctx)
	if err != nil {
		return nil, err
	}
	res.MonthSpendUsdCents = spend
	return res, nil
}

// UpdateGuardsInput is the §7.6 request.
type UpdateGuardsInput struct {
	MonthlyBudgetUsdCents    *int64
	SetMonthlyBudget         bool
	PremiumModelGuardEnabled *bool
	PremiumModels            []string
	BillingWindow            string
	SetPremiumModels         bool
}

// Update upserts guard config (§7.6).
func (uc *GuardsUsecase) Update(ctx context.Context, userID int64, in UpdateGuardsInput) (*GuardsReadResult, error) {
	_, err := uc.identity.RequireAdmin(ctx, userID)
	if err != nil {
		return nil, err
	}
	current, err := uc.repo.Get(ctx)
	if err != nil {
		return nil, err
	}
	if current == nil {
		current = &UsageGuards{BillingWindow: PlatformCalendarMonth}
	}
	if err := applyGuardsUpdate(current, in); err != nil {
		return nil, err
	}
	updated, err := uc.repo.Upsert(ctx, current)
	if err != nil {
		return nil, err
	}
	return uc.readResult(ctx, updated)
}

func applyGuardsUpdate(current *UsageGuards, in UpdateGuardsInput) error {
	if in.SetMonthlyBudget {
		if in.MonthlyBudgetUsdCents != nil && *in.MonthlyBudgetUsdCents <= 0 {
			return apierr.New(apierr.ValidationFailed, "monthly_budget_usd must be greater than 0")
		}
		current.MonthlyBudgetUsdCents = in.MonthlyBudgetUsdCents
	}
	if in.BillingWindow != "" &&
		in.BillingWindow != PlatformCalendarMonth &&
		in.BillingWindow != "utc_calendar_month" {
		return apierr.New(apierr.ValidationFailed, "unsupported billing_window")
	}
	if in.PremiumModelGuardEnabled != nil {
		current.PremiumModelGuardEnabled = *in.PremiumModelGuardEnabled
	}
	if in.SetPremiumModels {
		current.PremiumModels = in.PremiumModels
	}
	if in.BillingWindow != "" {
		// Accept the legacy literal during rolling client upgrades, but always
		// persist and return the platform calendar contract.
		current.BillingWindow = PlatformCalendarMonth
	}
	return nil
}
