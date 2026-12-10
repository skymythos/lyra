package data

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestModelMetadataProjection(t *testing.T) {
	models := []*biz.CatalogModel{
		{Slug: "allowed", Family: " OpenAI ", PublishTimestamp: -1, ContextWindow: -3, PricingHeadline: json.RawMessage(`{"price":123456789012345678.123456}`)},
		{Slug: "excluded"},
		{Slug: "unknown"},
	}
	got := modelMetadata(models, map[string][]string{"allowed": {}, "unknown": {}})
	if len(got) != 2 || got["allowed"].OwnedBy != "OpenAI" || got["unknown"].OwnedBy != "unknown" || got["allowed"].Created != 0 || got["allowed"].ContextWindow != 0 {
		t.Fatalf("unexpected projection: %#v", got)
	}
	b, err := json.Marshal(got["allowed"])
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(b, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["pricing_headline"]) != `{"price":123456789012345678.123456}` || string(fields["price_items"]) != "null" || string(fields["capabilities"]) != "[]" || string(fields["time_range_prices"]) != "[]" {
		t.Fatalf("unexpected JSON: %s", b)
	}
}

func TestLyraAutoDiscoveryRequiresAuthorizedNativeFrozenRouter(t *testing.T) {
	chat, responses := biz.LyraProtocolChat, biz.LyraProtocolResponses
	definition := json.RawMessage(`{"mode":"auto_v1","snapshot_hash":"unchanged","auto":{
		"router_models":{"openai_chat_completions":"router","openai_responses":"router"},
		"candidate_models":[{"model":"router","api_protocols":["openai_chat_completions"]},
			{"model":"other","api_protocols":["openai_chat_completions","openai_responses"]}]
	}}`)
	want := append(json.RawMessage(nil), definition...)
	for _, test := range []struct {
		name   string
		usable func(string, string) bool
		want   []string
	}{
		{"router in requested snapshot", func(string, string) bool { return true }, []string{chat}},
		{"router filtered from inventory", func(model, _ string) bool { return model != "router" }, nil},
		{"router available only for other protocol", func(_, protocol string) bool { return protocol == responses }, nil},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := filterLyraAutoProtocols(definition, []string{chat, responses}, test.usable)
			if err != nil || !reflect.DeepEqual(got, test.want) {
				t.Fatalf("discovery = %v, err = %v, want %v", got, err, test.want)
			}
		})
	}
	if !bytes.Equal(definition, want) {
		t.Fatalf("frozen definition changed: %s", definition)
	}
}

func TestNativeLyraOfferRequiresTheDeclaredAndExposedProtocol(t *testing.T) {
	provider := SupplyProvider{Protocol: "openai", BaseURL: "https://example.com"}
	chat, responses := biz.LyraProtocolChat, biz.LyraProtocolResponses
	declared := []byte(`["openai_chat_completions"]`)
	if !nativeLyraOffer(chat, provider, declared, []string{chat, responses}, decisionProjectionQuote{}) {
		t.Fatal("native protocol not found")
	}
	if nativeLyraOffer(responses, provider, declared, []string{chat, responses}, decisionProjectionQuote{}) {
		t.Fatal("conversion-only protocol counted as native")
	}
	if nativeLyraOffer(chat, provider, declared, []string{responses}, decisionProjectionQuote{}) {
		t.Fatal("unexposed protocol counted as native")
	}
	if nativeLyraOffer(chat, provider, declared, []string{chat}, decisionProjectionQuote{CacheWritePricingContract: "ttl_split_v1"}) {
		t.Fatal("unreservable quote counted as native")
	}
}

func TestModelMetadataSharedFixture(t *testing.T) {
	model := &biz.CatalogModel{
		Slug:             "model-a",
		Family:           " OpenAI ",
		PublishTimestamp: 1780000000,
		ContextWindow:    1050000,
		MaxInputTokens:   1000000,
		MaxOutputTokens:  128000,
		Capabilities:     []string{"streaming", "function_calling", "structured_outputs", "reasoning"},
		ModalityInput:    []string{"text", "image"},
		ModalityOutput:   []string{"text"},
		BillingUnit:      "1M",
		PricingHeadline:  json.RawMessage(`{"input_usd_per_1m":123456789012345678.123456,"cached_input_usd_per_1m":null}`),
		PriceItems:       json.RawMessage(`[{"id":"input","price":0.000001,"unit":"/1M"}]`),
		PricingTimeZone:  "Asia/Shanghai",
		PricingUTCOffset: "+08:00",
		TimeRangePrices: []biz.CatalogTimeRangePrice{{
			RangeGroupID:    "weekday",
			Name:            "Weekday",
			Weekdays:        []int{1, 2},
			StartMinute:     0,
			EndMinute:       60,
			PricingHeadline: json.RawMessage(`{"input_usd_per_1m":0.100000}`),
			PriceItems:      json.RawMessage(`[]`),
		}},
	}
	got, err := json.Marshal(modelMetadata([]*biz.CatalogModel{model}, map[string][]string{"model-a": {}}))
	if err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "models_metadata.json"))
	if err != nil {
		t.Fatal(err)
	}
	// Normalize object key order without converting JSON numbers to floating point.
	var expected, actual map[string]json.RawMessage
	if err := json.Unmarshal(fixture, &expected); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(got, &actual); err != nil {
		t.Fatal(err)
	}
	var expectedFields, actualFields map[string]json.RawMessage
	if err := json.Unmarshal(expected["model-a"], &expectedFields); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(actual["model-a"], &actualFields); err != nil {
		t.Fatal(err)
	}
	if len(expectedFields) != len(actualFields) {
		t.Fatalf("fields: %s", got)
	}
	for k, want := range expectedFields {
		var a, b bytes.Buffer
		if err := json.Compact(&a, want); err != nil {
			t.Fatal(err)
		}
		if err := json.Compact(&b, actualFields[k]); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(a.Bytes(), b.Bytes()) {
			t.Errorf("%s: got %s want %s", k, b.Bytes(), a.Bytes())
		}
	}
}
