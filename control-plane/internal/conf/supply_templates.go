package conf

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// SupplyProviderTemplate is one built-in provider preset served to the console.
// The key is written to supply_providers.vendor when a provider is created
// from the template.
type SupplyProviderTemplate struct {
	Key         string            `json:"key" yaml:"key"`
	Name        string            `json:"name" yaml:"name"`
	Icon        string            `json:"icon" yaml:"icon"`
	Logo        string            `json:"logo,omitempty" yaml:"logo"`
	Description map[string]string `json:"description" yaml:"description"`
	BaseURLs    map[string]string `json:"base_urls" yaml:"base_urls"`
	KeyHint     string            `json:"key_hint,omitempty" yaml:"key_hint"`
	DocsURL     string            `json:"docs_url,omitempty" yaml:"docs_url"`
	// CatalogAutoFetch marks first-party presets whose /models endpoint serves
	// inline prices; the console fetches the catalog as soon as the API key is
	// filled instead of waiting for the manual fetch button.
	CatalogAutoFetch bool `json:"catalog_auto_fetch,omitempty" yaml:"catalog_auto_fetch"`
}

// SupplyProviderTemplates is the root of configs/supply_provider_templates.yaml.
type SupplyProviderTemplates struct {
	Templates []SupplyProviderTemplate `json:"templates" yaml:"templates"`
}

var supplyProviderTemplateKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

var supplyProviderBaseURLFamilies = map[string]bool{"openai": true, "anthropic": true, "gemini": true}

// LoadSupplyProviderTemplates reads and validates the built-in provider
// template catalog. Structural problems (duplicate keys, unknown base_urls
// families, malformed URLs) fail startup.
func LoadSupplyProviderTemplates(path string) (*SupplyProviderTemplates, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read supply provider templates: %w", err)
	}
	var catalog SupplyProviderTemplates
	if err := yaml.Unmarshal(raw, &catalog); err != nil {
		return nil, fmt.Errorf("parse supply provider templates: %w", err)
	}
	if err := catalog.validate(); err != nil {
		return nil, err
	}
	return &catalog, nil
}

func (c *SupplyProviderTemplates) validate() error {
	seen := map[string]bool{}
	for i := range c.Templates {
		t := &c.Templates[i]
		if !supplyProviderTemplateKeyPattern.MatchString(t.Key) {
			return fmt.Errorf("supply provider template %d: key %q must be lowercase letters, digits and dashes, up to 64 chars", i, t.Key)
		}
		if seen[t.Key] {
			return fmt.Errorf("supply provider template %q: duplicate key", t.Key)
		}
		seen[t.Key] = true
		if strings.TrimSpace(t.Name) == "" {
			return fmt.Errorf("supply provider template %q: name is required", t.Key)
		}
		if t.Icon == "" {
			t.Icon = t.Key
		}
		// Logos are console-static asset paths (/vendors/xxx.svg); absolute
		// URLs are rejected so the preset catalog cannot point clients at
		// third-party hosts.
		if t.Logo != "" && !strings.HasPrefix(t.Logo, "/") {
			return fmt.Errorf("supply provider template %q: logo must be a site-relative path starting with /", t.Key)
		}
		if strings.TrimSpace(t.Description["zh-CN"]) == "" || strings.TrimSpace(t.Description["en-US"]) == "" {
			return fmt.Errorf("supply provider template %q: description requires zh-CN and en-US", t.Key)
		}
		if len(t.BaseURLs) == 0 {
			return fmt.Errorf("supply provider template %q: at least one base_urls entry is required", t.Key)
		}
		for family, raw := range t.BaseURLs {
			if !supplyProviderBaseURLFamilies[family] {
				return fmt.Errorf("supply provider template %q: base_urls key %q is not a known protocol family", t.Key, family)
			}
			if _, err := templateBaseURLHost(raw); err != nil {
				return fmt.Errorf("supply provider template %q: base_urls.%s: %w", t.Key, family, err)
			}
		}
		if t.DocsURL != "" {
			if _, err := templateBaseURLHost(t.DocsURL); err != nil {
				return fmt.Errorf("supply provider template %q: docs_url: %w", t.Key, err)
			}
		}
	}
	return nil
}

func templateBaseURLHost(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("%q must be an http(s) URL", raw)
	}
	return parsed.Hostname(), nil
}
