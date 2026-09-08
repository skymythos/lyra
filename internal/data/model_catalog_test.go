package data

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

var _ biz.CatalogSyncer = (*ModelCatalogSource)(nil)
var _ biz.CatalogRefreshIntervalSource = (*ModelCatalogSource)(nil)

func newTestSource(mc *conf.ModelCatalog) *ModelCatalogSource {
	snap := &live.Snapshot{Generation: 1}
	if mc != nil {
		snap.ModelCatalog = *mc
	}
	s := NewModelCatalogSource(live.New(snap), log.DefaultLogger)
	// Unit-test servers listen on loopback; production uses the public-only
	// transport installed by NewModelCatalogSource.
	s.httpc = &http.Client{Timeout: 10 * time.Second}
	s.skipURLValidationForTest = true
	return s
}

func setSourceEndpoint(s *ModelCatalogSource, baseURL, apiKey string) {
	snap := &live.Snapshot{Generation: 1}
	if s != nil && s.live != nil {
		if cur := s.live.Snapshot(); cur != nil {
			*snap = *cur
		}
	}
	snap.ModelCatalog.BaseURL = baseURL
	snap.ModelCatalog.APIKey = apiKey
	s.live.Swap(snap)
}

func setGatewayEndpoint(s *ModelCatalogSource, baseURL, apiKey string) {
	snap := &live.Snapshot{Generation: 1}
	if s != nil && s.live != nil {
		if cur := s.live.Snapshot(); cur != nil {
			*snap = *cur
		}
	}
	snap.LLMGateway.BaseURL = baseURL
	snap.LLMGateway.APIKey = apiKey
	s.live.Swap(snap)
}

func decimalPtr(coefficient int64, scale uint8) *money.Decimal {
	value := money.DecimalFromCoefficient(coefficient, scale)
	return &value
}
func int64Ptr(v int64) *int64 { return &v }
func bptr(v bool) *bool       { return &v }

type modelCatalogSnapshotStoreStub struct {
	models []*biz.CatalogModel
	saves  int
}

func (s *modelCatalogSnapshotStoreStub) Load(context.Context) ([]*biz.CatalogModel, error) {
	return s.models, nil
}

func (s *modelCatalogSnapshotStoreStub) Save(_ context.Context, models []*biz.CatalogModel) error {
	s.models = models
	s.saves++
	return nil
}

func TestRefreshUnconfiguredUsesBuiltInMock(t *testing.T) {
	s := newTestSource(&conf.ModelCatalog{})
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh error = %v, want built-in mock", err)
	}
	if got := len(s.snapshot().models); got != 5 {
		t.Fatalf("unconfigured refresh models = %d, want 5 mock models", got)
	}
	for _, slug := range []string{"gpt-4.1", "claude-opus-4-6", "gemini-3-pro", "deepseek-v3", "text-embedding-4"} {
		if s.snapshot().bySlug[slug] == nil {
			t.Fatalf("mock catalog missing %q", slug)
		}
	}
}

func TestRefreshIntervalReadsLiveModelCatalogConfig(t *testing.T) {
	s := newTestSource(&conf.ModelCatalog{RefreshInterval: "45s"})
	if got := s.RefreshInterval(); got != 45*time.Second {
		t.Fatalf("RefreshInterval() = %s, want 45s", got)
	}
	setSourceEndpoint(s, "", "")
	snap := *s.live.Snapshot()
	snap.ModelCatalog.RefreshInterval = "invalid"
	s.live.Swap(&snap)
	if got := s.RefreshInterval(); got != 15*time.Minute {
		t.Fatalf("invalid RefreshInterval() = %s, want 15m", got)
	}
}

func TestRefreshPreservesMissingChatOutputByDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5.2","family":"OpenAI","endpoints":["/v1/chat/completions"]}]}`))
	}))
	defer srv.Close()

	s := newTestSource(&conf.ModelCatalog{BaseURL: srv.URL, APIKey: "catalog-key"})
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	model := s.snapshot().bySlug["gpt-5.2"]
	if model == nil || len(model.ModalityOutput) != 0 || containsExact(model.Capabilities, "text") {
		t.Fatalf("gpt-5.2 = %#v, want missing output preserved by default", model)
	}
}

func TestRefreshPreservesBasePathAndAuthorization(t *testing.T) {
	var gotPath string
	var gotAuthorization string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuthorization = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5.2","family":"OpenAI","endpoints":["/v1/chat/completions"]}]}`))
	}))
	defer srv.Close()

	s := newTestSource(&conf.ModelCatalog{
		BaseURL: srv.URL + "/resource-center",
		APIKey:  "catalog-key",
	})
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	if gotPath != "/resource-center/open/third/models" {
		t.Fatalf("request path = %q", gotPath)
	}
	if gotAuthorization != "Bearer catalog-key" {
		t.Fatalf("Authorization = %q", gotAuthorization)
	}
}

