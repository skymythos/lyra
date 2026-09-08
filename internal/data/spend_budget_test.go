package data

import (
	"testing"
	"time"
)

func TestFixedBudgetPeriodUsesUTCAnchorInsteadOfRollingWindow(t *testing.T) {
	anchor := time.Date(2026, 9, 8, 12, 30, 0, 0, time.FixedZone("offset", 8*60*60))
	now := anchor.UTC().Add(15*24*time.Hour + 3*time.Hour)
	start, end, err := fixedBudgetPeriod(anchor, now, 7)
	if err != nil {
		t.Fatal(err)
	}
	wantStart := anchor.UTC().Add(14 * 24 * time.Hour)
	if !start.Equal(wantStart) || !end.Equal(wantStart.Add(7*24*time.Hour)) {
		t.Fatalf("period=(%s,%s), want anchor-derived (%s,%s)", start, end, wantStart, wantStart.Add(7*24*time.Hour))
	}
}

func TestBudgetPeriodViewCountsReservationsAgainstRemaining(t *testing.T) {
	anchor := time.Date(2026, 9, 8, 0, 0, 0, 0, time.UTC)
	limit := int64(100)
	view, err := budgetPeriodView(1, &limit, anchor, anchor.Add(time.Hour), &spendBudgetBucket{SpentAmount: "0.25", ReservedAmount: "0.5"})
	if err != nil {
		t.Fatal(err)
	}
	if view.RemainingUSD == nil || *view.RemainingUSD != "0.25" {
		t.Fatalf("remaining=%v, want 0.25", view.RemainingUSD)
	}
}
