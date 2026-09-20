package biz

import (
	"path/filepath"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
)

// The dictionary under test is the shipped configs/manufacturers.yaml, so
// the assertions document the real inference contract, not a fixture.
func loadManufacturerRules(t *testing.T) []ManufacturerRule {
	t.Helper()
	catalog, err := conf.LoadManufacturers(filepath.Join("..", "..", "configs", "manufacturers.yaml"))
	if err != nil {
		t.Fatalf("load manufacturers.yaml: %v", err)
	}
	return ManufacturerRulesFromConf(catalog)
}

func TestInferManufacturer(t *testing.T) {
	rules := loadManufacturerRules(t)
	cases := []struct {
		name          string
		slug          string
		upstreamModel string
		manufacturer  string
		source        string
	}{
		{"slug pattern", "gpt-4.1", "gpt-4.1", "OpenAI", ManufacturerSourceRule},
		{"upstream wins over slug", "proxy-model", "claude-opus-4-6", "Anthropic", ManufacturerSourceRule},
		{"vendor prefix", "lyra-auto", "apigo/lyra-auto", "ApiGo", ManufacturerSourcePrefix},
		{"aggregator resell credits original vendor", "gpt-5", "apigo/gpt-5", "OpenAI", ManufacturerSourcePrefix},
		{"vendor prefix official", "deepseek-v4-pro", "deepseek/deepseek-v4", "DeepSeek", ManufacturerSourcePrefix},
		{"kimi short slug", "k3-256k", "k3-256k", "Moonshot", ManufacturerSourceRule},
		{"gemini", "gemini-3-pro", "google/gemini-3-pro", "Google", ManufacturerSourcePrefix},
		{"qwen", "qwen3.5-max", "qwen3.5-max", "Qwen", ManufacturerSourceRule},
		{"glm", "glm-5", "glm-5", "Zhipu", ManufacturerSourceRule},
		{"grok", "grok-4", "grok-4", "xAI", ManufacturerSourceRule},
		{"unrelated custom model stays unknown", "e2e-claude", "e2e-claude", "", ""},
		{"opaque name stays unknown", "lyra-omni", "custom-internal-model", "", ""},
		{"empty values", "", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manufacturer, source := InferManufacturerWith(rules, tc.slug, tc.upstreamModel)
			if manufacturer != tc.manufacturer || source != tc.source {
				t.Fatalf("InferManufacturerWith(%q, %q) = (%q, %q), want (%q, %q)",
					tc.slug, tc.upstreamModel, manufacturer, source, tc.manufacturer, tc.source)
			}
		})
	}
}