func TestRefreshCanAssumeMissingChatOutputIsText(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[
			{"id":"gpt-5.2","family":"OpenAI","endpoints":["/v1/chat/completions"]},
			{"id":"gpt-image-2","family":"OpenAI","endpoints":["/v1/chat/completions"]},
			{"id":"explicit-image","family":"OpenAI","endpoints":["/v1/images/generations"],"outputCapabilities":["Image"]}
		]}`))
	}))
	defer srv.Close()

	s := newTestSource(&conf.ModelCatalog{
		BaseURL:                     srv.URL,
		APIKey:                      "catalog-key",
		AssumeTextOutputWhenMissing: bptr(true),
	})
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	textModel := s.snapshot().bySlug["gpt-5.2"]
	if textModel == nil ||
		!containsExact(textModel.ModalityOutput, "text") ||
		!containsExact(textModel.Capabilities, "text") {
		t.Fatalf("gpt-5.2 = %#v, want assumed text output and capability", textModel)
	}
	if !biz.IsChatCapableModel(textModel) {
		t.Fatalf("gpt-5.2 = %#v, want shared Chat predicate to accept normalized model", textModel)
	}
	if imageModel := s.snapshot().bySlug["gpt-image-2"]; imageModel == nil ||
		containsExact(imageModel.ModalityOutput, "text") {
		t.Fatalf("gpt-image-2 = %#v, must not assume text for explicit image identity", imageModel)
	}
	if imageModel := s.snapshot().bySlug["explicit-image"]; imageModel == nil ||
		!containsExact(imageModel.ModalityOutput, "image") ||
		containsExact(imageModel.ModalityOutput, "text") {
		t.Fatalf("explicit-image = %#v, want authoritative image output unchanged", imageModel)
	}
}

func TestTextOutputCompatibilityRejectsExplicitNonTextIdentities(t *testing.T) {
	for _, slug := range []string{
		"gpt-image-2",
		"gpt-4o-audio-preview",
		"video-generation-1",
		"text-embedding-4",
		"voice-speech-1",
		"tts-1",
	} {
		t.Run(slug, func(t *testing.T) {
			model := &biz.CatalogModel{
				Slug:         slug,
				APIProtocols: []string{biz.APIProtocolOpenAIChatCompletions},
			}
			applyTextOutputCompatibility(model, true)
			if len(model.ModalityOutput) != 0 || containsExact(model.Capabilities, "text") {
				t.Fatalf("%s = %#v, want explicit non-text identity unchanged", slug, model)
			}
		})
	}
}

func TestRefreshCanDisableMissingTextOutputAssumption(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5.2","family":"OpenAI","endpoints":["/v1/chat/completions"]}]}`))
	}))
	defer srv.Close()

	s := newTestSource(&conf.ModelCatalog{
		BaseURL:                     srv.URL,
		APIKey:                      "catalog-key",
		AssumeTextOutputWhenMissing: bptr(false),
	})
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	model := s.snapshot().bySlug["gpt-5.2"]
	if model == nil || len(model.ModalityOutput) != 0 || containsExact(model.Capabilities, "text") {
		t.Fatalf("gpt-5.2 = %#v, want missing output preserved when assumption is disabled", model)
	}
}

func TestMapUpstreamModelUsesFamilyAsCanonicalClassification(t *testing.T) {
	family := "Anthropic"
	legacyVendor := "LegacyVendor"
	model := mapUpstreamModel(&upstreamModel{
		ID:           "opaque-model-id",
		Family:       &family,
		LegacyFamily: &legacyVendor,
		Endpoints:    []string{"/v1/messages"},
	})
	if model == nil {
		t.Fatal("mapUpstreamModel() = nil")
	}
	if model.Family != "Anthropic" {
		t.Fatalf("family = %q, want Anthropic", model.Family)
	}
	if !containsExact(model.APIProtocols, biz.APIProtocolAnthropicMessages) {
		t.Fatalf("api protocols = %v, want anthropic_messages", model.APIProtocols)
	}
}

func TestMapUpstreamModelNormalizesKnownModelsLeftInOtherFamily(t *testing.T) {
	other := "Other"
	tests := []struct {
		slug string
		want string
	}{
		{slug: "gpt-4o", want: "OpenAI"},
		{slug: "claude-opus-4-6", want: "Anthropic"},
		{slug: "gemini-2.5-pro", want: "Google"},
		{slug: "deepseek-v4-pro", want: "DeepSeek"},
		{slug: "qwen3.7-max", want: "Alibaba"},
		{slug: "glm-5.2", want: "Zhipu AI"},
		{slug: "grok-4", want: "xAI"},
		{slug: "kimi-k2.6", want: "Moonshot"},
		{slug: "minimax-m3", want: "MiniMax"},
		{slug: "abab6.5-chat", want: "MiniMax"},
		{slug: "doubao-seed-2.0", want: "ByteDance"},
		{slug: "gptimal-model", want: "Other"},
		{slug: "claudette-model", want: "Other"},
		{slug: "geminimal-model", want: "Other"},
		{slug: "minimaximal-model", want: "Other"},
		{slug: "ababble-model", want: "Other"},
	}

	for _, tt := range tests {
		t.Run(tt.slug, func(t *testing.T) {
			model := mapUpstreamModel(&upstreamModel{ID: tt.slug, Family: &other})
			if model == nil {
				t.Fatal("mapUpstreamModel() = nil")
			}
			if model.Family != tt.want {
				t.Fatalf("family = %q, want %q", model.Family, tt.want)
			}
		})
	}
}

