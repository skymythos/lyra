package service

import (
	"encoding/json"
	"testing"
)

func TestSpendLimitInputAcceptsExactDecimalStringsAndNull(t *testing.T) {
	value, err := spendLimitInput(json.RawMessage(`"12.34"`), "day_limit_usd")
	if err != nil || value == nil || *value != 1234 {
		t.Fatalf("value=%v err=%v", value, err)
	}
	unlimited, err := spendLimitInput(json.RawMessage(`null`), "day_limit_usd")
	if err != nil || unlimited != nil {
		t.Fatalf("unlimited=%v err=%v", unlimited, err)
	}
	if _, err := spendLimitInput(json.RawMessage(`"0.001"`), "day_limit_usd"); err == nil {
		t.Fatal("fractional cent was accepted")
	}
}

func TestMoneyDecimalFromCentsUsesStableStringShape(t *testing.T) {
	for cents, want := range map[int64]string{0: "0.00", 1: "0.01", 1234: "12.34"} {
		if got := moneyDecimalFromCents(cents); got != want {
			t.Fatalf("moneyDecimalFromCents(%d)=%q want=%q", cents, got, want)
		}
	}
}

func TestDecodeSpendBudgetUpdateRequiresEveryLimitField(t *testing.T) {
	raw := map[string]json.RawMessage{
		"workspace_id":  json.RawMessage(`"w_1"`),
		"member_id":     json.RawMessage(`"m_1"`),
		"day_limit_usd": json.RawMessage(`null`),
		"d7_limit_usd":  json.RawMessage(`"1.00"`),
	}
	if _, err := decodeSpendBudgetUpdate(raw); err == nil {
		t.Fatal("missing d30_limit_usd was accepted as unlimited")
	}
	raw["d30_limit_usd"] = json.RawMessage(`"2.00"`)
	if _, err := decodeSpendBudgetUpdate(raw); err != nil {
		t.Fatalf("complete request rejected: %v", err)
	}
}
