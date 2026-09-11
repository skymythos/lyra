package data

import "testing"

func TestSupplyBaseURLForProtocolDoesNotFallbackWhenCanonicalMapExists(t *testing.T) {
	provider := SupplyProvider{
		Protocol: "openai",
		BaseURL:  "https://legacy-openai.example.com",
		BaseURLs: supplyBaseURLsJSON(map[string]string{"anthropic": "https://anthropic.example.com"}),
	}
	if got := supplyBaseURLForProtocol(provider, "openai_responses"); got != "" {
		t.Fatalf("OpenAI URL = %q, want empty canonical result", got)
	}
	if got := supplyBaseURLForProtocol(provider, "anthropic_messages"); got != "https://anthropic.example.com" {
		t.Fatalf("Anthropic URL = %q", got)
	}
}