func TestMapUpstreamModelDoesNotOverrideExplicitFamilyFromSlug(t *testing.T) {
	explicit := "Private"
	model := mapUpstreamModel(&upstreamModel{
		ID:     "gpt-compatible-private-model",
		Family: &explicit,
	})
	if model == nil {
		t.Fatal("mapUpstreamModel() = nil")
	}
	if model.Family != explicit {
		t.Fatalf("family = %q, want explicit family %q", model.Family, explicit)
	}
}

func TestMapUpstreamModelNormalizesKnownFamilyAliases(t *testing.T) {
	moonshotAI := "Moonshot AI"
	model := mapUpstreamModel(&upstreamModel{
		ID:     "kimi-k2.6",
		Family: &moonshotAI,
	})
	if model == nil {
		t.Fatal("mapUpstreamModel() = nil")
	}
	if model.Family != "Moonshot" {
		t.Fatalf("family = %q, want canonical Moonshot", model.Family)
	}
}

func TestRefreshInfersKnownMissingFamilyFromStableSlug(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o-mini","endpoints":["/v1/chat/completions"]}]}`))
	}))
	defer srv.Close()

	s := newTestSource(&conf.ModelCatalog{BaseURL: srv.URL, APIKey: "catalog-key"})
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	model := s.snapshot().bySlug["gpt-4o-mini"]
	if model == nil ||
		model.Family != "OpenAI" ||
		!containsExact(model.APIProtocols, biz.APIProtocolOpenAIChatCompletions) {
		t.Fatalf("catalog model = %#v, want inferred canonical family and protocol", model)
	}
}

func TestParseUpstreamModelsAcceptsLegacyVendorAtIngestionBoundary(t *testing.T) {
	upstream, err := parseUpstreamModels([]byte(`{"data":[{"id":"legacy-model","vendor":"OpenAI","endpoints":["/v1/chat/completions"]}]}`))
	if err != nil {
		t.Fatalf("parseUpstreamModels() error = %v", err)
	}
	if len(upstream) != 1 {
		t.Fatalf("upstream models = %#v", upstream)
	}
	model := mapUpstreamModel(&upstream[0])
	if model == nil || model.Family != "OpenAI" {
		t.Fatalf("mapped model = %#v, want family OpenAI", model)
	}
}

func TestRefreshMissingFamilyRetainsLastKnownGoodSnapshot(t *testing.T) {
	missingFamily := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if missingFamily {
			_, _ = w.Write([]byte(`{"data":[{"id":"opaque-model-id","endpoints":["/v1/messages"]}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"opaque-model-id","family":"Anthropic","endpoints":["/v1/messages"]}]}`))
	}))
	defer srv.Close()

	s := newTestSource(&conf.ModelCatalog{BaseURL: srv.URL, APIKey: "catalog-key"})
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("seed Refresh() error = %v", err)
	}
	before := s.snapshot()
	missingFamily = true
	if err := s.Refresh(context.Background()); err == nil {
		t.Fatal("Refresh() error = nil, want missing family rejection")
	}
	if s.snapshot() != before {
		t.Fatal("missing-family response replaced the last-known-good snapshot")
	}
}

