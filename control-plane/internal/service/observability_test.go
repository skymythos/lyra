package service

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

func TestObservabilityViewUsesRequestRPMRealConcurrencyAndNullableQuantiles(t *testing.T) {
	keyID, providerID := int64(12), int64(21)
	p50 := 1250.0
	view := toObservabilityView(&biz.ObservabilityResult{
		APIKeyID: &keyID, ProviderID: &providerID, ModelID: "supplier/model",
		From: time.Unix(100, 0), To: time.Unix(160, 0), Bucket: time.Minute,
		TokenStatus: biz.TokenTrendDataComplete, RuntimeStatus: biz.TokenTrendDataComplete,
		LatencyStatus: biz.TokenTrendDataComplete, CacheStatus: biz.TokenTrendDataComplete,
		Tokens:          biz.TokenTrendTokens{InputTokens: 60, CachedInputTokens: 40, OutputTokens: 20, TotalTokens: 120},
		CacheHitPercent: float64Ptr(40),
		Points: []biz.ObservabilityPoint{{
			Ts: time.Unix(160, 0), Tokens: biz.TokenTrendTokens{InputTokens: 60, CachedInputTokens: 40, OutputTokens: 20, TotalTokens: 120},
			Requests: 3, TokenObservations: 8, CacheHitPercent: float64Ptr(40), Concurrency: 5, P50MS: &p50,
		}},
		Providers: []biz.ObservabilityProvider{{
			ProviderID: 21, Requests: 10, SuccessfulRequests: 7, SuccessRatePercent: float64Ptr(70),
		}},
	})
	if view.Scope.APIKeyID != idcodec.Encode(idcodec.PrefixAPIKey, 12) || view.Scope.ProviderID != "21" || view.Scope.Model != "supplier/model" {
		t.Fatalf("scope = %#v", view.Scope)
	}
	if len(view.Runtime.Points) != 1 || view.Runtime.Points[0].RPM != 3 || view.Runtime.Points[0].TPM != 120 || view.Runtime.Points[0].Concurrency != 5 {
		t.Fatalf("runtime = %#v", view.Runtime)
	}
	if view.Cache.Points[0].SampledRequests != 8 || view.Cache.Points[0].AverageHitRatePercent == nil || *view.Cache.Points[0].AverageHitRatePercent != 40 {
		t.Fatalf("cache = %#v", view.Cache)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	latency := payload["latency"].(map[string]any)["points"].([]any)[0].(map[string]any)
	if latency["p50_ms"] != 1250.0 || latency["p95_ms"] != nil || latency["p99_ms"] != nil {
		t.Fatalf("latency JSON = %#v", latency)
	}
}

func TestParseObservabilityProviderIDRequiresCanonicalPositiveDecimal(t *testing.T) {
	if got, err := parseObservabilityProviderID(""); err != nil || got != nil {
		t.Fatalf("empty provider = %v, %v", got, err)
	}
	if got, err := parseObservabilityProviderID("21"); err != nil || got == nil || *got != 21 {
		t.Fatalf("provider = %v, %v", got, err)
	}
	for _, value := range []string{"0", "-1", "+1", "01", "provider"} {
		if _, err := parseObservabilityProviderID(value); err == nil {
			t.Fatalf("provider %q was accepted", value)
		}
	}
}

func float64Ptr(value float64) *float64 { return &value }
