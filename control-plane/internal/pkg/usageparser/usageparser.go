// Package usageparser normalises the per-family usage blob that llm-gateway
// sends in `POST /inner/api/v1/gateway/usage/report` (Discussion #36 §4.1).
// Gateway forwards each provider's native usage object verbatim; parsing +
// pricing happens here so provider additions are absorbed without a gateway
// change.
package usageparser

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Family identifies the provider format of the token_detail.usage object.
type Family string

const (
	FamilyAnthropic      Family = "anthropic"
	FamilyOpenAI         Family = "openai"
	FamilyGemini         Family = "gemini"
	FamilyTypeSafe       Family = "typesafe"
	maxExactFloatInteger        = float64(1 << 53)
)

const maxInt = int(^uint(0) >> 1)

// TokenCounts is the flattened per-request token breakdown used for cost
// computation and for the persisted usage record. Unset fields are 0.
type TokenCounts struct {
	InputTokens         int
	OutputTokens        int
	CachedTokens        int // cache-hit input tokens (billed at cached_input rate if catalog has one)
	CacheWriteTokens    int // OpenAI cache writes, included in the provider's input total
	ReasoningTokens     int // OpenAI o-series / Gemini thoughts — model reasoning rate, falling back to output
	CacheWrite5mTokens  int // Anthropic ephemeral 5m — separate rate in catalog if configured
	CacheWrite1hTokens  int // Anthropic ephemeral 1h
	CacheWrite30mTokens int // OpenAI Responses cache write TTL detail, included in CacheWriteTokens
	CacheWrite12hTokens int // OpenAI Responses cache write TTL detail, included in CacheWriteTokens
	InputAudioTokens    int // subset of InputTokens with a modality-specific rate
	OutputAudioTokens   int // subset of OutputTokens with a modality-specific rate
	InputImageTokens    int // subset of InputTokens with a modality-specific rate
	OutputImageTokens   int // subset of OutputTokens with a modality-specific rate
	CachedOutputTokens  int // cached output tokens, disjoint from OutputTokens
	PricingIssue        string
}

// Parse dispatches by family and returns disjoint billable buckets. Unknown
// families and ambiguous cached multimodal usage fail closed via PricingIssue.
func Parse(family Family, usage map[string]any) TokenCounts {
	switch family {
	case FamilyAnthropic:
		return parseAnthropic(usage)
	case FamilyOpenAI:
		return parseOpenAI(usage)
	case FamilyGemini:
		return parseGemini(usage)
	case FamilyTypeSafe:
		return parseTypeSafe(usage)
	default:
		return TokenCounts{PricingIssue: "unknown usage family"}
	}
}

// TypeSafe System One currently publishes exactly two native usage counters.
// Missing or unfamiliar fields must remain unpriced until their semantics are known.
func parseTypeSafe(usage map[string]any) TokenCounts {
	if len(usage) != 2 {
		return TokenCounts{PricingIssue: "TypeSafe usage requires exactly input_tokens and output_tokens"}
	}
	inputRaw, inputOK := usage["input_tokens"]
	outputRaw, outputOK := usage["output_tokens"]
	if !inputOK || !outputOK {
		return TokenCounts{PricingIssue: "TypeSafe usage is missing native token counters"}
	}
	for _, value := range []any{inputRaw, outputRaw} {
		if _, stringValue := value.(string); stringValue {
			return TokenCounts{PricingIssue: "TypeSafe token counters must be JSON numbers"}
		}
	}
	input, validInput := exactNonNegativeInt(inputRaw)
	output, validOutput := exactNonNegativeInt(outputRaw)
	if !validInput || !validOutput {
		return TokenCounts{PricingIssue: "TypeSafe token counters must be non-negative integers"}
	}
	reader := tokenReader{}
	return reader.finish(TokenCounts{InputTokens: input, OutputTokens: output})
}