func TestRefreshSkipsMissingFamilyWhenValidModelsRemain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[
			{"id":"valid-model","family":"OpenAI","endpoints":["/v1/chat/completions"]},
			{"id":"wangchao-test-model","endpoints":["/v1/chat/completions"]},
			{"family":"OpenAI","endpoints":["/v1/chat/completions"]},
			{"id":"invalid-price-model","family":"OpenAI","pricing":{"promptTokensPrice":0.0000001,"unit":"1M"}}
		]}`))
	}))
	defer srv.Close()

	s := newTestSource(&conf.ModelCatalog{BaseURL: srv.URL, APIKey: "catalog-key"})
	store := &modelCatalogSnapshotStoreStub{}
	s.store = store
	var logs bytes.Buffer
	s.log = log.NewHelper(log.NewStdLogger(&logs))

	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v, want valid models published", err)
	}
	if model := s.snapshot().bySlug["valid-model"]; model == nil {
		t.Fatal("valid model was not published")
	}
	if model := s.snapshot().bySlug["wangchao-test-model"]; model != nil {
		t.Fatalf("missing-family model was published: %#v", model)
	}
	if store.saves != 1 || len(store.models) != 1 || store.models[0].Slug != "valid-model" {
		t.Fatalf("persisted models = %#v, saves=%d", store.models, store.saves)
	}
	if output := logs.String(); !strings.Contains(output, "model_catalog_models_skipped") ||
		!strings.Contains(output, "wangchao-test-model") || !strings.Contains(output, "missing family") ||
		!strings.Contains(output, "row[2]") || !strings.Contains(output, "missing id") ||
		!strings.Contains(output, "invalid-price-model") || !strings.Contains(output, "pricing rejected") {
		t.Fatalf("skip log = %q", output)
	}
	diagnostics := s.CatalogSyncDiagnostics()
	if len(diagnostics.InvalidRows) != 3 {
		t.Fatalf("invalid rows = %+v, want three row diagnostics", diagnostics.InvalidRows)
	}
}

func TestRefreshInvalidPriceRetainsLastKnownGoodSnapshot(t *testing.T) {
	price := "0.050445"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(fmt.Sprintf(
			`{"data":[{"id":"priced-model","family":"OpenAI","pricing":{"promptTokensPrice":%s,"unit":"1M"}}]}`,
			price,
		)))
	}))
	defer srv.Close()

	s := newTestSource(&conf.ModelCatalog{BaseURL: srv.URL, APIKey: "catalog-key"})
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("seed Refresh() error = %v", err)
	}
	before := s.snapshot()
	price = "0.0000001"
	if err := s.Refresh(context.Background()); err == nil {
		t.Fatal("Refresh() error = nil, want over-scale price rejection")
	}
	if s.snapshot() != before {
		t.Fatal("invalid pricing replaced the last-known-good snapshot")
	}

	price = "-1"
	if err := s.Refresh(context.Background()); err == nil {
		t.Fatal("Refresh() error = nil, want negative price rejection")
	}
	if s.snapshot() != before {
		t.Fatal("negative pricing replaced the last-known-good snapshot")
	}
}

func TestRefreshMissingFamilyWarmsColdStartFromPersistedSnapshot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"upstream-without-family","endpoints":["/v1/messages"]}]}`))
	}))
	defer srv.Close()

	s := newTestSource(&conf.ModelCatalog{BaseURL: srv.URL, APIKey: "catalog-key"})
	s.store = &modelCatalogSnapshotStoreStub{models: []*biz.CatalogModel{
		{Slug: "persisted-model", Name: "Persisted Model", Family: "Anthropic", Status: "live"},
		{Slug: "minimax-m3", Name: "MiniMax M3", Family: "Other", Status: "live"},
		{Slug: "gpt-4o", Name: "GPT-4o", Family: "Other", Status: "live"},
	}}
	err := s.Refresh(context.Background())
	if err == nil {
		t.Fatal("Refresh() error = nil, want missing family error for worker retry")
	}
	model := s.snapshot().bySlug["persisted-model"]
	if model == nil || model.Family != "Anthropic" {
		t.Fatalf("cold-start snapshot = %#v, want persisted family-only catalog", s.snapshot().models)
	}
	if model := s.snapshot().bySlug["minimax-m3"]; model == nil || model.Family != "MiniMax" {
		t.Fatalf("cold-start MiniMax snapshot = %#v, want normalized family", model)
	}
	if model := s.snapshot().bySlug["gpt-4o"]; model == nil ||
		model.Family != "OpenAI" ||
		!containsExact(model.APIProtocols, biz.APIProtocolOpenAIChatCompletions) {
		t.Fatalf("cold-start GPT snapshot = %#v, want normalized family and protocol", model)
	}
	if s.snapshot().bySlug["upstream-without-family"] != nil {
		t.Fatal("invalid primary catalog was published")
	}
}

func TestRefreshNeverQueriesLLMGatewayInventory(t *testing.T) {
	catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/open/third/models" {
			t.Errorf("resource center path = %q", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m1","family":"OpenAI","inputCapabilities":["Text"],"outputCapabilities":["Text"],"measurementUnit":"1M"}]}`))
	}))
	defer catalog.Close()
	gatewayCalls := 0
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		gatewayCalls++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer gateway.Close()

	s := newTestSource(&conf.ModelCatalog{BaseURL: catalog.URL, APIKey: "catalog-key"})
	setGatewayEndpoint(s, gateway.URL, "gateway-key")
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh error = %v; LLM Gateway inventory must not affect the catalog", err)
	}
	if gatewayCalls != 0 {
		t.Fatalf("LLM Gateway inventory calls = %d, want 0", gatewayCalls)
	}
	if s.snapshot().bySlug["m1"] == nil {
		t.Fatal("resource-center model was not published")
	}
}

