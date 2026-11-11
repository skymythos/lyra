package service

import (
	"encoding/json"
	"testing"
)

func TestOptionalSupplyCacheWritePriceDistinguishesUnknownAndZero(t *testing.T) {
	missing, set, err := parseOptionalSupplyPrice(nil)
	if err != nil || set || missing != nil {
		t.Fatalf("missing price should preserve stored value: %v %v %v", missing, set, err)
	}
	unknown, set, err := parseOptionalSupplyPrice(json.RawMessage("null"))
	if err != nil || !set || unknown != nil {
		t.Fatalf("null should explicitly clear price: %v %v %v", unknown, set, err)
	}
	free, set, err := parseOptionalSupplyPrice(json.RawMessage(`"0"`))
	if err != nil || !set || free == nil || free.String() != "0" {
		t.Fatalf("zero should be an explicit free price: %v %v %v", free, set, err)
	}
	for _, raw := range []string{`"-1"`, `"no-price"`, `1`} {
		if _, _, err := parseOptionalSupplyPrice(json.RawMessage(raw)); err == nil {
			t.Fatalf("invalid cache-write price %s was accepted", raw)
		}
	}
}

func TestFlatCacheWriteContractWire(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		value string
		set   bool
		valid bool
	}{
		{"", "", false, true}, {`"flat_total_v1"`, "flat_total_v1", true, true}, {`""`, "", true, true},
		{`null`, "", true, false}, {`"auto"`, "", true, false},
	} {
		var raw json.RawMessage
		if tc.raw != "" {
			raw = json.RawMessage(tc.raw)
		}
		value, set, err := parseSupplyCacheWriteContract(raw)
		if (err == nil) != tc.valid || set != tc.set || value != tc.value {
			t.Fatalf("contract %q => %q %v %v", tc.raw, value, set, err)
		}
	}
	var models []supplyImportModelRequest
	if err := json.Unmarshal([]byte(`[{"model_slug":"flat","upstream_model":"m","input_price":"1","output_price":"2","cached_input_price":"0","max_input_tokens":100,"max_output_tokens":10,"cache_write_pricing_contract":"flat_total_v1","cache_write_flat_price":"0","employee_cache_write_flat_price":null}]`), &models); err != nil {
		t.Fatal(err)
	}
	entries, err := parseSupplyImportEntries(models)
	if err != nil || len(entries) != 1 {
		t.Fatalf("flat import: %+v %v", entries, err)
	}
	e := entries[0]
	if !e.CacheWritePricingContractSet || e.CacheWritePricingContract != "flat_total_v1" || !e.CacheWriteFlatPriceSet || e.CacheWriteFlatPrice == nil || e.CacheWriteFlatPrice.String() != "0" ||
		!e.EmployeeCacheWriteFlatPriceSet || e.EmployeeCacheWriteFlatPrice != nil {
		t.Fatalf("flat import wire lost semantics: %+v", e)
	}
}

func TestTTLCacheWriteImportWireKeepsZeroAndNull(t *testing.T) {
	var models []supplyImportModelRequest
	const payload = `[{"model_slug":"ttl","upstream_model":"m","input_price":"1","output_price":"2","cached_input_price":"0","max_input_tokens":100,"max_output_tokens":10,"cache_write_pricing_contract":"ttl_split_v1","cache_write_5m_price":"0","cache_write_1h_price":"3","employee_cache_write_5m_price":"0","employee_cache_write_1h_price":null}]`
	if err := json.Unmarshal([]byte(payload), &models); err != nil {
		t.Fatal(err)
	}
	entries, err := parseSupplyImportEntries(models)
	if err != nil || len(entries) != 1 {
		t.Fatalf("TTL import=%+v %v", entries, err)
	}
	e := entries[0]
	if e.CacheWritePricingContract != "ttl_split_v1" || e.CacheWrite5mPrice == nil || e.CacheWrite5mPrice.String() != "0" || !e.CacheWrite5mPriceSet ||
		e.CacheWrite1hPrice == nil || e.CacheWrite1hPrice.String() != "3" || e.CacheWrite30mPriceSet ||
		e.EmployeeCacheWrite5mPrice == nil || e.EmployeeCacheWrite5mPrice.String() != "0" || !e.EmployeeCacheWrite1hPriceSet || e.EmployeeCacheWrite1hPrice != nil {
		t.Fatalf("TTL import lost zero/null semantics: %+v", e)
	}
}
