package usageparser

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	cases := []struct {
		name   string
		family Family
		usage  map[string]any
		want   TokenCounts
	}{
		{
			// Anthropic buckets are already disjoint: input_tokens excludes
			// cache_read/cache_creation, output_tokens stands alone.
			name:   "anthropic full",
			family: FamilyAnthropic,
			usage: map[string]any{
				"input_tokens":                   float64(1000),
				"output_tokens":                  float64(500),
				"cache_read_input_tokens":        float64(200),
				"cache_creation_input_tokens":    float64(50),
				"cache_creation_input_1h_tokens": float64(10),
			},
			want: TokenCounts{
				InputTokens:        1000,
				OutputTokens:       500,
				CachedTokens:       200,
				CacheWrite5mTokens: 40,
				CacheWrite1hTokens: 10,
			},
		},
		{
			// Anthropic reports cache_creation_input_tokens as the total cache
			// write count. The nested cache_creation object is the authoritative
			// TTL breakdown, so the total must not be charged a second time.
			name:   "anthropic cache creation ttl breakdown",
			family: FamilyAnthropic,
			usage: map[string]any{
				"input_tokens":                float64(1000),
				"output_tokens":               float64(500),
				"cache_read_input_tokens":     float64(200),
				"cache_creation_input_tokens": float64(150),
				"cache_creation": map[string]any{
					"ephemeral_5m_input_tokens": float64(50),
					"ephemeral_1h_input_tokens": float64(100),
				},
			},
			want: TokenCounts{
				InputTokens:        1000,
				OutputTokens:       500,
				CachedTokens:       200,
				CacheWrite5mTokens: 50,
				CacheWrite1hTokens: 100,
			},
		},
		{
			// Legacy gateway reports carried the total plus a flat 1h count.
			// Derive the 5m remainder so the two billed buckets stay disjoint.
			name:   "anthropic legacy flat 1h breakdown",
			family: FamilyAnthropic,
			usage: map[string]any{
				"cache_creation_input_tokens":    float64(150),
				"cache_creation_input_1h_tokens": float64(100),
			},
			want: TokenCounts{CacheWrite5mTokens: 50, CacheWrite1hTokens: 100},
		},
		{
			// OpenAI prompt_tokens is INCLUSIVE of cached; completion_tokens is
			// INCLUSIVE of reasoning. Parser must subtract so nothing is double
			// priced: net input 1000-200=800, net output 500-120=380.
			name:   "openai cached+reasoning subtracted",
			family: FamilyOpenAI,
			usage: map[string]any{
				"prompt_tokens":     float64(1000),
				"completion_tokens": float64(500),
				"prompt_tokens_details": map[string]any{
					"cached_tokens": float64(200),
				},
				"completion_tokens_details": map[string]any{
					"reasoning_tokens": float64(120),
				},
			},
			want: TokenCounts{
				InputTokens:     800,
				OutputTokens:    380,
				CachedTokens:    200,
				ReasoningTokens: 120,
			},
		},
		{
			name:   "openai audio and cached output details",
			family: FamilyOpenAI,
			usage: map[string]any{
				"prompt_tokens":     float64(1000),
				"completion_tokens": float64(500),
				"prompt_tokens_details": map[string]any{
					"cached_tokens": float64(200),
					"audio_tokens":  float64(300),
					"image_tokens":  float64(100),
					"cached_tokens_details": map[string]any{
						"audio_tokens": float64(50),
						"image_tokens": float64(25),
					},
				},
				"completion_tokens_details": map[string]any{
					"reasoning_tokens": float64(100),
					"audio_tokens":     float64(150),
					"image_tokens":     float64(50),
				},
			},
			want: TokenCounts{
				InputTokens:       800,
				OutputTokens:      400,
				CachedTokens:      200,
				ReasoningTokens:   100,
				InputAudioTokens:  250,
				OutputAudioTokens: 150,
				InputImageTokens:  75,
				OutputImageTokens: 50,
			},
		},
		{
			name:   "openai no details",
			family: FamilyOpenAI,
			usage: map[string]any{
				"prompt_tokens":     float64(300),
				"completion_tokens": float64(90),
			},
			want: TokenCounts{InputTokens: 300, OutputTokens: 90},
		},
		{
			// OpenAI Responses API uses input/output names instead of the
			// Chat Completions prompt/completion names. Totals remain inclusive
			// of cached/reasoning buckets and must be made disjoint here.
			name:   "openai responses native usage",
			family: FamilyOpenAI,
			usage: map[string]any{
				"input_tokens":  float64(1449),
				"output_tokens": float64(25),
				"input_tokens_details": map[string]any{
					"cached_tokens": float64(384),
				},
				"output_tokens_details": map[string]any{
					"reasoning_tokens": float64(12),
				},
			},
			want: TokenCounts{
				InputTokens:     1065,
				OutputTokens:    13,
				CachedTokens:    384,
				ReasoningTokens: 12,
			},
		},
		{
			// Defensive: cached larger than prompt must not go negative.
			name:   "openai cached exceeds prompt clamps to zero",
			family: FamilyOpenAI,
			usage: map[string]any{
				"prompt_tokens":     float64(100),
				"completion_tokens": float64(50),
				"prompt_tokens_details": map[string]any{
					"cached_tokens": float64(150),
				},
			},
			want: TokenCounts{InputTokens: 0, OutputTokens: 50, CachedTokens: 150},
		},
		{
			name:   "unknown family is zero",
			family: Family("mystery"),
			usage:  map[string]any{"prompt_tokens": float64(999)},
			want:   TokenCounts{PricingIssue: "unknown usage family"},
		},
		{
			// Gemini promptTokenCount includes cachedContentTokenCount. Subtract
			// the cached bucket so it is priced exactly once at the cache rate.
			name:   "gemini native snake aliases with disjoint cache",
			family: FamilyGemini,
			usage: map[string]any{
				"prompt_token_count":          float64(100),
				"candidates_token_count":      float64(20),
				"cached_content_token_count":  float64(30),
				"thoughts_token_count":        float64(5),
				"tool_use_prompt_token_count": float64(10),
			},
			want: TokenCounts{InputTokens: 80, OutputTokens: 20, CachedTokens: 30, ReasoningTokens: 5},
		},
		{
			name:   "gemini modality details exclude cached modalities",
			family: FamilyGemini,
			usage: map[string]any{
				"promptTokenCount":        float64(100),
				"cachedContentTokenCount": float64(30),
				"toolUsePromptTokenCount": float64(10),
				"candidatesTokenCount":    float64(20),
				"promptTokensDetails": []any{
					map[string]any{"modality": "AUDIO", "tokenCount": float64(40)},
					map[string]any{"modality": "IMAGE", "tokenCount": float64(20)},
				},
				"cacheTokensDetails": []any{
					map[string]any{"modality": "AUDIO", "tokenCount": float64(10)},
					map[string]any{"modality": "IMAGE", "tokenCount": float64(5)},
				},
				"candidatesTokensDetails": []any{
					map[string]any{"modality": "AUDIO", "tokenCount": float64(8)},
					map[string]any{"modality": "IMAGE", "tokenCount": float64(2)},
				},
				"toolUsePromptTokensDetails": []any{
					map[string]any{"modality": "AUDIO", "tokenCount": float64(6)},
					map[string]any{"modality": "IMAGE", "tokenCount": float64(4)},
				},
			},
			want: TokenCounts{
				InputTokens:       80,
				OutputTokens:      20,
				CachedTokens:      30,
				InputAudioTokens:  36,
				OutputAudioTokens: 8,
				InputImageTokens:  19,
				OutputImageTokens: 2,
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Parse(c.family, c.usage)
			if got != c.want {
				t.Fatalf("Parse(%s) = %+v, want %+v", c.family, got, c.want)
			}
		})
	}
}

