package data

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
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
