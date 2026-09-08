package biz

import (
	"reflect"
	"testing"
)

func TestAPIProtocolsForModel(t *testing.T) {
	tests := []struct {
		name      string
		slug      string
		family    string
		endpoints []string
		want      []string
	}{
		{
			name:      "openai model supports chat and responses",
			slug:      "gpt-5.5",
			family:    "OpenAI",
			endpoints: []string{"/v1/chat/completions", "/v1/responses"},
			want:      []string{APIProtocolOpenAIChatCompletions, APIProtocolOpenAIResponses},
		},
		{
			name:      "anthropic native messages",
			slug:      "claude-sonnet-5",
			family:    "Anthropic",
			endpoints: []string{"/v1/messages", "/v1/chat/completions"},
			want:      []string{APIProtocolAnthropicMessages},
		},
		{
			name:      "gemini generate content",
			slug:      "gemini-3-pro",
			family:    "Google",
			endpoints: []string{"/v1beta/models/{model}:streamGenerateContent"},
			want:      []string{APIProtocolGeminiGenerateContent},
		},
		{
			name:   "native family fallback when endpoints absent",
			slug:   "claude-unknown",
			family: "Anthropic",
			want:   []string{APIProtocolAnthropicMessages},
		},
		{
			name:   "product family identifies opaque claude model",
			slug:   "opaque-model-id",
			family: "Claude",
			want:   []string{APIProtocolAnthropicMessages},
		},
		{
			name:   "legacy gpt family defaults to chat protocol",
			slug:   "opaque-openai-model",
			family: "GPT",
			want:   []string{APIProtocolOpenAIChatCompletions},
		},
		{
			name:   "legacy embedding slug stays embedding protocol",
			slug:   "text-embedding-4",
			family: "OpenAI",
			want:   []string{APIProtocolOpenAIEmbeddings},
		},
		{
			name:      "claude slug wins over incorrect aggregator family",
			slug:      "claude-sonnet-4-20250514",
			family:    "OpenAI",
			endpoints: []string{"/v1/chat/completions", "/v1/messages"},
			want:      []string{APIProtocolAnthropicMessages},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := APIProtocolsForModel(tt.slug, tt.family, tt.endpoints); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("APIProtocolsForModel() = %#v, want %#v", got, tt.want)
			}
		})
	}
}
