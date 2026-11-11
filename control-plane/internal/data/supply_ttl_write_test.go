package data

import (
	"encoding/json"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

func ttlPrice(t *testing.T, raw string) *money.Decimal {
	t.Helper()
	value, err := money.ParseDecimal(raw)
	if err != nil {
		t.Fatal(err)
	}
	return &value
}

func ttlReservation(t *testing.T, upstream string) SupplyReservation {
	t.Helper()
	row := SupplyReservation{ContractVersion: 2, CacheWritePricingContract: "ttl_split_v1", UpstreamProtocol: &upstream, MaxInputTokens: 1000}
	if upstream == "anthropic_messages" {
		row.CacheWrite5mPrice, row.CacheWrite1hPrice = ttlPrice(t, "2"), ttlPrice(t, "3")
		row.EmployeeCacheWrite5mPrice, row.EmployeeCacheWrite1hPrice = ttlPrice(t, "4"), ttlPrice(t, "5")
	} else {
		row.CacheWrite30mPrice, row.CacheWrite12hPrice = ttlPrice(t, "2"), ttlPrice(t, "3")
		row.EmployeeCacheWrite30mPrice, row.EmployeeCacheWrite12hPrice = ttlPrice(t, "4"), ttlPrice(t, "5")
	}
	return row
}

func TestTTLNativeUsageRequiresExactBuckets(t *testing.T) {
	cases := []struct {
		name, upstream, raw  string
		total, first, second int64
		valid                bool
	}{
		{"Messages buckets", "anthropic_messages", `{"cache_creation_input_tokens":10,"cache_creation":{"ephemeral_5m_input_tokens":7,"ephemeral_1h_input_tokens":3}}`, 0, 7, 3, true},
		{"Messages zero", "anthropic_messages", `{}`, 0, 0, 0, true},
		{"Messages nullable zero detail", "anthropic_messages", `{"cache_creation_input_tokens":0,"cache_creation":null}`, 0, 0, 0, true},
		{"Messages missing bucket", "anthropic_messages", `{"cache_creation_input_tokens":10,"cache_creation":{"ephemeral_5m_input_tokens":10}}`, 0, 10, 0, false},
		{"Messages null bucket", "anthropic_messages", `{"cache_creation_input_tokens":10,"cache_creation":{"ephemeral_5m_input_tokens":10,"ephemeral_1h_input_tokens":null}}`, 0, 10, 0, false},
		{"Messages unknown bucket", "anthropic_messages", `{"cache_creation_input_tokens":10,"cache_creation":{"ephemeral_5m_input_tokens":10,"ephemeral_1h_input_tokens":0,"ephemeral_2h_input_tokens":0}}`, 0, 10, 0, false},
		{"Messages legacy alias", "anthropic_messages", `{"cache_creation_input_tokens":10,"cache_creation_input_1h_tokens":3,"cache_creation":{"ephemeral_5m_input_tokens":7,"ephemeral_1h_input_tokens":3}}`, 0, 7, 3, false},
		{"Responses buckets", "openai_responses", `{"input_tokens_details":{"cache_write_tokens":10,"cache_write_tokens_details":{"ttl_30m_tokens":7,"ttl_12h_tokens":3}}}`, 10, 7, 3, true},
		{"Responses zero", "openai_responses", `{}`, 0, 0, 0, true},
		{"Responses nullable zero detail", "openai_responses", `{"input_tokens_details":{"cache_write_tokens":0,"cache_write_tokens_details":null}}`, 0, 0, 0, true},
		{"Responses nullable input detail", "openai_responses", `{"input_tokens_details":null}`, 0, 0, 0, true},
		{"Responses mismatched sum", "openai_responses", `{"input_tokens_details":{"cache_write_tokens":10,"cache_write_tokens_details":{"ttl_30m_tokens":8,"ttl_12h_tokens":3}}}`, 10, 8, 3, false},
		{"Responses missing bucket", "openai_responses", `{"input_tokens_details":{"cache_write_tokens":10,"cache_write_tokens_details":{"ttl_30m_tokens":10}}}`, 10, 10, 0, false},
		{"Responses null total", "openai_responses", `{"input_tokens_details":{"cache_write_tokens":null}}`, 0, 0, 0, false},
		{"Responses unknown bucket", "openai_responses", `{"input_tokens_details":{"cache_write_tokens":10,"cache_write_tokens_details":{"ttl_30m_tokens":10,"ttl_12h_tokens":0,"ttl_1d_tokens":0}}}`, 10, 10, 0, false},
		{"Responses ambiguous alias", "openai_responses", `{"prompt_tokens_details":{"cache_write_tokens":1},"input_tokens_details":{"cache_write_tokens":10,"cache_write_tokens_details":{"ttl_30m_tokens":7,"ttl_12h_tokens":3}}}`, 10, 7, 3, false},
		{"Responses ambiguous output alias", "openai_responses", `{"input_tokens":1000,"output_tokens":50,"completion_tokens":1,"input_tokens_details":{"cache_write_tokens":10,"cache_write_tokens_details":{"ttl_30m_tokens":7,"ttl_12h_tokens":3}}}`, 10, 7, 3, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := ttlReservation(t, tc.upstream)
			in := biz.SupplySettleInput{ProviderUsage: json.RawMessage(tc.raw)}
			if tc.upstream == "anthropic_messages" {
				in.CacheWrite5mTokens, in.CacheWrite1hTokens = tc.first, tc.second
			} else {
				in.CacheWriteTokens, in.CacheWrite30mTokens, in.CacheWrite12hTokens = tc.total, tc.first, tc.second
			}
			if valid := validateNativeTTLWriteUsage(&row, in) == nil; valid != tc.valid {
				t.Fatalf("valid=%v want %v", valid, tc.valid)
			}
		})
	}
}

func TestTTLHoldAndInputBound(t *testing.T) {
	input, output, cached := *ttlPrice(t, "1"), *ttlPrice(t, "0"), *ttlPrice(t, "0.5")
	if got := supplyTTLPriceHold(input, output, cached, ttlPrice(t, "0"), ttlPrice(t, "3"), 1000, 0).String(); got != "0.003" {
		t.Fatalf("hold=%s", got)
	}
	row := ttlReservation(t, "anthropic_messages")
	if !ttlInputUsageExceedsBound(&row, biz.SupplySettleInput{InputTokens: 500, CachedInputTokens: 300, CacheWrite5mTokens: 201}) {
		t.Fatal("input token overrun must hold")
	}
	if ttlInputUsageExceedsBound(&row, biz.SupplySettleInput{InputTokens: 500, CachedInputTokens: 300, CacheWrite5mTokens: 200}) {
		t.Fatal("exact ceiling is allowed")
	}
}
