package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// UsageGuards is the biz view of the usage_guards row (§7.5).
type UsageGuards struct {
	WorkspaceID              int64
	MonthlyBudgetUsdCents    *int64
	PremiumModelGuardEnabled bool
	PremiumModels            []string
	BillingWindow            string
}

const WorkspaceCalendarMonth = "workspace_calendar_month"

// GuardsRepo persists usage_guards (§7.5 / §7.6).
type GuardsRepo interface {
	Get(ctx context.Context, workspaceID int64) (*UsageGuards, error)
	Upsert(ctx context.Context, g *UsageGuards) (*UsageGuards, error)
}

// GuardsUsecase serves the usage-guards surface.
type GuardsUsecase struct {
	repo    GuardsRepo
	billing *BillingUsecase
	ws      *WorkspaceUsecase
	log     *log.Helper
}

// NewGuardsUsecase constructs the usecase.
func NewGuardsUsecase(repo GuardsRepo, billing *BillingUsecase, ws *WorkspaceUsecase, logger log.Logger) *GuardsUsecase {
	return &GuardsUsecase{repo: repo, billing: billing, ws: ws, log: log.NewHelper(logger)}
}

// GuardsReadResult is the aggregated §7.5 payload: guard config + this month's
// spend + estimated days to budget exhaustion.
type GuardsReadResult struct {
	Guards                       *UsageGuards
	MonthSpendUsdCents           int64
	EstimatedDaysToBudgetExhaust *int
}

// Get returns the guards + current Workspace-local calendar-month spend (§7.5).
func (uc *GuardsUsecase) Get(ctx context.Context, userID, workspaceID int64) (*GuardsReadResult, error) {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	g, err := uc.repo.Get(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if g == nil {
		g = &UsageGuards{WorkspaceID: workspaceID, BillingWindow: WorkspaceCalendarMonth}
	}
	return uc.readResult(ctx, workspaceID, g)
}

func (uc *GuardsUsecase) readResult(ctx context.Context, workspaceID int64, g *UsageGuards) (*GuardsReadResult, error) {
	res := &GuardsReadResult{Guards: g}
	spend, err := uc.billing.repo.CurrentMonthSpendUsdCents(ctx, workspaceID, time.Now())
	if err != nil {
		return nil, err
	}
	res.MonthSpendUsdCents = spend
	// Estimate days-to-exhaustion: (budget - month_spend) / avg_daily.
	if g.MonthlyBudgetUsdCents != nil && *g.MonthlyBudgetUsdCents > 0 {
		remaining := *g.MonthlyBudgetUsdCents - res.MonthSpendUsdCents
		if remaining <= 0 {
			d := 0
			res.EstimatedDaysToBudgetExhaust = &d
		} else if avg, avgErr := uc.billing.repo.AvgDailySpendUsdCents(ctx, workspaceID, 7); avgErr == nil && avg > 0 {
			d := int(remaining / avg)
			res.EstimatedDaysToBudgetExhaust = &d
		}
	}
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
func (uc *GuardsUsecase) Update(ctx context.Context, userID, workspaceID int64, in UpdateGuardsInput) (*GuardsReadResult, error) {
	role, err := uc.ws.AssertMember(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	// Workspace owners, admins, and managers can manage budget monitoring.
	if role != RoleOwner && role != RoleAdmin && role != RoleManager {
		return nil, apierr.New(apierr.PermissionDenied, "requires owner, admin, or manager")
	}
	current, err := uc.repo.Get(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if current == nil {
		current = &UsageGuards{WorkspaceID: workspaceID, BillingWindow: WorkspaceCalendarMonth}
	}
	if err := applyGuardsUpdate(current, in); err != nil {
		return nil, err
	}
	updated, err := uc.repo.Upsert(ctx, current)
	if err != nil {
		return nil, err
	}
	return uc.readResult(ctx, workspaceID, updated)
}

func applyGuardsUpdate(current *UsageGuards, in UpdateGuardsInput) error {
	if in.SetMonthlyBudget {
		if in.MonthlyBudgetUsdCents != nil && *in.MonthlyBudgetUsdCents <= 0 {
			return apierr.New(apierr.ValidationFailed, "monthly_budget_usd must be greater than 0")
		}
		current.MonthlyBudgetUsdCents = in.MonthlyBudgetUsdCents
	}
	if in.BillingWindow != "" &&
		in.BillingWindow != WorkspaceCalendarMonth &&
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
		// persist and return the Workspace-owned calendar contract.
		current.BillingWindow = WorkspaceCalendarMonth
	}
	return nil
}