func TestMapPricingHeadlineAndItems(t *testing.T) {
	threshold := upstreamThresholdPricing{
		ThresholdTokens: int64Ptr(200_000), PromptTokensPrice: decimalPtr(4, 0),
		PromptTokensCachedTokensPrice: decimalPtr(1, 0), CompletionTokensPrice: decimalPtr(18, 0),
		CacheWriteTokensPrice: decimalPtr(3, 0),
	}
	p := &upstreamPricing{
		PromptTokensPrice:       decimalPtr(2, 0),
		CompletionTokensPrice:   decimalPtr(8, 0),
		CacheReadTokensPrice:    decimalPtr(5, 1),
		Ephemeral5mTokensPrice:  decimalPtr(25, 1),
		Ephemeral1hTokensPrice:  decimalPtr(4, 0),
		ThoughtsTokensPrice:     decimalPtr(7, 0),
		OutputCachedTokensPrice: decimalPtr(1, 0),
		InputAudioTokensPrice:   decimalPtr(3, 0),
		OutputAudioTokensPrice:  decimalPtr(9, 0),
		TextTokensPrice:         decimalPtr(21, 1),
		ImageTokensPrice:        decimalPtr(4, 0),
		OutputTextTokensPrice:   decimalPtr(81, 1),
		OutputImageTokensPrice:  decimalPtr(10, 0),
		AboveThreshold:          &threshold,
		CacheWriteTokensPrice:   decimalPtr(6, 0),
		Unit:                    "1M",
	}
	hb, ib := mapPricing(p)

	var headline map[string]any
	if err := json.Unmarshal(hb, &headline); err != nil {
		t.Fatalf("headline unmarshal: %v", err)
	}
	if headline["input_usd_per_1m"] != 2.0 || headline["output_usd_per_1m"] != 8.0 {
		t.Fatalf("headline in/out wrong: %+v", headline)
	}
	if headline["cached_input_usd_per_1m"] != 0.5 {
		t.Fatalf("headline cached wrong: %+v", headline)
	}
	if headline["cache_write_5m_usd_per_1m"] != 2.5 || headline["cache_write_1h_usd_per_1m"] != 4.0 {
		t.Fatalf("headline cache write wrong: %+v", headline)
	}
	if headline["cache_write_usd_per_1m"] != 6.0 {
		t.Fatalf("headline generic cache write wrong: %+v", headline)
	}
	if headline["reasoning_usd_per_1m"] != 7.0 {
		t.Fatalf("headline reasoning wrong: %+v", headline)
	}
	var headlineRaw map[string]json.RawMessage
	if err := json.Unmarshal(hb, &headlineRaw); err != nil {
		t.Fatalf("headline raw unmarshal: %v", err)
	}
	var above map[string]float64
	if err := json.Unmarshal(headlineRaw["above_threshold"], &above); err != nil {
		t.Fatalf("above-threshold pricing missing: %v; headline=%s", err, hb)
	}
	if above["threshold_tokens"] != 200_000 || above["input_usd_per_1m"] != 4 || above["cached_input_usd_per_1m"] != 1 || above["output_usd_per_1m"] != 18 || above["cache_write_usd_per_1m"] != 3 {
		t.Fatalf("above-threshold pricing wrong: %+v", above)
	}

	var items []mappedPriceItem
	if err := json.Unmarshal(ib, &items); err != nil {
		t.Fatalf("items unmarshal: %v", err)
	}
	byID := map[string]mappedPriceItem{}
	for _, it := range items {
		byID[it.ID] = it
	}
	if byID["input"].Price.String() != "2" || byID["output"].Price.String() != "8" || byID["cache_read"].Price.String() != "0.5" {
		t.Fatalf("price items wrong: %+v", items)
	}
	if byID["cache_write_5m"].Price.String() != "2.5" || byID["cache_write_1h"].Price.String() != "4" {
		t.Fatalf("cache write price items wrong: %+v", items)
	}
	if byID["cache_write"].Price.String() != "6" || byID["cache_write_above_threshold"].Price.String() != "3" {
		t.Fatalf("above-threshold generic cache write price item wrong: %+v", items)
	}
	for id, want := range map[string]string{
		"cached_output": "1", "input_audio": "3", "output_audio": "9",
		"input_text": "2.1", "image": "4", "output_text": "8.1", "output_image": "10",
	} {
		if byID[id].Price.String() != want {
			t.Fatalf("price item %s = %+v, want %v", id, byID[id], want)
		}
	}
	if byID["input"].Unit != "/1M" {
		t.Fatalf("unit wrong: %+v", byID["input"])
	}
}

