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
	Description map[string]string `json:"description" yaml:"description"`
	BaseURLs    map[string]string `json:"base_urls" yaml:"base_urls"`
	KeyHint     string            `json:"key_hint,omitempty" yaml:"key_hint"`
	DocsURL     string            `json:"docs_url,omitempty" yaml:"docs_url"`
}

// SupplyProviderTemplates is the root of configs/supply_provider_templates.yaml.
type SupplyProviderTemplates struct {
	Templates []SupplyProviderTemplate `json:"templates" yaml:"templates"`
}

var supplyProviderTemplateKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

var supplyProviderBaseURLFamilies = map[string]bool{"openai": true, "anthropic": true, "gemini": true}

// LoadSupplyProviderTemplates reads and validates the built-in provider
// template catalog. Structural problems (duplicate keys, unknown base_urls
// families, non-https URLs) fail startup; a template whose base URL host is
// outside the provider upstream allowlist only produces a warning because a
// deployment may legitimately enable a subset of templates.
func LoadSupplyProviderTemplates(path, allowedHosts string) (*SupplyProviderTemplates, []string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read supply provider templates: %w", err)
	}
	var catalog SupplyProviderTemplates
	if err := yaml.Unmarshal(raw, &catalog); err != nil {
		return nil, nil, fmt.Errorf("parse supply provider templates: %w", err)
	}
	warnings, err := catalog.validate(allowedHosts)
	if err != nil {
		return nil, nil, err
	}
	return &catalog, warnings, nil
}

func (c *SupplyProviderTemplates) validate(allowedHosts string) ([]string, error) {
	allowed := map[string]bool{}
	for _, host := range strings.Split(allowedHosts, ",") {
		if host = strings.ToLower(strings.TrimSpace(host)); host != "" {
			allowed[host] = true
		}
	}
	seen := map[string]bool{}
	warnings := []string{}
	for i := range c.Templates {
		t := &c.Templates[i]
		if !supplyProviderTemplateKeyPattern.MatchString(t.Key) {
			return nil, fmt.Errorf("supply provider template %d: key %q must be lowercase letters, digits and dashes, up to 64 chars", i, t.Key)
		}
		if seen[t.Key] {
			return nil, fmt.Errorf("supply provider template %q: duplicate key", t.Key)
		}
		seen[t.Key] = true
		if strings.TrimSpace(t.Name) == "" {
			return nil, fmt.Errorf("supply provider template %q: name is required", t.Key)
		}
		if t.Icon == "" {
			t.Icon = t.Key
		}
		if strings.TrimSpace(t.Description["zh-CN"]) == "" || strings.TrimSpace(t.Description["en-US"]) == "" {
			return nil, fmt.Errorf("supply provider template %q: description requires zh-CN and en-US", t.Key)
		}
		if len(t.BaseURLs) == 0 {
			return nil, fmt.Errorf("supply provider template %q: at least one base_urls entry is required", t.Key)
		}
		for family, raw := range t.BaseURLs {
			if !supplyProviderBaseURLFamilies[family] {
				return nil, fmt.Errorf("supply provider template %q: base_urls key %q is not a known protocol family", t.Key, family)
			}
			host, err := templateHTTPSHost(raw)
			if err != nil {
				return nil, fmt.Errorf("supply provider template %q: base_urls.%s: %w", t.Key, family, err)
			}
			if len(allowed) > 0 && !allowed[strings.ToLower(host)] {
				warnings = append(warnings, fmt.Sprintf("supply provider template %q base_urls.%s host %q is not in provider_upstream_allowed_hosts", t.Key, family, host))
			}
		}
		if t.DocsURL != "" {
			if _, err := templateHTTPSHost(t.DocsURL); err != nil {
				return nil, fmt.Errorf("supply provider template %q: docs_url: %w", t.Key, err)
			}
		}
	}
	return warnings, nil
}

func templateHTTPSHost(raw string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return "", fmt.Errorf("%q must be an https URL", raw)
	}
	return parsed.Hostname(), nil
}
