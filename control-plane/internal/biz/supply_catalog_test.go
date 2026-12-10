package biz

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSupplyCatalogPreservesContractAndUnknownPricing(t *testing.T) {
	raw := []byte(`{"object":"list","data":[{"id":"model-a","capabilities":{"chat_completions":true,"anthropic_messages":true},"context_window":200000,"pricing_headline":{"input_usd_per_1m":0.123456789123456789,"output_usd_per_1m":"3","cached_input_usd_per_1m":null},"price_items":[{"id":"tiered","price":"4"}]},{"id":"model-b","capabilities":{"responses":true},"pricing_headline":{"input_usd_per_1m":"0.5"},"time_range_prices":[{"start":"00:00"}]}]}`)
	models, err := ParseSupplyCatalog(raw, []string{"openai_chat_completions", "openai_responses"})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || len(models[0].Protocols) != 1 || models[0].Protocols[0] != "openai_chat_completions" {
		t.Fatalf("protocol projection: %+v", models)
	}
	if models[0].InputPrice == nil || *models[0].InputPrice != "0.123456789123456789" || models[0].CachedInputPrice != nil {
		t.Fatalf("exact/unknown price: %+v", models[0])
	}
	if models[1].InputPrice == nil || *models[1].InputPrice != "0.5" || !strings.Contains(string(models[1].RawPricing), "00:00") {
		t.Fatalf("time-dependent pricing headline must still project max price: %+v", models[1])
	}
}
func TestSupplyCatalogRejectsInvalidAndDoesNotInventProtocols(t *testing.T) {
	for _, raw := range []string{`{}`, `{"object":"list"}`, `{"object":"list","data":[{"id":"a"},{"id":"a"}]}`} {
		if _, err := ParseSupplyCatalog([]byte(raw), SupplyProtocols); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	models, err := ParseSupplyCatalog([]byte(`{"object":"list","data":[{"id":"a","api_protocols":["openai_chat_completions"]}]}`), SupplyProtocols)
	if err != nil || len(models[0].Protocols) != 0 {
		t.Fatalf("internal field must not grant a protocol: %+v %v", models, err)
	}
}

func TestDeriveOfferProtocolsFollowsProviderBaseURLs(t *testing.T) {
	tests := []struct {
		name     string
		baseURLs map[string]string
		upstream string
		want     []string
	}{
		{"openai family", map[string]string{"openai": "https://x"}, "gpt-5", []string{"openai_chat_completions", "openai_responses", "openai_embeddings"}},
		{"anthropic family", map[string]string{"anthropic": "https://x"}, "claude-opus", []string{"anthropic_messages"}},
		{"gemini family", map[string]string{"gemini": "https://x"}, "gemini-2.5-pro", []string{"gemini_generate_content"}},
		{"all families", map[string]string{"openai": "https://x", "anthropic": "https://y", "gemini": "https://z"}, "gpt-5", []string{"openai_chat_completions", "openai_responses", "openai_embeddings", "anthropic_messages", "gemini_generate_content"}},
		{"no base urls", map[string]string{}, "gpt-5", []string{}},
		{"blank urls count as unconfigured", map[string]string{"openai": "  "}, "gpt-5", []string{}},
		{"embedding narrows to embeddings protocol", map[string]string{"openai": "https://x"}, "text-embedding-3-large", []string{"openai_embeddings"}},
		{"embedding match is case-insensitive", map[string]string{"openai": "https://x"}, "BGE-Embedding-V2", []string{"openai_embeddings"}},
		{"embedding without openai keeps the full set", map[string]string{"anthropic": "https://x"}, "text-embedding-3", []string{"anthropic_messages"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := DeriveOfferProtocols(tc.baseURLs, tc.upstream)
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("DeriveOfferProtocols(%v, %q) = %v, want %v", tc.baseURLs, tc.upstream, got, tc.want)
			}
		})
	}
}

func TestSupplyCatalogNarrowsEmbeddingModels(t *testing.T) {
	raw := []byte(`{"object":"list","data":[{"id":"text-embedding-3-small","capabilities":{"chat_completions":true,"embeddings":true}},{"id":"gpt-4o","capabilities":{"chat_completions":true,"embeddings":true}}]}`)
	models, err := ParseSupplyCatalog(raw, []string{"openai_chat_completions", "openai_embeddings"})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 {
		t.Fatalf("models=%+v", models)
	}
	if len(models[0].Protocols) != 1 || models[0].Protocols[0] != "openai_embeddings" {
		t.Fatalf("embedding protocols=%v", models[0].Protocols)
	}
	if strings.Join(models[1].Protocols, ",") != "openai_chat_completions,openai_embeddings" {
		t.Fatalf("chat protocols=%v", models[1].Protocols)
	}
}