func TestRefreshProjectsPerModelTimezoneWeekdaysAndSortedTimeRanges(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{
			"data":[{"id":"gpt-4.1","family":"OpenAI","measurementUnit":"1M",
				"timeZone":"Asia/Shanghai","utcOffset":"+08:00",
				"pricing":{"promptTokensPrice":0.5,"completionTokensPrice":1.5},
				"timeRangePrices":[
					{"rangeGroupId":"night","name":"Night","weekdays":[1,2,3,4,5],"startMinute":1380,"endMinute":900,"pricing":{"promptTokensPrice":0.3,"completionTokensPrice":1,"cacheWriteTokensPrice":0.2,"aboveThreshold":{"thresholdTokens":200000,"cacheWriteTokensPrice":0.4}}},
					{"rangeGroupId":"day","name":"Day","weekdays":[6,7],"startMinute":240,"endMinute":960,"pricing":{"promptTokensPrice":0.4,"completionTokensPrice":1.2}}
				]
			}]
		}`))
	}))
	defer srv.Close()

	s := newTestSource(&conf.ModelCatalog{BaseURL: srv.URL, APIKey: "catalog-key"})
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh() error = %v", err)
	}
	model := s.snapshot().bySlug["gpt-4.1"]
	if model == nil || model.PricingTimeZone != "Asia/Shanghai" || model.PricingUTCOffset != "+08:00" || len(model.TimeRangePrices) != 2 {
		t.Fatalf("model time pricing = %#v", model)
	}
	if got := model.TimeRangePrices[0]; got.RangeGroupID != "day" || !reflect.DeepEqual(got.Weekdays, []int{6, 7}) || got.StartMinute != 240 || got.EndMinute != 960 {
		t.Fatalf("first time range = %+v, want startMinute-sorted day range", got)
	}
	night := model.TimeRangePrices[1]
	if !reflect.DeepEqual(night.Weekdays, []int{1, 2, 3, 4, 5}) {
		t.Fatalf("night weekdays = %v", night.Weekdays)
	}
	var items []mappedPriceItem
	if err := json.Unmarshal(night.PriceItems, &items); err != nil {
		t.Fatal(err)
	}
	byID := map[string]mappedPriceItem{}
	for _, item := range items {
		byID[item.ID] = item
	}
	if byID["cache_write"].Price.String() != "0.2" || byID["cache_write_above_threshold"].Price.String() != "0.4" {
		t.Fatalf("time range cache-write prices = %+v", items)
	}
}

func TestPersistedCatalogRoundTripsTimeRangePricing(t *testing.T) {
	original := &biz.CatalogModel{
		Slug: "gpt-4.1", Family: "OpenAI", PricingTimeZone: "America/New_York", PricingUTCOffset: "-04:00",
		TimeRangePrices: []biz.CatalogTimeRangePrice{{
			RangeGroupID: "night", Name: "Night", Weekdays: []int{1, 3, 5}, StartMinute: 1380, EndMinute: 900,
			PricingHeadline: json.RawMessage(`{"input_usd_per_1m":0.3}`),
			PriceItems:      json.RawMessage(`[{"id":"input","price":0.3,"unit":"/1M"}]`),
		}},
	}
	payload, err := json.Marshal(persistedModelCatalog{Version: 1, Models: []*biz.CatalogModel{original}})
	if err != nil {
		t.Fatal(err)
	}
	models, err := decodePersistedModelCatalog(payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].PricingTimeZone != "America/New_York" || models[0].PricingUTCOffset != "-04:00" || len(models[0].TimeRangePrices) != 1 {
		t.Fatalf("round-tripped models = %#v", models)
	}
	got := models[0].TimeRangePrices[0]
	if got.RangeGroupID != "night" || !reflect.DeepEqual(got.Weekdays, []int{1, 3, 5}) || got.StartMinute != 1380 || got.EndMinute != 900 || !bytes.Contains(got.PriceItems, []byte(`0.3`)) {
		t.Fatalf("round-tripped time range = %+v", got)
	}
}

func TestDecodePersistedCatalogDefaultsLegacyDailyUTCMetadata(t *testing.T) {
	models, err := decodePersistedModelCatalog([]byte(`{"version":1,"models":[{"Slug":"legacy","Family":"OpenAI","TimeRangePrices":[{"RangeGroupID":"night","Name":"Night","StartMinute":1380,"EndMinute":900}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].PricingTimeZone != "UTC" || models[0].PricingUTCOffset != "+00:00" {
		t.Fatalf("legacy model = %#v", models)
	}
	if got := models[0].TimeRangePrices[0].Weekdays; !reflect.DeepEqual(got, []int{1, 2, 3, 4, 5, 6, 7}) {
		t.Fatalf("legacy weekdays = %v", got)
	}
}

func TestValidateCatalogModelRejectsInvalidPerModelScheduleMetadata(t *testing.T) {
	base := &biz.CatalogModel{Slug: "m", Family: "OpenAI", PricingTimeZone: "Asia/Shanghai", PricingUTCOffset: "+08:00"}
	tests := map[string]func(*biz.CatalogModel){
		"timezone": func(model *biz.CatalogModel) { model.PricingTimeZone = "Mars/Olympus" },
		"offset":   func(model *biz.CatalogModel) { model.PricingUTCOffset = "+8:00" },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			model := *base
			mutate(&model)
			if err := validateCatalogModel(&model); err == nil {
				t.Fatal("invalid schedule metadata must be rejected")
			}
		})
	}
}

func TestResourceCenterPriceDigitsSurviveMappingAndValidation(t *testing.T) {
	var pricing upstreamPricing
	if err := json.Unmarshal([]byte(`{"promptTokensPrice":123456789012345.123456,"unit":"1M"}`), &pricing); err != nil {
		t.Fatal(err)
	}
	headline, items := mapPricing(&pricing)
	if !bytes.Contains(headline, []byte(`123456789012345.123456`)) ||
		!bytes.Contains(items, []byte(`123456789012345.123456`)) {
		t.Fatalf("mapped pricing lost digits: headline=%s items=%s", headline, items)
	}
	model := &biz.CatalogModel{Slug: "resource-center-exact", PricingHeadline: headline, PriceItems: items}
	if err := biz.ValidateModelPricing(model); err != nil {
		t.Fatal(err)
	}
}

func TestMatchesFilter(t *testing.T) {
	m := &biz.CatalogModel{
		Slug: "gpt-4.1", Family: "OpenAI",
		Capabilities: []string{"fast", "vision"}, Status: "live",
		ContextWindow: 1000000, BillingUnit: "per_1m_tokens",
	}
	cases := []struct {
		name string
		f    biz.ModelFilter
		want bool
	}{
		{"empty", biz.ModelFilter{}, true},
		{"status live", biz.ModelFilter{Statuses: []string{"live"}}, true},
		{"status preview excludes", biz.ModelFilter{Statuses: []string{"preview"}}, false},
		{"family match (fold)", biz.ModelFilter{Families: []string{"openai"}}, true},
		{"min context ok", biz.ModelFilter{MinContext: 500000}, true},
		{"min context too high", biz.ModelFilter{MinContext: 2000000}, false},
		{"billing mismatch", biz.ModelFilter{BillingUnit: "per_call"}, false},
		{"query slug", biz.ModelFilter{Query: "GPT"}, true},
		{"query miss", biz.ModelFilter{Query: "claude"}, false},
		{"cap present", biz.ModelFilter{Capabilities: []string{"vision"}}, true},
		{"cap absent", biz.ModelFilter{Capabilities: []string{"audio"}}, false},
	}
	for _, tc := range cases {
		if got := matchesFilter(m, tc.f); got != tc.want {
			t.Errorf("%s: matchesFilter = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestRefreshFetchErrorRetainsSnapshot(t *testing.T) {
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"m1","family":"OpenAI","inputCapabilities":["Text"],"outputCapabilities":["Text"],"measurementUnit":"1M","pricing":{"promptTokensPrice":1,"completionTokensPrice":2}}]}`))
	}))
	defer good.Close()
	s := newTestSource(&conf.ModelCatalog{BaseURL: good.URL, APIKey: "test-key"})
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("seed refresh: %v", err)
	}
	before := len(s.snapshot().models)

	// Now point at a server that 500s.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	setSourceEndpoint(s, srv.URL, "test-key")

	if err := s.Refresh(context.Background()); err == nil {
		t.Fatal("expected error from 500 upstream")
	}
	if got := len(s.snapshot().models); got != before {
		t.Fatalf("snapshot changed after failed refresh: %d → %d", before, got)
	}
}

func TestRefreshEmptyPrimaryCatalogRetainsSnapshot(t *testing.T) {
	empty := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if empty {
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"m1","family":"OpenAI","inputCapabilities":["Text"],"outputCapabilities":["Text"]}]}`))
	}))
	defer srv.Close()

	store := &modelCatalogSnapshotStoreStub{}
	s := newTestSource(&conf.ModelCatalog{BaseURL: srv.URL, APIKey: "catalog-key"})
	s.store = store
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("seed Refresh error = %v", err)
	}
	before := s.snapshot()
	empty = true
	if err := s.Refresh(context.Background()); err == nil {
		t.Fatal("Refresh error = nil, want empty primary catalog error")
	}
	if s.snapshot() != before {
		t.Fatal("empty primary catalog replaced the existing snapshot")
	}
	if len(store.models) != 1 || store.models[0].Slug != "m1" {
		t.Fatalf("persisted models = %+v, want last known good snapshot", store.models)
	}
}