// readInt tolerates the JSON number / int / stringified-number shapes providers
// use for token counts.
func TestReadInt(t *testing.T) {
	reader := tokenReader{}
	m := map[string]any{
		"f":   float64(42),
		"i":   7,
		"i64": int64(9),
		"str": "1234",
	}
	checks := map[string]int{"f": 42, "i": 7, "i64": 9, "str": 1234, "absent": 0}
	for key, want := range checks {
		if got := reader.readInt(m, key); got != want {
			t.Errorf("readInt(%q) = %d, want %d", key, got, want)
		}
	}
	if reader.issue != "" {
		t.Fatalf("valid token fields produced issue %q", reader.issue)
	}
}

func TestParseRejectsInvalidConsumedTokenCounts(t *testing.T) {
	maxIntText := strconv.FormatUint(uint64(maxInt), 10)
	tooLargeString := "1" + strings.Repeat("0", len(maxIntText))
	cases := []struct {
		name  string
		value any
	}{
		{name: "fraction", value: json.Number("1.9")},
		{name: "negative", value: json.Number("-1")},
		{name: "number overflow", value: json.Number("1e20")},
		{name: "string overflow", value: tooLargeString},
		{name: "null", value: nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Parse(FamilyOpenAI, map[string]any{"input_tokens": tc.value, "output_tokens": json.Number("1")})
			if got.PricingIssue == "" {
				t.Fatalf("Parse accepted invalid input_tokens %#v: %+v", tc.value, got)
			}
		})
	}
}

func TestParsePreservesIntegerAboveFloatSafeRange(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("requires 64-bit int")
	}
	got := Parse(FamilyOpenAI, map[string]any{
		"input_tokens":  json.Number("9007199254740993"),
		"output_tokens": json.Number("1"),
	})
	if got.PricingIssue != "" {
		t.Fatalf("Parse returned issue %q", got.PricingIssue)
	}
	if got.InputTokens != 9007199254740993 {
		t.Fatalf("InputTokens = %d, want 9007199254740993", got.InputTokens)
	}
}

func TestParseRejectsTokenSumOverflow(t *testing.T) {
	got := Parse(FamilyAnthropic, map[string]any{
		"input_tokens":            maxInt,
		"output_tokens":           1,
		"cache_read_input_tokens": 1,
	})
	if got.PricingIssue == "" {
		t.Fatalf("Parse accepted overflowing billable total: %+v", got)
	}
}

func TestParseRejectsModalityTokenSumOverflow(t *testing.T) {
	got := Parse(FamilyGemini, map[string]any{
		"promptTokenCount": json.Number("1"),
		"promptTokensDetails": []any{
			map[string]any{"modality": "AUDIO", "tokenCount": maxInt},
			map[string]any{"modality": "AUDIO", "tokenCount": 1},
		},
	})
	if got.PricingIssue == "" {
		t.Fatalf("Parse accepted overflowing modality total: %+v", got)
	}
}

func TestReadIntRejectsNonFiniteFloat(t *testing.T) {
	for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		reader := tokenReader{}
		_ = reader.readInt(map[string]any{"tokens": value}, "tokens")
		if reader.issue == "" {
			t.Fatalf("readInt accepted non-finite float %v", value)
		}
	}
}
