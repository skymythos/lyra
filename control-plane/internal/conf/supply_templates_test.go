package conf

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTemplatesFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "supply_provider_templates.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const validTemplatesYAML = `
templates:
  - key: openai
    name: OpenAI
    icon: openai
    description: { zh-CN: 接入 OpenAI, en-US: Connect to OpenAI }
    base_urls: { openai: https://api.openai.com }
  - key: deepseek
    name: DeepSeek
    description: { zh-CN: 接入 DeepSeek, en-US: Connect to DeepSeek }
    base_urls: { openai: https://api.deepseek.com }
`

func TestLoadSupplyProviderTemplatesAcceptsValidCatalog(t *testing.T) {
	catalog, err := LoadSupplyProviderTemplates(writeTemplatesFile(t, validTemplatesYAML))
	if err != nil {
		t.Fatal(err)
	}
	if len(catalog.Templates) != 2 {
		t.Fatalf("templates = %d", len(catalog.Templates))
	}
	// A missing icon falls back to the template key.
	if catalog.Templates[1].Icon != "deepseek" {
		t.Fatalf("icon fallback = %q", catalog.Templates[1].Icon)
	}
	if catalog.Templates[1].CatalogAutoFetch {
		t.Fatal("catalog_auto_fetch defaults to false")
	}
}

func TestLoadSupplyProviderTemplatesParsesCatalogAutoFetch(t *testing.T) {
	yaml := strings.Replace(validTemplatesYAML,
		"base_urls: { openai: https://api.deepseek.com }",
		"base_urls: { openai: https://api.deepseek.com }\n    catalog_auto_fetch: true", 1)
	catalog, err := LoadSupplyProviderTemplates(writeTemplatesFile(t, yaml))
	if err != nil {
		t.Fatal(err)
	}
	if !catalog.Templates[1].CatalogAutoFetch {
		t.Fatal("catalog_auto_fetch = false, want true")
	}
}

// The shipped template catalog sits next to config.yaml and must always parse;
// this catches typos in protocol families or URLs before deployment.
func TestShippedSupplyProviderTemplatesParse(t *testing.T) {
	catalog, err := LoadSupplyProviderTemplates("../../configs/supply_provider_templates.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var apigo *SupplyProviderTemplate
	for i := range catalog.Templates {
		if catalog.Templates[i].Key == "apigo" {
			apigo = &catalog.Templates[i]
		}
	}
	if apigo == nil {
		t.Fatal("shipped catalog is missing the apigo template")
	}
	for _, family := range []string{"openai", "anthropic", "gemini"} {
		if apigo.BaseURLs[family] == "" {
			t.Fatalf("apigo template is missing the %q base URL", family)
		}
	}
	if !apigo.CatalogAutoFetch {
		t.Fatal("apigo template must opt in to catalog_auto_fetch")
	}
}

func TestLoadSupplyProviderTemplatesRejectsInvalidCatalogs(t *testing.T) {
	tests := []struct {
		name    string
		find    string
		replace string
		wantErr string
	}{
		{name: "duplicate key", find: "key: deepseek", replace: "key: openai", wantErr: "duplicate key"},
		{name: "bad key", find: "key: deepseek", replace: "key: DeepSeek!", wantErr: "must be lowercase"},
		{name: "unknown family", find: "openai: https://api.deepseek.com", replace: "cohere: https://api.deepseek.com", wantErr: "not a known protocol family"},
		{name: "missing scheme", find: "openai: https://api.deepseek.com", replace: "openai: api.deepseek.com", wantErr: "must be an http(s) URL"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			yaml := strings.Replace(validTemplatesYAML, tc.find, tc.replace, 1)
			if _, err := LoadSupplyProviderTemplates(writeTemplatesFile(t, yaml)); err == nil ||
				!strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadSupplyProviderTemplatesRequiresBilingualDescription(t *testing.T) {
	yaml := strings.Replace(validTemplatesYAML, "description: { zh-CN: 接入 DeepSeek, en-US: Connect to DeepSeek }", "description: { zh-CN: 接入 DeepSeek }", 1)
	if _, err := LoadSupplyProviderTemplates(writeTemplatesFile(t, yaml)); err == nil ||
		!strings.Contains(err.Error(), "zh-CN and en-US") {
		t.Fatalf("err = %v", err)
	}
}