func TestFetchParsesUpstreamShape(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tkey" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"total":1,"data":[{"id":"m1","name":"M1","family":"OpenAI","inputCapabilities":["Text"],"outputCapabilities":["Text"],"measurementUnit":"1M","pricing":{"promptTokensPrice":1.0,"completionTokensPrice":2.0,"unit":"1M"},"publishDatetime":100,"contextWindow":8000}]}`))
	}))
	defer srv.Close()

	s := newTestSource(&conf.ModelCatalog{BaseURL: srv.URL, APIKey: "tkey"})
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh error = %v", err)
	}
	m, ok := s.snapshot().bySlug["m1"]
	if !ok {
		t.Fatal("m1 not synced from upstream")
	}
	if m.Family != "OpenAI" || m.ContextWindow != 8000 {
		t.Fatalf("unexpected mapped model: %+v", m)
	}
}

func TestRefreshPrimaryCatalogErrorWarmsFromPersistedSnapshot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open/third/models":
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	s := newTestSource(&conf.ModelCatalog{BaseURL: srv.URL, APIKey: "catalog-key"})
	s.store = &modelCatalogSnapshotStoreStub{models: []*biz.CatalogModel{{
		Slug: "m1", Name: "Model One", Family: "OpenAI", Status: "live",
	}}}
	if err := s.Refresh(context.Background()); err == nil {
		t.Fatal("Refresh error = nil, want upstream errors for retry")
	}
	model := s.snapshot().bySlug["m1"]
	if model == nil {
		t.Fatal("persisted catalog was not loaded after primary source failure")
	}
}

