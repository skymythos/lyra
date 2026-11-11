package data

import (
	"math"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/usageparser"
)

func TestSupplyCostUsesDisjointProviderBuckets(t *testing.T) {
	one, _ := money.ParseDecimal("1")
	half, _ := money.ParseDecimal("0.5")
	tests := []struct {
		name, family string
		usage        map[string]any
		want         string
	}{
		{name: "openai cached and reasoning", family: "openai", usage: map[string]any{"prompt_tokens": float64(1000), "completion_tokens": float64(150), "prompt_tokens_details": map[string]any{"cached_tokens": float64(200)}, "completion_tokens_details": map[string]any{"reasoning_tokens": float64(50)}}, want: "0.00105"},
		{name: "anthropic cache read and writes", family: "anthropic", usage: map[string]any{"input_tokens": float64(700), "output_tokens": float64(100), "cache_read_input_tokens": float64(200), "cache_creation_input_tokens": float64(100), "cache_creation": map[string]any{"ephemeral_5m_input_tokens": float64(60), "ephemeral_1h_input_tokens": float64(40)}}, want: "0.001"},
		{name: "gemini cached and thoughts", family: "gemini", usage: map[string]any{"promptTokenCount": float64(1000), "cachedContentTokenCount": float64(200), "candidatesTokenCount": float64(100), "thoughtsTokenCount": float64(50)}, want: "0.00105"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tc := usageparser.Parse(usageparser.Family(tt.family), tt.usage)
			if tc.PricingIssue != "" {
				t.Fatal(tc.PricingIssue)
			}
			got := supplyCost(one, one, half, biz.SupplySettleInput{InputTokens: int64(tc.InputTokens), OutputTokens: int64(tc.OutputTokens), CachedInputTokens: int64(tc.CachedTokens), ReasoningTokens: int64(tc.ReasoningTokens), CacheWrite5mTokens: int64(tc.CacheWrite5mTokens), CacheWrite1hTokens: int64(tc.CacheWrite1hTokens)})
			if got.String() != tt.want {
				t.Fatalf("cost=%s want=%s counts=%+v", got.String(), tt.want, tc)
			}
		})
	}
}

func TestSupplyFailedCacheWriteStillBills(t *testing.T) {
	in := biz.SupplySettleInput{Outcome: biz.SupplyOutcomeFailed, CacheWrite5mTokens: 100}
	if !supplyHasBillableUsage(in) {
		t.Fatal("failed response cache write was treated as free")
	}
	one, _ := money.ParseDecimal("1")
	if got := supplyCost(one, one, one, in).String(); got != "0.0001" {
		t.Fatalf("cost=%s", got)
	}
}

func TestDecisionsCacheWritePriceBoundAndExactCost(t *testing.T) {
	input, _ := money.ParseDecimal("1")
	output, _ := money.ParseDecimal("2")
	read, _ := money.ParseDecimal("0.5")
	write, _ := money.ParseDecimal("3")
	free, _ := money.ParseDecimal("0")
	if got := supplyDecisionsPriceHold(input, output, read, &write, 1000, 100).String(); got != "0.0032" {
		t.Fatalf("write price was omitted from hold: %s", got)
	}
	if got := supplyDecisionsPriceHold(input, output, read, &free, 1000, 100).String(); got != "0.0012" {
		t.Fatalf("zero write price did not remain free: %s", got)
	}
	usage := biz.SupplySettleInput{InputTokens: 700, CachedInputTokens: 200, CacheWriteTokens: 100, OutputTokens: 50}
	amount := supplyCost(input, output, read, usage).Add(supplyWriteCost(&write, usage.CacheWriteTokens))
	if amount.String() != "0.0012" {
		t.Fatalf("cache read/write/input must be disjoint: %s", amount)
	}
	if !supplyHasBillableUsage(biz.SupplySettleInput{Outcome: biz.SupplyOutcomeFailed, CacheWriteTokens: 1}) {
		t.Fatal("failed Decisions cache write was treated as free")
	}
}

func TestDecisionsHoldUsesTheHighestInputBucketPrice(t *testing.T) {
	for _, tc := range []struct {
		name, input, cached, write, want string
	}{
		{"write between cached and input", "1", "0.5", "0.75", "0.0012"},
		{"write between input and cached", "1", "3", "2", "0.0032"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ip, _ := money.ParseDecimal(tc.input)
			cp, _ := money.ParseDecimal(tc.cached)
			wp, _ := money.ParseDecimal(tc.write)
			op, _ := money.ParseDecimal("2")
			if got := supplyDecisionsPriceHold(ip, op, cp, &wp, 1000, 100).String(); got != tc.want {
				t.Fatalf("hold=%s want=%s", got, tc.want)
			}
		})
	}
}

func TestDecisionsNativeUsageRejectsUnpricedTTLOrLostWrite(t *testing.T) {
	for _, tc := range []struct {
		name, usage string
		count       int
		wantError   bool
	}{
		{"Decisions aggregate", `{"input_tokens_details":{"cache_write_tokens":100}}`, 100, false},
		{"lost normalized write", `{"input_tokens_details":{"cache_write_tokens":100}}`, 0, true},
		{"30m bucket", `{"input_tokens_details":{"cache_write_tokens":100,"cache_write_tokens_details":{"ttl_30m_tokens":100,"ttl_12h_tokens":0}}}`, 100, false},
		{"12h bucket", `{"input_tokens_details":{"cache_write_tokens":100,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":100}}}`, 100, true},
		{"unknown bucket", `{"input_tokens_details":{"cache_write_tokens":100,"cache_write_tokens_details":{"ttl_future_tokens":100}}}`, 100, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateNativeDecisionsWriteUsage([]byte(tc.usage), tc.count)
			if (err != nil) != tc.wantError {
				t.Fatalf("err=%v wantError=%v", err, tc.wantError)
			}
		})
	}
}

func TestSupplyCostDoesNotOverflowTokenBucketSums(t *testing.T) {
	one, _ := money.ParseDecimal("1")
	in := biz.SupplySettleInput{
		InputTokens: math.MaxInt64, CacheWrite5mTokens: math.MaxInt64, CacheWrite1hTokens: math.MaxInt64,
		OutputTokens: math.MaxInt64, ReasoningTokens: math.MaxInt64, CachedInputTokens: math.MaxInt64,
	}
	got := supplyCost(one, one, one, in)
	if got.Sign() <= 0 {
		t.Fatalf("overflow produced non-positive cost: %s", got.String())
	}
	want := "55340232221128.654842"
	if got.String() != want {
		t.Fatalf("cost=%s want=%s", got.String(), want)
	}
}
