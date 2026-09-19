package biz

import (
	"path"
	"strings"
)

// The manufacturer is the model's original creator ("who made it"), a pure
// catalog/display dimension. It never participates in routing, pricing or
// authorization — those stay on offers and providers.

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

var manufacturerRules = []ManufacturerRule{
	{Manufacturer: "OpenAI", Prefixes: []string{"openai/"}, Patterns: []string{"gpt-*", "o1*", "o3*", "o4*", "chatgpt-*", "codex*", "text-embedding-*", "dall-e-*", "whisper-*", "sora-*"}},
	{Manufacturer: "Anthropic", Prefixes: []string{"anthropic/"}, Patterns: []string{"claude-*"}},
	{Manufacturer: "Google", Prefixes: []string{"google/"}, Patterns: []string{"gemini-*", "gemma-*", "palm-*"}},
	{Manufacturer: "DeepSeek", Prefixes: []string{"deepseek/"}, Patterns: []string{"deepseek*", "ds-r*"}},
	{Manufacturer: "Moonshot", Prefixes: []string{"moonshot/"}, Patterns: []string{"kimi*", "k3*", "k1*"}},
	{Manufacturer: "Alibaba", Prefixes: []string{"alibaba/", "qwen/"}, Patterns: []string{"qwen*", "qwq*", "qvq*"}},
	{Manufacturer: "Zhipu", Prefixes: []string{"zhipu/", "glm/"}, Patterns: []string{"glm-*"}},
	{Manufacturer: "xAI", Prefixes: []string{"xai/", "grok/"}, Patterns: []string{"grok-*"}},
	{Manufacturer: "Meta", Prefixes: []string{"meta/"}, Patterns: []string{"llama-*", "codellama-*"}},
	{Manufacturer: "Mistral", Prefixes: []string{"mistral/"}, Patterns: []string{"mistral*", "mixtral*", "magistral*", "devstral*", "pixtral*"}},
	{Manufacturer: "MiniMax", Prefixes: []string{"minimax/"}, Patterns: []string{"minimax-*", "abab*"}},
	{Manufacturer: "ByteDance", Prefixes: []string{"bytedance/", "doubao/"}, Patterns: []string{"doubao-*"}},
	{Manufacturer: "Baidu", Prefixes: []string{"baidu/"}, Patterns: []string{"ernie-*"}},
	{Manufacturer: "Tencent", Prefixes: []string{"tencent/"}, Patterns: []string{"hunyuan-*"}},
	{Manufacturer: "Microsoft", Prefixes: []string{"microsoft/", "azure/"}, Patterns: []string{"phi-*"}},
	{Manufacturer: "ApiGo", Prefixes: []string{"apigo/"}},
}

// Manufacturers lists the known manufacturer keys for console pickers.
func Manufacturers() []string {
	keys := make([]string, 0, len(manufacturerRules))
	for _, rule := range manufacturerRules {
		keys = append(keys, rule.Manufacturer)
	}
	return keys
}

func matchManufacturerPatterns(name string) string {
	for _, rule := range manufacturerRules {
		for _, pattern := range rule.Patterns {
			if ok, err := path.Match(pattern, name); err == nil && ok {
				return rule.Manufacturer
			}
		}
	}
	return ""
}

func manufacturerForPrefix(prefix string) string {
	for _, rule := range manufacturerRules {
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
func inferManufacturerValue(name string) (string, string) {
	value := strings.ToLower(strings.TrimSpace(name))
	if value == "" {
		return "", ""
	}
	if head, tail, found := strings.Cut(value, "/"); found && tail != "" {
		if manufacturer := matchManufacturerPatterns(tail); manufacturer != "" {
			return manufacturer, ManufacturerSourcePrefix
		}
		if manufacturer := manufacturerForPrefix(head + "/"); manufacturer != "" {
			return manufacturer, ManufacturerSourcePrefix
		}
	}
	if manufacturer := matchManufacturerPatterns(value); manufacturer != "" {
		return manufacturer, ManufacturerSourceRule
	}
	return "", ""
}

// InferManufacturer derives the manufacturer for a logical model from its
// slug and its upstream model name. Empty manufacturer means "unidentified";
// the console surfaces those for an operator to fill in.
func InferManufacturer(slug, upstreamModel string) (string, string) {
	for _, name := range []string{upstreamModel, slug} {
		if manufacturer, source := inferManufacturerValue(name); manufacturer != "" {
			return manufacturer, source
		}
	}
	return "", ""
}
