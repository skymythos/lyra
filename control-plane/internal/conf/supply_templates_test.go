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
	catalog, warnings, err := LoadSupplyProviderTemplates(
		writeTemplatesFile(t, validTemplatesYAML),
		"api.openai.com, api.deepseek.com",
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v", warnings)
	}
	if len(catalog.Templates) != 2 {
		t.Fatalf("templates = %d", len(catalog.Templates))
	}
	// A missing icon falls back to the template key.
	if catalog.Templates[1].Icon != "deepseek" {
		t.Fatalf("icon fallback = %q", catalog.Templates[1].Icon)
	}
}

func TestLoadSupplyProviderTemplatesWarnsForHostOutsideAllowlist(t *testing.T) {
	_, warnings, err := LoadSupplyProviderTemplates(writeTemplatesFile(t, validTemplatesYAML), "api.openai.com")
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "api.deepseek.com") {
		t.Fatalf("warnings = %v", warnings)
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
		{name: "plain http", find: "openai: https://api.deepseek.com", replace: "openai: http://api.deepseek.com", wantErr: "must be an https URL"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			yaml := strings.Replace(validTemplatesYAML, tc.find, tc.replace, 1)
			if _, _, err := LoadSupplyProviderTemplates(writeTemplatesFile(t, yaml), ""); err == nil ||
				!strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadSupplyProviderTemplatesRequiresBilingualDescription(t *testing.T) {
	yaml := strings.Replace(validTemplatesYAML, "description: { zh-CN: 接入 DeepSeek, en-US: Connect to DeepSeek }", "description: { zh-CN: 接入 DeepSeek }", 1)
	if _, _, err := LoadSupplyProviderTemplates(writeTemplatesFile(t, yaml), ""); err == nil ||
		!strings.Contains(err.Error(), "zh-CN and en-US") {
		t.Fatalf("err = %v", err)
	}
}