func TestRefreshRejectsInvalidPersistedRecoverySnapshot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	s := newTestSource(&conf.ModelCatalog{BaseURL: srv.URL, APIKey: "catalog-key"})
	s.store = &modelCatalogSnapshotStoreStub{models: []*biz.CatalogModel{{
		Slug: "invalid-recovery", Family: "OpenAI", Status: "live",
		PriceItems: []byte(`[{"id":"input","price":-1,"unit":"/1M"}]`),
	}}}
	if err := s.Refresh(context.Background()); err == nil {
		t.Fatal("Refresh error = nil, want invalid persisted pricing rejected")
	}
	if len(s.snapshot().models) != 0 {
		t.Fatalf("invalid persisted snapshot was published: %+v", s.snapshot().models)
	}
}

func TestRefreshPersistsPrimaryCatalog(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open/third/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"m1","family":"OpenAI","inputCapabilities":["Text"],"outputCapabilities":["Text"]}]}`))
		}
	}))
	defer srv.Close()

	store := &modelCatalogSnapshotStoreStub{}
	s := newTestSource(&conf.ModelCatalog{BaseURL: srv.URL, APIKey: "catalog-key"})
	s.store = store
	if err := s.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh error = %v", err)
	}
	if store.saves != 1 || len(store.models) != 1 || store.models[0].Slug != "m1" {
		t.Fatalf("persisted store = saves:%d models:%+v, want primary catalog saved", store.saves, store.models)
	}
}

func TestLegacyCatalogModelMapsBootstrapRow(t *testing.T) {
	deprecatedAt := time.Unix(1_800_000_000, 0).UTC()
	model, err := legacyCatalogModel(Model{
		Slug: "claude-opus-4-6", Family: "Claude",
		Capabilities: []byte(`["text","vision"]`), ModalityInput: []byte(`["text","image"]`),
		ModalityOutput: []byte(`["text"]`), ContextWindow: 200000, Status: "live",
		PublishTimestamp: 1735689600, BillingUnit: "per_1m_tokens",
		PricingHeadline: []byte(`{"input_usd_per_1m":5}`), PriceItems: []byte(`[]`),
		DeprecatedAt: &deprecatedAt,
	})
	if err != nil {
		t.Fatalf("legacyCatalogModel() error = %v", err)
	}
	if model.Name != model.Slug || model.Status != "live" || model.ContextWindow != 200000 {
		t.Fatalf("legacy model = %+v", model)
	}
	if len(model.APIProtocols) != 1 || model.APIProtocols[0] != biz.APIProtocolAnthropicMessages {
		t.Fatalf("APIProtocols = %v", model.APIProtocols)
	}
	if model.DeprecatedAt == nil || *model.DeprecatedAt != deprecatedAt.Unix() {
		t.Fatalf("DeprecatedAt = %v", model.DeprecatedAt)
	}
}

func TestDecodePersistedCatalogAcceptsLegacyVendorField(t *testing.T) {
	models, err := decodePersistedModelCatalog([]byte(`{
		"version":1,
		"models":[{
			"slug":"opaque-model-id",
			"family":"Claude",
			"vendor":"Anthropic",
			"endpoints":["/v1/messages"]
		}]
	}`))
	if err != nil {
		t.Fatalf("decodePersistedModelCatalog() error = %v", err)
	}
	if len(models) != 1 || models[0].Family != "Claude" {
		t.Fatalf("models = %#v", models)
	}
	if !containsExact(models[0].APIProtocols, biz.APIProtocolAnthropicMessages) {
		t.Fatalf("api protocols = %v, want anthropic_messages", models[0].APIProtocols)
	}
}
