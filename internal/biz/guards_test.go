package biz

import (
	"context"
	"errors"
	"testing"
)

func TestApplyGuardsUpdateCanClearMonthlyBudgetWithoutChangingOtherFields(t *testing.T) {
	budget := int64(5000)
	current := &UsageGuards{
		WorkspaceID:              42,
		MonthlyBudgetUsdCents:    &budget,
		PremiumModelGuardEnabled: true,
		PremiumModels:            []string{"model-a"},
		BillingWindow:            WorkspaceCalendarMonth,
	}

	if err := applyGuardsUpdate(current, UpdateGuardsInput{
		SetMonthlyBudget: true,
	}); err != nil {
		t.Fatal(err)
	}

	if current.MonthlyBudgetUsdCents != nil {
		t.Fatalf("budget was not cleared: %+v", current)
	}
	if !current.PremiumModelGuardEnabled || len(current.PremiumModels) != 1 ||
		current.PremiumModels[0] != "model-a" {
		t.Fatalf("unrelated guard fields changed: %+v", current)
	}
}

func TestApplyGuardsUpdateSettingBudgetAutomaticallyEnablesFixedStages(t *testing.T) {
	budget := int64(5000)
	current := &UsageGuards{BillingWindow: WorkspaceCalendarMonth}
	if err := applyGuardsUpdate(current, UpdateGuardsInput{
		SetMonthlyBudget:      true,
		MonthlyBudgetUsdCents: &budget,
	}); err != nil {
		t.Fatal(err)
	}
	if current.MonthlyBudgetUsdCents == nil || *current.MonthlyBudgetUsdCents != budget {
		t.Fatalf("monthly budget = %+v", current.MonthlyBudgetUsdCents)
	}
}

func TestApplyGuardsUpdateLeavesBudgetAloneWhenOmitted(t *testing.T) {
	budget := int64(5000)
	current := &UsageGuards{MonthlyBudgetUsdCents: &budget, BillingWindow: WorkspaceCalendarMonth}

	if err := applyGuardsUpdate(current, UpdateGuardsInput{}); err != nil {
		t.Fatal(err)
	}
	if current.MonthlyBudgetUsdCents == nil || *current.MonthlyBudgetUsdCents != budget {
		t.Fatalf("budget changed: %+v", current)
	}
}

func TestGuardsReadFailsClosedWhenCurrentMonthSpendIsUnavailable(t *testing.T) {
	wantErr := errors.New("usage store unavailable")
	uc := &GuardsUsecase{billing: &BillingUsecase{
		repo: &fakeBillingRepo{currentMonthSpendErr: wantErr},
	}}
	result, err := uc.readResult(context.Background(), 42, &UsageGuards{})
	if !errors.Is(err, wantErr) || result != nil {
		t.Fatalf("result, error = %+v, %v; want nil, %v", result, err, wantErr)
	}
}

func TestApplyGuardsUpdateNormalizesLegacyUTCBillingWindow(t *testing.T) {
	current := &UsageGuards{BillingWindow: WorkspaceCalendarMonth}
	if err := applyGuardsUpdate(current, UpdateGuardsInput{BillingWindow: "utc_calendar_month"}); err != nil {
		t.Fatal(err)
	}
	if current.BillingWindow != WorkspaceCalendarMonth {
		t.Fatalf("billing window = %q", current.BillingWindow)
	}
}
