package service

import (
	"encoding/json"
	"testing"
)

func TestAPIKeySpendLimitsAcceptExactUSDStrings(t *testing.T) {
	limits, err := keyLimitsFromJSON(map[string]json.RawMessage{
		"day_limit_usd": json.RawMessage(`"1.23"`),
		"d7_limit_usd":  json.RawMessage(`7.89`),
		"d30_limit_usd": json.RawMessage(`null`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if *limits.DayLimitUsdCents != 123 || *limits.D7LimitUsdCents != 789 || limits.D30LimitUsdCents != nil || !limits.SetD30 {
		t.Fatal("USD allocation input lost value or presence")
	}
}
