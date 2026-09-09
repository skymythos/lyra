package service

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestAPIKeyViewUsesExactFixedBudgetSpend(t *testing.T) {
	view := toAPIKeyView(&biz.APIKey{ID: 1, DaySpendUsdCents: 1, D7SpendUsdCents: 1, D30SpendUsdCents: 1, DaySpendUSD: "0.000242", D7SpendUSD: "0.000001", D30SpendUSD: "0.000000001"})
	if view.DaySpendUsd != 0.000242 || view.D7SpendUsd != 0.000001 || view.D30SpendUsd != 0.000000001 {
		t.Fatalf("exact fixed spend was rounded to cents: %+v", view)
	}
}
