package data

import (
	"math"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/usageparser"
)

func TestWorkspaceSupplyCostUsesDisjointProviderBuckets(t *testing.T) {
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
			got := workspaceSupplyCost(one, one, half, biz.WorkspaceSupplySettleInput{InputTokens: int64(tc.InputTokens), OutputTokens: int64(tc.OutputTokens), CachedInputTokens: int64(tc.CachedTokens), ReasoningTokens: int64(tc.ReasoningTokens), CacheWrite5mTokens: int64(tc.CacheWrite5mTokens), CacheWrite1hTokens: int64(tc.CacheWrite1hTokens)})
			if got.String() != tt.want {
				t.Fatalf("cost=%s want=%s counts=%+v", got.String(), tt.want, tc)
			}
		})
	}
}

func TestWorkspaceSupplyFailedCacheWriteStillBills(t *testing.T) {
	in := biz.WorkspaceSupplySettleInput{Outcome: biz.SupplyOutcomeFailed, CacheWrite5mTokens: 100}
	if !workspaceSupplyHasBillableUsage(in) {
		t.Fatal("failed response cache write was treated as free")
	}
	one, _ := money.ParseDecimal("1")
	if got := workspaceSupplyCost(one, one, one, in).String(); got != "0.0001" {
		t.Fatalf("cost=%s", got)
	}
}

func TestWorkspaceSupplyCostDoesNotOverflowTokenBucketSums(t *testing.T) {
	one, _ := money.ParseDecimal("1")
	in := biz.WorkspaceSupplySettleInput{
		InputTokens: math.MaxInt64, CacheWrite5mTokens: math.MaxInt64, CacheWrite1hTokens: math.MaxInt64,
		OutputTokens: math.MaxInt64, ReasoningTokens: math.MaxInt64, CachedInputTokens: math.MaxInt64,
	}
	got := workspaceSupplyCost(one, one, one, in)
	if got.Sign() <= 0 {
		t.Fatalf("overflow produced non-positive cost: %s", got.String())
	}
	want := "55340232221128.654842"
	if got.String() != want {
		t.Fatalf("cost=%s want=%s", got.String(), want)
	}
}