func parseAnthropic(u map[string]any) TokenCounts {
	reader := tokenReader{}
	cacheWriteTotal := reader.readInt(u, "cache_creation_input_tokens")
	cacheWrite5m := cacheWriteTotal
	cacheWrite1h := 0
	if creation, ok := readFirstMap(u, "cache_creation"); ok {
		// The native Messages usage object reports cache_creation_input_tokens
		// as the total and exposes the disjoint TTL buckets here.
		cacheWrite5m = reader.readFirstInt(creation, "ephemeral_5m_input_tokens")
		cacheWrite1h = reader.readFirstInt(creation, "ephemeral_1h_input_tokens")
	} else if legacy1h := reader.readInt(u, "cache_creation_input_1h_tokens"); legacy1h > 0 {
		// Compatibility with the retired flat gateway report. Its creation
		// field was also a total, so 5m is the remainder rather than the total.
		cacheWrite1h = legacy1h
		cacheWrite5m = clampNonNeg(cacheWriteTotal - legacy1h)
	}
	return reader.finish(TokenCounts{
		InputTokens:        reader.readInt(u, "input_tokens"),
		OutputTokens:       reader.readInt(u, "output_tokens"),
		CachedTokens:       reader.readInt(u, "cache_read_input_tokens"),
		CacheWrite5mTokens: cacheWrite5m,
		CacheWrite1hTokens: cacheWrite1h,
	})
}

func parseOpenAI(u map[string]any) TokenCounts {
	reader := tokenReader{}
	// Chat Completions uses prompt/completion while the Responses API uses
	// input/output. Gateway forwards the provider-native object unchanged, so
	// Platform owns this dialect selection and all pricing normalisation.
	prompt := reader.readFirstInt(u, "prompt_tokens", "input_tokens")
	completion := reader.readFirstInt(u, "completion_tokens", "output_tokens")
	if _, present := u["total_tokens"]; present {
		total := reader.readInt(u, "total_tokens")
		expected, ok := sumNonNegativeInts(prompt, completion)
		if !ok || total != expected {
			reader.fail("total_tokens does not match input and output tokens")
		}
	}
	var cached, cacheWrite, cacheWrite30m, cacheWrite12h, reasoning, inputAudio, outputAudio, inputImage, outputImage int
	pricingIssue := ""
	if details, ok := readFirstMap(u, "prompt_tokens_details", "input_tokens_details", "input_token_details"); ok {
		cached = reader.readInt(details, "cached_tokens")
		cacheWrite = reader.readInt(details, "cache_write_tokens")
		if ttl, ok := readFirstMap(details, "cache_write_tokens_details"); ok {
			cacheWrite30m = reader.readInt(ttl, "ttl_30m_tokens")
			cacheWrite12h = reader.readInt(ttl, "ttl_12h_tokens")
		}
		inputAudio = reader.readInt(details, "audio_tokens")
		inputImage = reader.readInt(details, "image_tokens")
		if cached > 0 && (inputAudio > 0 || inputImage > 0) {
			if cachedDetails, ok := readFirstMap(details, "cached_tokens_details"); ok {
				inputAudio = clampNonNeg(inputAudio - reader.readInt(cachedDetails, "audio_tokens"))
				inputImage = clampNonNeg(inputImage - reader.readInt(cachedDetails, "image_tokens"))
			} else {
				pricingIssue = "cached multimodal input has no cached_tokens_details breakdown"
			}
		}
	}
	if details, ok := readFirstMap(u, "completion_tokens_details", "output_tokens_details", "output_token_details"); ok {
		reasoning = reader.readInt(details, "reasoning_tokens")
		outputAudio = reader.readInt(details, "audio_tokens")
		outputImage = reader.readInt(details, "image_tokens")
	}
	ordinaryInput := clampNonNeg(prompt - cached)
	if cached > prompt || cacheWrite > prompt-cached || reasoning > completion {
		pricingIssue = "cache or reasoning tokens exceed the reported total"
		ordinaryInput = 0
	} else if cacheWrite > 0 {
		ordinaryInput = prompt - cached - cacheWrite
	}
	// OpenAI reports prompt_tokens INCLUSIVE of cached, and completion_tokens
	// INCLUSIVE of reasoning. Subtract so each bucket is disjoint and priced
	// exactly once (cached at cached_input rate, reasoning at output rate).
	return reader.finish(TokenCounts{
		InputTokens:         ordinaryInput,
		OutputTokens:        clampNonNeg(completion - reasoning),
		CachedTokens:        cached,
		CacheWriteTokens:    cacheWrite,
		CacheWrite30mTokens: cacheWrite30m,
		CacheWrite12hTokens: cacheWrite12h,
		ReasoningTokens:     reasoning,
		InputAudioTokens:    inputAudio,
		OutputAudioTokens:   outputAudio,
		InputImageTokens:    inputImage,
		OutputImageTokens:   outputImage,
		PricingIssue:        pricingIssue,
	})
}

