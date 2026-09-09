package biz

import (
	"context"
	"io"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type creditLimitBillingRepo struct {
	BillingRepo
	wallet *Wallet
	change *CreditLimitChange
	set    string
	reason string
	avg    int64
}

type creditLimitWorkspaceRepo struct {
	WorkspaceRepo
	workspace *Workspace
	access    *WorkspaceAccess
}

func (r *creditLimitWorkspaceRepo) Get(context.Context, int64) (*Workspace, error) {
	return r.workspace, nil
}

func (r *creditLimitWorkspaceRepo) MemberAccess(context.Context, int64, int64) (*WorkspaceAccess, error) {
	return r.access, nil
}

func (r *creditLimitBillingRepo) GetWallet(context.Context, int64) (*Wallet, error) {
	return r.wallet, nil
}

func (r *creditLimitBillingRepo) SetCreditLimit(_ context.Context, _ int64, exact, reason string) (*CreditLimitChange, error) {
	r.set, r.reason = exact, reason
	return r.change, nil
}

func (r *creditLimitBillingRepo) AvgDailySpendUsdCents(context.Context, int64, int) (int64, error) {
	return r.avg, nil
}

func TestBalanceDerivesSoftCreditFieldsExactly(t *testing.T) {
	wsRepo := &creditLimitWorkspaceRepo{
		workspace: &Workspace{ID: 42, Type: WorkspaceTypeEnterprise},
		access:    &WorkspaceAccess{Role: RoleManager},
	}
	ws := NewWorkspaceUsecase(wsRepo, nil, nil, nil, nil, log.NewStdLogger(io.Discard))
	repo := &creditLimitBillingRepo{wallet: &Wallet{
		WorkspaceID: 42, BalanceUSD: "-12.125", CreditLimitUSD: "100.25",
	}, avg: 1000}
	uc := NewBillingUsecase(repo, ws, nil, nil, log.NewStdLogger(io.Discard))

	wallet, daysLeft, err := uc.Balance(context.Background(), 7, 42)
	if err != nil {
		t.Fatal(err)
	}
	if wallet.CreditUsedUSD != "12.125" || wallet.AvailableUSD != "88.125" {
		t.Fatalf("credit projection = used %q available %q", wallet.CreditUsedUSD, wallet.AvailableUSD)
	}
	if daysLeft == nil || *daysLeft != 8 {
		t.Fatalf("estimated days = %v, want 8 from total available credit", daysLeft)
	}
}

func TestSetCreditLimitRejectsPersonalAndInvalidValues(t *testing.T) {
	for _, tc := range []struct {
		name   string
		ws     *Workspace
		exact  string
		reason string
	}{
		{name: "personal", ws: &Workspace{ID: 42, Type: WorkspaceTypePersonal}, exact: "10", reason: "approved"},
		{name: "negative", ws: &Workspace{ID: 42, Type: WorkspaceTypeEnterprise}, exact: "-0.01", reason: "approved"},
		{name: "scale overflow", ws: &Workspace{ID: 42, Type: WorkspaceTypeEnterprise}, exact: "0.1234567890123456789", reason: "approved"},
		{name: "precision overflow", ws: &Workspace{ID: 42, Type: WorkspaceTypeEnterprise}, exact: "100000000000000000000", reason: "approved"},
		{name: "empty reason", ws: &Workspace{ID: 42, Type: WorkspaceTypeEnterprise}, exact: "10", reason: " "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wsRepo := &creditLimitWorkspaceRepo{workspace: tc.ws}
			ws := NewWorkspaceUsecase(wsRepo, nil, nil, nil, nil, log.NewStdLogger(io.Discard))
			repo := &creditLimitBillingRepo{}
			uc := NewBillingUsecase(repo, ws, nil, nil, log.NewStdLogger(io.Discard))

			_, err := uc.SetCreditLimit(context.Background(), 42, tc.exact, tc.reason)
			if apierr.From(err).Code != apierr.ValidationFailed {
				t.Fatalf("error = %v, want validation_failed", err)
			}
			if repo.set != "" {
				t.Fatalf("repo called with %q", repo.set)
			}
		})
	}
}

func TestSetCreditLimitCanonicalizesExactValue(t *testing.T) {
	wsRepo := &creditLimitWorkspaceRepo{workspace: &Workspace{ID: 42, Type: WorkspaceTypeEnterprise}}
	ws := NewWorkspaceUsecase(wsRepo, nil, nil, nil, nil, log.NewStdLogger(io.Discard))
	repo := &creditLimitBillingRepo{change: &CreditLimitChange{
		WorkspaceID: 42, BeforeUSD: "0", AfterUSD: "10.5",
		Wallet: &Wallet{WorkspaceID: 42, BalanceUSD: "0", CreditLimitUSD: "10.5"},
	}}
	uc := NewBillingUsecase(repo, ws, nil, nil, log.NewStdLogger(io.Discard))

	change, err := uc.SetCreditLimit(context.Background(), 42, "10.500", " approved ")
	if err != nil {
		t.Fatal(err)
	}
	if repo.set != "10.5" || repo.reason != "approved" {
		t.Fatalf("repo input = %q, %q", repo.set, repo.reason)
	}
	if change.AfterUSD != "10.5" {
		t.Fatalf("after = %q", change.AfterUSD)
	}
}
