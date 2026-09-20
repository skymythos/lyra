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
	// BalanceQuery declares an upstream endpoint that reports the provider-side
	// account balance; the console shows a refresh affordance on the balance
	// field for templates that define it.
	BalanceQuery *SupplyTemplateBalanceQuery `json:"balance_query,omitempty" yaml:"balance_query"`
}

// SupplyTemplateBalanceQuery is the template-declared upstream balance probe.
type SupplyTemplateBalanceQuery struct {
	// Path is appended to the provider base URL, e.g. /user/balance.
	Path string `json:"path" yaml:"path"`
	// Style selects the response parser, e.g. deepseek.
	Style string `json:"style" yaml:"style"`
	// Currency declares the account currency for endpoints whose response
	// does not report one (moonshot). Parsers that self-report currency
	// (deepseek) ignore this field.
	Currency string `json:"currency,omitempty" yaml:"currency"`
}

// supplyTemplateBalanceStyles lists the response parsers the control plane
// knows how to decode; adding a vendor means adding a parser plus an entry
// here.
var supplyTemplateBalanceStyles = map[string]bool{
	"deepseek":    true,
	"moonshot":    true,
	"stepfun":     true,
	"siliconflow": true,
	"openrouter":  true,
}

var supplyTemplateBalanceCurrencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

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
		if t.BalanceQuery != nil {
			// Path must stay a plain absolute path so the probe URL is always
			// base URL + path with no way to redirect to another origin.
			if !strings.HasPrefix(t.BalanceQuery.Path, "/") || strings.ContainsAny(t.BalanceQuery.Path, "?#") || strings.Contains(t.BalanceQuery.Path, "//") {
				return fmt.Errorf("supply provider template %q: balance_query.path must be a plain absolute path", t.Key)
			}
			if !supplyTemplateBalanceStyles[t.BalanceQuery.Style] {
				return fmt.Errorf("supply provider template %q: balance_query.style %q is not a known parser", t.Key, t.BalanceQuery.Style)
			}
			if t.BalanceQuery.Currency != "" && !supplyTemplateBalanceCurrencyPattern.MatchString(t.BalanceQuery.Currency) {
				return fmt.Errorf("supply provider template %q: balance_query.currency must be a 3-letter ISO code", t.Key)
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
