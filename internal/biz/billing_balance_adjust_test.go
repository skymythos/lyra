package biz

import (
	"context"
	"io"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type balanceAdjustBillingRepo struct {
	BillingRepo
	change *BalanceChange
	delta  string
	reason string
}

var _ BalanceAdminRepo = (*balanceAdjustBillingRepo)(nil)

func (r *balanceAdjustBillingRepo) AdjustBalance(_ context.Context, _ int64, delta, reason string) (*BalanceChange, error) {
	r.delta, r.reason = delta, reason
	return r.change, nil
}

func TestAdjustBalanceCanonicalizesExactDelta(t *testing.T) {
	repo := &balanceAdjustBillingRepo{change: &BalanceChange{
		WorkspaceID: 42,
		BeforeUSD:   "10",
		AfterUSD:    "11.25",
		Wallet:      &Wallet{WorkspaceID: 42, BalanceUSD: "11.25", CreditLimitUSD: "0", Currency: "USD"},
	}}
	uc := NewBillingUsecase(repo, nil, nil, nil, log.NewStdLogger(io.Discard))

	change, err := uc.AdjustBalance(context.Background(), 42, "1.2500", " correction ")
	if err != nil {
		t.Fatal(err)
	}
	if repo.delta != "1.25" || repo.reason != "correction" {
		t.Fatalf("repo input = %q, %q", repo.delta, repo.reason)
	}
	if change.AfterUSD != "11.25" || change.Wallet.AvailableUSD != "11.25" {
		t.Fatalf("change = %+v wallet=%+v", change, change.Wallet)
	}
}

func TestAdjustBalanceRejectsInvalidDeltaBeforeRepositoryCall(t *testing.T) {
	for _, raw := range []string{"0", "0.000", "not-a-number", "0.1234567890123456789", "100000000000000000000"} {
		t.Run(raw, func(t *testing.T) {
			repo := &balanceAdjustBillingRepo{}
			uc := NewBillingUsecase(repo, nil, nil, nil, log.NewStdLogger(io.Discard))

			_, err := uc.AdjustBalance(context.Background(), 42, raw, "correction")
			if apierr.From(err).Code != apierr.ValidationFailed {
				t.Fatalf("error = %v, want validation_failed", err)
			}
			if repo.delta != "" {
				t.Fatalf("repo called with %q", repo.delta)
			}
		})
	}
}
