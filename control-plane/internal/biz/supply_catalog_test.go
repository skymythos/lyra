package biz

import (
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
	if models[1].InputPrice != nil || !strings.Contains(string(models[1].RawPricing), "00:00") {
		t.Fatalf("time-dependent pricing must require review: %+v", models[1])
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