func readFirstMap(m map[string]any, keys ...string) (map[string]any, bool) {
	for _, key := range keys {
		if value, ok := m[key].(map[string]any); ok {
			return value, true
		}
	}
	return nil, false
}

func readFirstSlice(m map[string]any, keys ...string) []any {
	for _, key := range keys {
		if value, ok := m[key].([]any); ok {
			return value
		}
	}
	return nil
}

func (r *tokenReader) modalityTokens(items []any, modality string) int {
	total := 0
	for _, item := range items {
		row, ok := item.(map[string]any)
		if !ok || !strings.EqualFold(readString(row, "modality"), modality) {
			continue
		}
		total = r.add(total, r.readFirstInt(row, "tokenCount", "token_count"), "modality token total")
	}
	return total
}

func readString(m map[string]any, key string) string {
	value, _ := m[key].(string)
	return value
}

func parseGemini(u map[string]any) TokenCounts {
	reader := tokenReader{}
	prompt := reader.readFirstInt(u, "promptTokenCount", "prompt_token_count")
	cached := reader.readFirstInt(u, "cachedContentTokenCount", "cached_content_token_count")
	toolUse := reader.readFirstInt(u, "toolUsePromptTokenCount", "tool_use_prompt_token_count")
	promptDetails := readFirstSlice(u, "promptTokensDetails", "prompt_tokens_details")
	cacheDetails := readFirstSlice(u, "cacheTokensDetails", "cache_tokens_details")
	outputDetails := readFirstSlice(u, "candidatesTokensDetails", "candidates_tokens_details")
	toolDetails := readFirstSlice(u, "toolUsePromptTokensDetails", "tool_use_prompt_tokens_details")
	pricingIssue := ""
	if cached > 0 && len(promptDetails) > 0 && len(cacheDetails) == 0 {
		pricingIssue = "cached multimodal input has no cacheTokensDetails breakdown"
	}
	promptAudio := reader.modalityTokens(promptDetails, "audio")
	cacheAudio := reader.modalityTokens(cacheDetails, "audio")
	toolAudio := reader.modalityTokens(toolDetails, "audio")
	promptImage := reader.modalityTokens(promptDetails, "image")
	cacheImage := reader.modalityTokens(cacheDetails, "image")
	toolImage := reader.modalityTokens(toolDetails, "image")
	return reader.finish(TokenCounts{
		// promptTokenCount includes cached content. Tool-use prompt tokens are
		// reported separately and are billed as ordinary input.
		InputTokens:       reader.add(clampNonNeg(prompt-cached), toolUse, "input token total"),
		OutputTokens:      reader.readFirstInt(u, "candidatesTokenCount", "candidates_token_count"),
		CachedTokens:      cached,
		ReasoningTokens:   reader.readFirstInt(u, "thoughtsTokenCount", "thoughts_token_count"),
		InputAudioTokens:  reader.add(clampNonNeg(promptAudio-cacheAudio), toolAudio, "input audio token total"),
		OutputAudioTokens: reader.modalityTokens(outputDetails, "audio"),
		InputImageTokens:  reader.add(clampNonNeg(promptImage-cacheImage), toolImage, "input image token total"),
		OutputImageTokens: reader.modalityTokens(outputDetails, "image"),
		PricingIssue:      pricingIssue,
	})
}

