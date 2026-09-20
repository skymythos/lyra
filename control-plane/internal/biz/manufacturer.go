package biz

import (
	"path"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
)

// The manufacturer is the model's original creator ("who made it"), a pure
// catalog/display dimension. It never participates in routing, pricing or
// authorization — those stay on offers and providers. The dictionary itself
// ships as configs/manufacturers.yaml and is injected here at startup.

// Manufacturer sources recorded next to the value. Inferred values are
// refreshed on re-import; manual values are never overwritten.
const (
	ManufacturerSourcePrefix = "prefix"
	ManufacturerSourceRule   = "rule"
	ManufacturerSourceManual = "manual"
)

// ManufacturerRule maps name patterns and upstream id prefixes to a
// manufacturer key. Keys use the console's family presentation spelling
// ("OpenAI", "ApiGo", ...) so logos resolve without a translation layer.
type ManufacturerRule struct {
	Manufacturer string
	Prefixes     []string // lowercase upstream id prefixes, "openai/" style
	Patterns     []string // slug globs matched against the whole name
}

// ManufacturerRulesFromConf adapts the parsed YAML dictionary into the
// inference rule list.
func ManufacturerRulesFromConf(catalog *conf.ManufacturersCatalog) []ManufacturerRule {
	if catalog == nil {
		return nil
	}
	rules := make([]ManufacturerRule, 0, len(catalog.Manufacturers))
	for _, entry := range catalog.Manufacturers {
		rules = append(rules, ManufacturerRule{Manufacturer: entry.Key, Prefixes: entry.Prefixes, Patterns: entry.Patterns})
	}
	return rules
}

// ManufacturerKeys lists the known manufacturer keys for console pickers.
func ManufacturerKeys(rules []ManufacturerRule) []string {
	keys := make([]string, 0, len(rules))
	for _, rule := range rules {
		keys = append(keys, rule.Manufacturer)
	}
	return keys
}

func matchManufacturerPatterns(rules []ManufacturerRule, name string) string {
	for _, rule := range rules {
		for _, pattern := range rule.Patterns {
			if ok, err := path.Match(pattern, name); err == nil && ok {
				return rule.Manufacturer
			}
		}
	}
	return ""
}

func manufacturerForPrefix(rules []ManufacturerRule, prefix string) string {
	for _, rule := range rules {
		for _, candidate := range rule.Prefixes {
			if candidate == prefix {
				return rule.Manufacturer
			}
		}
	}
	return ""
}

// inferManufacturerValue applies the cascade to one name. A "vendor/model"
// id first honors the head vendor, unless the tail names a different
// original manufacturer (an aggregator reselling "apigo/gpt-5" credits
// OpenAI, not Apigo).
func inferManufacturerValue(rules []ManufacturerRule, name string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(name))
	if value == "" {
		return "", ""
	}
	if head, tail, found := strings.Cut(value, "/"); found && tail != "" {
		if manufacturer := matchManufacturerPatterns(rules, tail); manufacturer != "" {
			return manufacturer, ManufacturerSourcePrefix
		}
		if manufacturer := manufacturerForPrefix(rules, head+"/"); manufacturer != "" {
			return manufacturer, ManufacturerSourcePrefix
		}
	}
	if manufacturer := matchManufacturerPatterns(rules, value); manufacturer != "" {
		return manufacturer, ManufacturerSourceRule
	}
	return "", ""
}

// InferManufacturerWith derives the manufacturer for a logical model from
// its slug and its upstream model name. Empty manufacturer means
// "unidentified"; the console surfaces those for an operator to fill in.
func InferManufacturerWith(rules []ManufacturerRule, slug, upstreamModel string) (string, string) {
	for _, name := range []string{upstreamModel, slug} {
		if manufacturer, source := inferManufacturerValue(rules, name); manufacturer != "" {
			return manufacturer, source
		}
	}
	return "", ""
}

// InferManufacturer is the usecase entry point with the injected dictionary.
func (uc *SupplyUsecase) InferManufacturer(slug, upstreamModel string) (string, string) {
	return InferManufacturerWith(uc.manufacturerRules, slug, upstreamModel)
}

// ManufacturerKeys lists the injected dictionary keys.
func (uc *SupplyUsecase) ManufacturerKeys() []string {
	return ManufacturerKeys(uc.manufacturerRules)
}
