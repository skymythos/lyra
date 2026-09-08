package service

import (
	"encoding/json"
	"testing"
)

func TestParseUSDCentsPreservesExactIntegerCentContract(t *testing.T) {
	got, err := parseOptionalUSDCents(json.RawMessage(`10.01`), "limit_usd")
	if err != nil || got == nil || *got != 1001 {
		t.Fatalf("exact cents = %v, %v", got, err)
	}
	for _, raw := range []string{`10.005`, `-1`, `"10.01"`, `1e20`} {
		if _, err := parseOptionalUSDCents(json.RawMessage(raw), "limit_usd"); err == nil {
			t.Fatalf("parseOptionalUSDCents(%s) accepted", raw)
		}
	}
	if got, err := parseOptionalUSDCents(json.RawMessage(`null`), "limit_usd"); err != nil || got != nil {
		t.Fatalf("null = %v, %v", got, err)
	}
}

func TestParseRequiredUSDCentsRejectsFloatBoundaryValues(t *testing.T) {
	for _, raw := range []string{`null`, `"0.01"`, `0.001`, `-0.01`, `1e100`} {
		if _, err := parseRequiredUSDCents(json.RawMessage(raw), "amount_usd", false); err == nil {
			t.Fatalf("parseRequiredUSDCents(%s) accepted", raw)
		}
	}
	if got, err := parseRequiredUSDCents(json.RawMessage(`0`), "amount_usd", false); err != nil || got != 0 {
		t.Fatalf("zero = %d, %v", got, err)
	}
	if _, err := parseRequiredUSDCents(json.RawMessage(`0`), "amount_usd", true); err == nil {
		t.Fatal("positive amount accepted zero")
	}
}