func TestSupplyOpenAICatalogBaseAppendsV1OnlyWithoutVersionSegment(t *testing.T) {
	tests := []struct {
		base string
		want string
	}{
		{"https://api.openai.com", "https://api.openai.com/v1"},
		{"https://api.openai.com/", "https://api.openai.com/v1"},
		{"https://api.openai.com/v1", "https://api.openai.com/v1"},
		{"https://kimi.example.com/coding/v1", "https://kimi.example.com/coding/v1"},
		{"https://open.bigmodel.cn/api/paas/v4", "https://open.bigmodel.cn/api/paas/v4"},
		{"https://open.bigmodel.cn/api/paas/v4/", "https://open.bigmodel.cn/api/paas/v4"},
		{"https://generativelanguage.googleapis.com/v1beta", "https://generativelanguage.googleapis.com/v1beta"},
		{"https://api.deepseek.com", "https://api.deepseek.com/v1"},
	}
	for _, tc := range tests {
		if got := supplyOpenAICatalogBase(tc.base); got != tc.want {
			t.Fatalf("supplyOpenAICatalogBase(%q) = %q, want %q", tc.base, got, tc.want)
		}
	}
}

func TestParseAnthropicModelCatalog(t *testing.T) {
	raw := []byte(`{"data":[{"type":"model","id":"glm-5","display_name":"GLM 5","created_at":"2026-01-01T00:00:00Z"},{"type":"model","id":"glm-5-turbo","display_name":""}],"first_id":"glm-5","last_id":"glm-5-turbo","has_more":false}`)
	models, err := parseAnthropicModelCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "glm-5" || models[0].Name != "GLM 5" || models[1].Name != "glm-5-turbo" {
		t.Fatalf("anthropic projection: %+v", models)
	}
	for _, model := range models {
		if len(model.Protocols) != 1 || model.Protocols[0] != "anthropic_messages" {
			t.Fatalf("anthropic catalog must bind anthropic_messages: %+v", model)
		}
	}
	for _, bad := range []string{`{}`, `{"data":null}`, `{"data":[{"id":"a"},{"id":"a"}]}`, `{"data":[{"id":""}]}`} {
		if _, err := parseAnthropicModelCatalog([]byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestParseGeminiModelCatalog(t *testing.T) {
	raw := []byte(`{"models":[{"name":"models/gemini-2.5-flash","displayName":"Gemini 2.5 Flash"},{"name":"models/gemini-2.5-pro","displayName":""}],"nextPageToken":"abc"}`)
	models, err := parseGeminiModelCatalog(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "gemini-2.5-flash" || models[0].Name != "Gemini 2.5 Flash" || models[1].Name != "gemini-2.5-pro" {
		t.Fatalf("gemini projection: %+v", models)
	}
	for _, model := range models {
		if len(model.Protocols) != 1 || model.Protocols[0] != "gemini_generate_content" {
			t.Fatalf("gemini catalog must bind gemini_generate_content: %+v", model)
		}
	}
	for _, bad := range []string{`{}`, `{"models":null}`, `{"models":[{"name":"models/a"},{"name":"models/a"}]}`, `{"models":[{"name":"models/"}]}`} {
		if _, err := parseGeminiModelCatalog([]byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestParseOpenAIModelsLenient(t *testing.T) {
	// OpenRouter shape: data envelope without object, per-token USD pricing.
	openrouter := []byte(`{"data":[{"id":"deepseek/deepseek-v3","name":"DeepSeek V3","context_window":65536,"pricing":{"prompt":"0.00000027","completion":"0.0000011","input_cache_read":"0.0000000215"}},{"id":"openai/gpt-5","pricing":{"prompt":"0.00000125","completion":"0.00001"}}]}`)
	models, err := parseOpenAIModelsLenient(openrouter)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "deepseek/deepseek-v3" || models[0].Name != "DeepSeek V3" {
		t.Fatalf("openrouter projection: %+v", models)
	}
	if models[0].InputPrice == nil || *models[0].InputPrice != "0.27" || models[0].OutputPrice == nil || *models[0].OutputPrice != "1.1" || models[0].CachedInputPrice == nil || *models[0].CachedInputPrice != "0.0215" {
		t.Fatalf("per-token pricing must scale to per-1M: %+v", models[0])
	}
	if models[1].CachedInputPrice != nil {
		t.Fatalf("absent cache price must stay null: %+v", models[1])
	}
	// Zhipu coding shape: models envelope keyed by slug with display_name.
	zhipu := []byte(`{"models":[{"slug":"glm-5.3","display_name":"glm-5.3","context_window":1048576,"max_context_window":1048576},{"slug":"glm-5.3-turbo","display_name":"GLM 5.3 Turbo"}]}`)
	models, err = parseOpenAIModelsLenient(zhipu)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 || models[0].ID != "glm-5.3" || models[1].Name != "GLM 5.3 Turbo" || models[0].ContextWindow == nil || *models[0].ContextWindow != 1048576 {
		t.Fatalf("zhipu projection: %+v", models)
	}
	for _, bad := range []string{`{}`, `{"data":[]}`, `{"models":[]}`, `{"data":[{"id":"a"},{"id":"a"}]}`, `{"models":[{"slug":""}]}`} {
		if _, err := parseOpenAIModelsLenient([]byte(bad)); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestSupplyCatalogSelectsHighestPriceAcrossTimeRangesAndTiers(t *testing.T) {
	raw := []byte(`{
		"object": "list",
		"data": [
			{
				"id": "deepseek-v4.1-flash-1017",
				"capabilities": {"chat_completions": true, "responses": true},
				"pricing_headline": {
					"input_usd_per_1m": 0.15,
					"output_usd_per_1m": 0.6,
					"cached_input_usd_per_1m": 0.015,
					"above_threshold": {"threshold_tokens": 200000}
				},
				"price_items": [
					{"id": "input", "price": 0.15, "unit": "/1M"},
					{"id": "output", "price": 0.6, "unit": "/1M"},
					{"id": "cached_input", "price": 0.015, "unit": "/1M"}
				],
				"time_range_prices": [
					{
						"name": "peak",
						"pricing_headline": {
							"input_usd_per_1m": 0.3,
							"output_usd_per_1m": 1.2,
							"cached_input_usd_per_1m": 0.03
						},
						"price_items": [
							{"id": "input", "price": 0.3, "unit": "/1M"},
							{"id": "output", "price": 1.2, "unit": "/1M"},
							{"id": "cache_read", "price": 0.03, "unit": "/1M"}
						]
					},
					{
						"name": "off-peak",
						"pricing_headline": {
							"input_usd_per_1m": 0.15,
							"output_usd_per_1m": 0.6,
							"cached_input_usd_per_1m": 0.015
						}
					}
				]
			},
			{
				"id": "tiered-model",
				"capabilities": {"chat_completions": true},
				"pricing_headline": {
					"input_usd_per_1m": "2",
					"output_usd_per_1m": "8",
					"cached_input_usd_per_1m": "0.2",
					"above_threshold": {
						"threshold_tokens": 200000,
						"input_usd_per_1m": "4",
						"output_usd_per_1m": "18",
						"cached_input_usd_per_1m": "0.5"
					}
				},
				"price_items": [
					{"id": "input", "price": "2", "unit": "/1M"},
					{"id": "input_above_threshold", "price": "4", "unit": "/1M"},
					{"id": "output", "price": "8", "unit": "/1M"},
					{"id": "output_above_threshold", "price": "18", "unit": "/1M"},
					{"id": "cached_input", "price": "0.2", "unit": "/1M"},
					{"id": "cached_input_above_threshold", "price": "0.5", "unit": "/1M"}
				]
			},
			{
				"id": "items-only-model",
				"capabilities": {"chat_completions": true},
				"price_items": [
					{"id": "input", "price": "1.25", "unit": "/1M"},
					{"id": "output", "price": "5", "unit": "/1M"},
					{"id": "cache_read", "price": "0.125", "unit": "/1M"},
					{"id": "input", "price": "99", "unit": "/1K"}
				]
			}
		]
	}`)
	models, err := ParseSupplyCatalog(raw, []string{"openai_chat_completions", "openai_responses"})
	if err != nil {
		t.Fatal(err)
	}
	assertPrices := func(idx int, wantIn, wantOut, wantCached string) {
		t.Helper()
		m := models[idx]
		if m.InputPrice == nil || *m.InputPrice != wantIn ||
			m.OutputPrice == nil || *m.OutputPrice != wantOut ||
			m.CachedInputPrice == nil || *m.CachedInputPrice != wantCached {
			t.Fatalf("%s prices = (%v, %v, %v), want (%s, %s, %s)", m.ID, m.InputPrice, m.OutputPrice, m.CachedInputPrice, wantIn, wantOut, wantCached)
		}
	}
	assertPrices(0, "0.3", "1.2", "0.03")
	assertPrices(1, "4", "18", "0.5")
	assertPrices(2, "1.25", "5", "0.125")
}

func TestSupplyCatalogGetSupportsLargeResponsesOver4MiB(t *testing.T) {
	payload := append([]byte(`{"object":"list","data":[{"id":"big-model","name":"`), bytes.Repeat([]byte("a"), 5*1024*1024)...)
	payload = append(payload, []byte(`","capabilities":{"chat_completions":true}}]}`)...)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
	defer server.Close()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := supplyCatalogGet(context.Background(), req)
	if err != nil {
		t.Fatalf("supplyCatalogGet failed for 5 MiB payload: %v", err)
	}
	models, err := ParseSupplyCatalog(raw, []string{"openai_chat_completions"})
	if err != nil || len(models) != 1 || models[0].ID != "big-model" {
		t.Fatalf("ParseSupplyCatalog failed on large catalog: len=%d err=%v", len(models), err)
	}
}
