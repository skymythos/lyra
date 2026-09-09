package service

import (
	"encoding/json"
	"testing"
)

func TestDiscountSetRequestDistinguishesOmittedFromExplicitZero(t *testing.T) {
	var omitted discountSetRequest
	if err := json.Unmarshal([]byte(`{"workspace_id":"ws_1","target_type":"all","target_key":"*"}`), &omitted); err != nil {
		t.Fatal(err)
	}
	if omitted.DiscountOffPercent != nil {
		t.Fatal("omitted discount must remain nil")
	}

	var explicitZero discountSetRequest
	if err := json.Unmarshal([]byte(`{"workspace_id":"ws_1","target_type":"all","target_key":"*","discount_off_percent":0}`), &explicitZero); err != nil {
		t.Fatal(err)
	}
	if explicitZero.DiscountOffPercent == nil || explicitZero.DiscountOffPercent.String() != "0" {
		t.Fatalf("explicit zero = %#v", explicitZero.DiscountOffPercent)
	}
}