func clampNonNeg(n int) int {
	if n < 0 {
		return 0
	}
	return n
}

type tokenReader struct {
	issue string
}

func (r *tokenReader) readFirstInt(m map[string]any, keys ...string) int {
	for _, key := range keys {
		if _, ok := m[key]; ok {
			return r.readInt(m, key)
		}
	}
	return 0
}

func (r *tokenReader) readInt(m map[string]any, key string) int {
	v, ok := m[key]
	if !ok {
		return 0
	}
	value, valid := exactNonNegativeInt(v)
	if !valid {
		r.fail(fmt.Sprintf("token count %q must be a non-negative integer within int range", key))
		return 0
	}
	return value
}

func exactNonNegativeInt(v any) (int, bool) {
	switch t := v.(type) {
	case json.Number:
		return parseTokenDigits(t.String())
	case float64:
		if math.IsNaN(t) || math.IsInf(t, 0) || t < 0 || math.Trunc(t) != t || t > maxExactFloatInteger {
			return 0, false
		}
		value := int(t)
		return value, float64(value) == t
	case int:
		return t, t >= 0
	case int64:
		if t < 0 || uint64(t) > uint64(maxInt) {
			return 0, false
		}
		return int(t), true
	case uint:
		if uint64(t) > uint64(maxInt) {
			return 0, false
		}
		return int(t), true
	case uint64:
		if t > uint64(maxInt) {
			return 0, false
		}
		return int(t), true
	case string:
		// Some providers stringify token counts. Keep this compatibility shape,
		// but validate it exactly instead of accumulating into an overflowing int.
		return parseTokenDigits(t)
	}
	return 0, false
}

func parseTokenDigits(raw string) (int, bool) {
	if raw == "" {
		return 0, false
	}
	for _, digit := range raw {
		if digit < '0' || digit > '9' {
			return 0, false
		}
	}
	value, err := strconv.ParseUint(raw, 10, strconv.IntSize)
	if err != nil || value > uint64(maxInt) {
		return 0, false
	}
	return int(value), true
}

func (r *tokenReader) add(left, right int, label string) int {
	value, ok := sumNonNegativeInts(left, right)
	if !ok {
		r.fail(label + " overflows int")
		return maxInt
	}
	return value
}

func (r *tokenReader) finish(tc TokenCounts) TokenCounts {
	if _, ok := sumNonNegativeInts(
		tc.InputTokens, tc.OutputTokens, tc.CachedTokens, tc.ReasoningTokens,
		tc.CacheWriteTokens, tc.CacheWrite5mTokens, tc.CacheWrite1hTokens, tc.CachedOutputTokens,
	); !ok {
		r.fail("billable token total overflows int")
	}
	if _, ok := sumNonNegativeInts(tc.InputTokens, tc.CachedTokens, tc.CacheWriteTokens, tc.CacheWrite5mTokens, tc.CacheWrite1hTokens); !ok {
		r.fail("prompt token total overflows int")
	}
	if _, ok := sumNonNegativeInts(tc.InputAudioTokens, tc.InputImageTokens); !ok {
		r.fail("input modality token total overflows int")
	}
	if _, ok := sumNonNegativeInts(tc.OutputAudioTokens, tc.OutputImageTokens); !ok {
		r.fail("output modality token total overflows int")
	}
	if r.issue != "" {
		tc.PricingIssue = r.issue
	}
	return tc
}

func (r *tokenReader) fail(issue string) {
	if r.issue == "" {
		r.issue = issue
	}
}

func sumNonNegativeInts(values ...int) (int, bool) {
	total := 0
	for _, value := range values {
		if value < 0 || value > maxInt-total {
			return maxInt, false
		}
		total += value
	}
	return total, true
}
