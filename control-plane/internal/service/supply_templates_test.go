package service

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
)

func TestProviderTemplateViewProjectsCatalogFields(t *testing.T) {
	view := providerTemplateView(conf.SupplyProviderTemplate{
		Key:         "deepseek",
		Name:        "DeepSeek",
		Icon:        "deepseek",
		Description: map[string]string{"zh-CN": "深度求索", "en-US": "DeepSeek official API"},
		BaseURLs:    map[string]string{"openai": "https://api.deepseek.com"},
		KeyHint:     "sk-...",
		DocsURL:     "https://api-docs.deepseek.com",
	})
	if view["key"] != "deepseek" || view["name"] != "DeepSeek" {
		t.Fatalf("template projection = %#v", view)
	}
	if view["catalog_auto_fetch"] != false {
		t.Fatalf("catalog_auto_fetch must default to false: %#v", view)
	}
	baseURLs, ok := view["base_urls"].(map[string]string)
	if !ok || baseURLs["openai"] != "https://api.deepseek.com" {
		t.Fatalf("template projection base_urls = %#v", view["base_urls"])
	}
	description, ok := view["description"].(map[string]string)
	if !ok || description["zh-CN"] == "" || description["en-US"] == "" {
		t.Fatalf("template projection description = %#v", view["description"])
	}
	for _, field := range []string{"key", "name", "icon", "logo", "description", "base_urls", "key_hint", "docs_url", "catalog_auto_fetch"} {
		if _, ok := view[field]; !ok {
			t.Fatalf("template projection missing %s: %#v", field, view)
		}
	}
	if len(view) != 9 {
		t.Fatalf("template projection exposed unexpected fields: %#v", view)
	}
	optimized := providerTemplateView(conf.SupplyProviderTemplate{
		Key:              "apigo",
		Name:             "Apigo",
		Description:      map[string]string{"zh-CN": "Apigo 官方渠道", "en-US": "Official Apigo channel"},
		BaseURLs:         map[string]string{"openai": "https://api.apigo.ai"},
		CatalogAutoFetch: true,
	})
	if optimized["catalog_auto_fetch"] != true {
		t.Fatalf("catalog_auto_fetch = %#v, want true", optimized["catalog_auto_fetch"])
	}
}

func TestNewSupplyServiceDefaultsEmptyTemplates(t *testing.T) {
	svc := NewSupplyService(nil, nil, nil)
	if svc.templates == nil || len(svc.templates.Templates) != 0 {
		t.Fatalf("nil templates must default to an empty catalog: %#v", svc.templates)
	}
	if svc.manufacturerCatalog == nil || len(svc.manufacturerCatalog.Manufacturers) != 0 {
		t.Fatalf("nil manufacturers must default to an empty catalog: %#v", svc.manufacturerCatalog)
	}
}
