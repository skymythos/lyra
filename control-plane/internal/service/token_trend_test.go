package service

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

func TestTokenTrendViewContractUsesEncodedKeyAndUTCDisjointBuckets(t *testing.T) {
	clientZone := time.FixedZone("UTC+8", 8*60*60)
	result := &biz.TokenTrendResult{
		Range: "1h", From: time.Unix(0, 0), To: time.Unix(3600, 0), Bucket: 10 * time.Second,
		SampledAt: time.Unix(3600, 0), DataStatus: biz.TokenTrendDataPartial, ModelID: "gpt-5.5",
		APIKey: &biz.TokenTrendAPIKey{ID: 12, Name: "old key", Status: biz.APIKeyDeleted},
		Tokens: biz.TokenTrendTokens{
			InputTokens: 1, CachedInputTokens: 2, CacheWrite5mTokens: 3,
			CacheWrite1hTokens: 4, OutputTokens: 5, ReasoningTokens: 6, TotalTokens: 21,
		},
		Observations: 2, Failures: 1,
		Points: []biz.TokenTrendPoint{{
			Ts:     time.Date(2026, 8, 15, 20, 0, 10, 0, clientZone),
			Tokens: biz.TokenTrendTokens{InputTokens: 1, TotalTokens: 1}, Observations: 1,
		}},
	}
	raw, err := json.Marshal(toTokenTrendView(result))
	if err != nil {
		t.Fatal(err)
	}
	var view map[string]any
	if err := json.Unmarshal(raw, &view); err != nil {
		t.Fatal(err)
	}
	if view["data_status"] != "partial" || view["bucket_seconds"] != float64(10) || view["model"] != "gpt-5.5" {
		t.Fatalf("view = %#v", view)
	}
	key := view["api_key"].(map[string]any)
	if key["id"] != idcodec.Encode(idcodec.PrefixAPIKey, 12) || key["name"] != "old key" || key["status"] != biz.APIKeyDeleted {
		t.Fatalf("api key = %#v", key)
	}
	totals := view["totals"].(map[string]any)
	if totals["total_tokens"] != float64(21) || totals["cached_input_tokens"] != float64(2) ||
		totals["observations"] != float64(2) || totals["failures"] != float64(1) {
		t.Fatalf("totals = %#v", totals)
	}
	point := view["points"].([]any)[0].(map[string]any)
	if point["ts"] != "2026-08-15T12:00:10Z" || point["total_tokens"] != float64(1) {
		t.Fatalf("point = %#v", point)
	}
}
