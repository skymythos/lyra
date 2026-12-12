package data

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestBuildChatUpstreamRequestAdaptsReasoningByProtocol(t *testing.T) {
	tests := []struct {
		name       string
		model      *biz.CatalogModel
		slug       string
		wantPath   string
		wantNested []string
		wantValue  any
	}{
		{
			name:  "openai chat",
			model: &biz.CatalogModel{Slug: "gpt-5.1", Family: "OpenAI", Endpoints: []string{"/v1/chat/completions"}},
			slug:  "gpt-5.1", wantPath: "/v1/chat/completions",
			wantNested: []string{"reasoning_effort"}, wantValue: "high",
		},
		{
			name:  "openai responses",
			model: &biz.CatalogModel{Slug: "gpt-5.1", Family: "OpenAI", Endpoints: []string{"/v1/responses"}},
			slug:  "gpt-5.1", wantPath: "/v1/responses",
			wantNested: []string{"reasoning", "effort"}, wantValue: "high",
		},
		{
			name:  "anthropic messages",
			model: &biz.CatalogModel{Slug: "claude-opus-4-8", Family: "Anthropic", Endpoints: []string{"/v1/messages"}, MaxOutputTokens: 32_000},
			slug:  "claude-opus-4-8", wantPath: "/v1/messages",
			wantNested: []string{"thinking", "type"}, wantValue: "adaptive",
		},
		{
			name:  "gemini generate content",
			model: &biz.CatalogModel{Slug: "gemini-3.1-pro-preview", Family: "Google", Endpoints: []string{"/v1beta/models/{model}:streamGenerateContent"}},
			slug:  "gemini-3.1-pro-preview", wantPath: "/v1beta/models/gemini-3.1-pro-preview:streamGenerateContent?alt=sse",
			wantNested: []string{"generationConfig", "thinkingConfig", "thinkingLevel"}, wantValue: "high",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := buildChatUpstreamRequest(tt.model, tt.slug, nil, "hello", "", "high")
			if err != nil {
				t.Fatalf("buildChatUpstreamRequest() error = %v", err)
			}
			if req.Path != tt.wantPath {
				t.Fatalf("path = %q, want %q", req.Path, tt.wantPath)
			}
			var body map[string]any
			if err := json.Unmarshal(req.Body, &body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			var value any = body
			for _, key := range tt.wantNested {
				object, ok := value.(map[string]any)
				if !ok {
					t.Fatalf("%s parent = %T, want object", key, value)
				}
				value = object[key]
			}
			if value != tt.wantValue {
				t.Fatalf("nested value = %#v, want %#v", value, tt.wantValue)
			}
			if _, exists := body["model_extra"]; exists {
				t.Fatalf("unexpected model_extra field: %s", req.Body)
			}
		})
	}
}

func TestBuildChatUpstreamRequestAlwaysStreams(t *testing.T) {
	tests := []struct {
		name       string
		model      *biz.CatalogModel
		wantPath   string
		bodyStream bool
	}{
		{
			name: "OpenAI Chat Completions",
			model: &biz.CatalogModel{
				Slug: "gpt-chat", APIProtocols: []string{biz.APIProtocolOpenAIChatCompletions},
			},
			wantPath: "/v1/chat/completions", bodyStream: true,
		},
		{
			name: "OpenAI Responses",
			model: &biz.CatalogModel{
				Slug: "gpt-responses", APIProtocols: []string{biz.APIProtocolOpenAIResponses},
			},
			wantPath: "/v1/responses", bodyStream: true,
		},
		{
			name: "Anthropic Messages",
			model: &biz.CatalogModel{
				Slug: "claude-stream", APIProtocols: []string{biz.APIProtocolAnthropicMessages},
			},
			wantPath: "/v1/messages", bodyStream: true,
		},
		{
			name: "Gemini generateContent",
			model: &biz.CatalogModel{
				Slug: "gemini-stream", APIProtocols: []string{biz.APIProtocolGeminiGenerateContent},
			},
			wantPath: "/v1beta/models/gemini-stream:streamGenerateContent?alt=sse",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := buildChatUpstreamRequest(tt.model, tt.model.Slug, nil, "hello", "", "")
			if err != nil {
				t.Fatalf("buildChatUpstreamRequest() error = %v", err)
			}
			if req.Path != tt.wantPath {
				t.Fatalf("path = %q, want %q", req.Path, tt.wantPath)
			}
			if !tt.bodyStream {
				return
			}
			var body map[string]any
			if err := json.Unmarshal(req.Body, &body); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			if stream, ok := body["stream"].(bool); !ok || !stream {
				t.Fatalf("stream = %#v, want true", body["stream"])
			}
		})
	}
}

func TestSelectChatProtocolUsesCanonicalAPIProtocols(t *testing.T) {
	model := &biz.CatalogModel{
		Slug:         "opaque-model-id",
		Family:       "Claude",
		Endpoints:    []string{"/v1/chat/completions"},
		APIProtocols: []string{biz.APIProtocolAnthropicMessages},
	}
	if got := selectChatProtocol(model, ""); got != chatProtocolAnthropic {
		t.Fatalf("selectChatProtocol() = %q, want %q", got, chatProtocolAnthropic)
	}
}

func TestBuildDualOpenAIProtocolImageRequestUsesResponsesAPI(t *testing.T) {
	model := &biz.CatalogModel{
		Slug:   "gpt-5.6-sol",
		Family: "OpenAI",
		APIProtocols: []string{
			biz.APIProtocolOpenAIChatCompletions,
			biz.APIProtocolOpenAIResponses,
		},
		ModalityInput: []string{"text", "image"},
	}
	prompt := &biz.Message{
		Role:    "user",
		Content: "describe this image",
		Attachments: []*biz.Attachment{{
			Filename: "pixel.png", MIMEType: "image/png", Representation: "native",
			Encoding: "base64", Data: "iVBORw0KGgo=", SizeBytes: 8,
		}},
	}

	req, err := buildChatUpstreamMessageRequest(model, model.Slug, nil, prompt, "", "")
	if err != nil {
		t.Fatalf("buildChatUpstreamMessageRequest() error = %v", err)
	}
	if req.Protocol != chatProtocolResponses || req.Path != "/v1/responses" {
		t.Fatalf("protocol/path = %s %s, want %s /v1/responses", req.Protocol, req.Path, chatProtocolResponses)
	}
	if !strings.Contains(string(req.Body), `"type":"input_image"`) {
		t.Fatalf("Responses image part missing: %s", req.Body)
	}
}

func TestBuildStrictSelectedProtocolDoesNotSwitchOrFallback(t *testing.T) {
	model := &biz.CatalogModel{Slug: "gpt-5", Family: "OpenAI", APIProtocols: []string{
		biz.APIProtocolOpenAIChatCompletions,
		biz.APIProtocolOpenAIResponses,
	}}
	requests, err := buildChatUpstreamMessageRequestsWithOptions(
		model, model.Slug, nil, &biz.Message{Role: "user", Content: "hello"}, "", "",
		biz.ChatOptions{APIProtocol: biz.APIProtocolOpenAIResponses},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) != 1 || requests[0].Protocol != chatProtocolResponses || requests[0].Path != "/v1/responses" {
		t.Fatalf("requests = %#v", requests)
	}
}

func TestBuildStrictSelectedProtocolRejectsUnsupportedCapabilities(t *testing.T) {
	model := &biz.CatalogModel{Slug: "claude", Family: "Anthropic", APIProtocols: []string{
		biz.APIProtocolOpenAIChatCompletions,
		biz.APIProtocolAnthropicMessages,
	}}
	_, err := buildChatUpstreamMessageRequestsWithOptions(
		model, model.Slug, nil, &biz.Message{Role: "user", Content: "latest"}, "", "",
		biz.ChatOptions{
			APIProtocol: biz.APIProtocolOpenAIChatCompletions,
			Tools:       []biz.ChatTool{{Type: biz.ChatToolWebSearch}}, ToolChoice: "auto",
		},
	)
	if err == nil {
		t.Fatal("selected compatibility protocol unexpectedly accepted native Web Search")
	}

	_, err = buildChatUpstreamMessageRequestsWithOptions(
		&biz.CatalogModel{Slug: "gpt-5", Family: "OpenAI", APIProtocols: []string{biz.APIProtocolOpenAIChatCompletions}},
		"gpt-5", nil, &biz.Message{Role: "user", Attachments: []*biz.Attachment{{
			Filename: "sample.pdf", MIMEType: "application/pdf", Representation: "native",
			Encoding: "base64", Data: "JVBERi0=", SizeBytes: 5,
		}}}, "", "", biz.ChatOptions{APIProtocol: biz.APIProtocolOpenAIChatCompletions},
	)
	if err == nil {
		t.Fatal("Chat Completions unexpectedly accepted a native PDF")
	}
}

func TestBuildDualOpenAIProtocolPDFDoesNotOfferChatCompletionsFallback(t *testing.T) {
	model := &biz.CatalogModel{APIProtocols: []string{
		biz.APIProtocolOpenAIChatCompletions,
		biz.APIProtocolOpenAIResponses,
	}}
	prompt := &biz.Message{Role: "user", Attachments: []*biz.Attachment{{
		Filename: "sample.pdf", MIMEType: "application/pdf", Representation: "native",
		Encoding: "base64", Data: "JVBERi0xLjcK", SizeBytes: 9,
	}}}

	requests, err := buildChatUpstreamMessageRequests(model, "test-model", nil, prompt, "", "")
	if err != nil {
		t.Fatalf("buildChatUpstreamMessageRequests() error = %v", err)
	}
	if len(requests) != 1 || requests[0].Protocol != chatProtocolResponses {
		t.Fatalf("requests = %+v, want one Responses request", requests)
	}
}

func TestBuildDualOpenAIProtocolTextRequestsKeepChatCompletions(t *testing.T) {
	model := &biz.CatalogModel{
		Slug:   "gpt-5.6-sol",
		Family: "OpenAI",
		APIProtocols: []string{
			biz.APIProtocolOpenAIChatCompletions,
			biz.APIProtocolOpenAIResponses,
		},
	}
	tests := []struct {
		name   string
		prompt *biz.Message
	}{
		{name: "plain text", prompt: &biz.Message{Role: "user", Content: "hello"}},
		{
			name: "browser extracted text",
			prompt: &biz.Message{Role: "user", Attachments: []*biz.Attachment{{
				Filename: "notes.docx", MIMEType: "text/plain", SourceMIMEType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
				Representation: "extracted_text", Encoding: "base64", Data: "aGVsbG8=", SizeBytes: 5,
			}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := buildChatUpstreamMessageRequest(model, model.Slug, nil, tt.prompt, "", "")
			if err != nil {
				t.Fatalf("buildChatUpstreamMessageRequest() error = %v", err)
			}
			if req.Protocol != chatProtocolOpenAI || req.Path != "/v1/chat/completions" {
				t.Fatalf("protocol/path = %s %s, want %s /v1/chat/completions", req.Protocol, req.Path, chatProtocolOpenAI)
			}
		})
	}
}

func TestBuildProviderReasoningRequestVariants(t *testing.T) {
	legacyClaude := &biz.CatalogModel{Slug: "sonnet-5/claude-opus-4-5-20251101", Family: "Anthropic", Endpoints: []string{"/v1/messages"}, MaxOutputTokens: 32_000}
	legacyRequest, err := buildChatUpstreamRequest(legacyClaude, legacyClaude.Slug, nil, "hello", "", "high")
	if err != nil {
		t.Fatalf("build legacy Claude request: %v", err)
	}
	var legacyBody map[string]any
	if err := json.Unmarshal(legacyRequest.Body, &legacyBody); err != nil {
		t.Fatalf("decode legacy Claude body: %v", err)
	}
	thinking, _ := legacyBody["thinking"].(map[string]any)
	if thinking["type"] != "enabled" || thinking["budget_tokens"] != float64(8_192) {
		t.Fatalf("legacy Claude thinking = %#v", thinking)
	}

	adaptiveClaude := &biz.CatalogModel{Slug: "anthropic/claude-opus-4-8", Family: "Anthropic", Endpoints: []string{"/v1/messages"}, MaxOutputTokens: 128_000}
	adaptiveRequest, err := buildChatUpstreamRequest(adaptiveClaude, adaptiveClaude.Slug, nil, "hello", "", "high")
	if err != nil {
		t.Fatalf("build adaptive Claude request: %v", err)
	}
	var adaptiveBody map[string]any
	if err := json.Unmarshal(adaptiveRequest.Body, &adaptiveBody); err != nil {
		t.Fatalf("decode adaptive Claude body: %v", err)
	}
	adaptiveThinking, _ := adaptiveBody["thinking"].(map[string]any)
	outputConfig, _ := adaptiveBody["output_config"].(map[string]any)
	if adaptiveThinking["type"] != "adaptive" || outputConfig["effort"] != "high" {
		t.Fatalf("adaptive Claude config thinking=%#v output_config=%#v", adaptiveThinking, outputConfig)
	}

	implicitClaude := &biz.CatalogModel{Slug: "claude-fable-5", Family: "Anthropic", Endpoints: []string{"/v1/messages"}, MaxOutputTokens: 128_000}
	implicitRequest, err := buildChatUpstreamRequest(implicitClaude, implicitClaude.Slug, nil, "hello", "", "high")
	if err != nil {
		t.Fatalf("build implicit adaptive Claude request: %v", err)
	}
	var implicitBody map[string]any
	if err := json.Unmarshal(implicitRequest.Body, &implicitBody); err != nil {
		t.Fatalf("decode implicit Claude body: %v", err)
	}
	if _, exists := implicitBody["thinking"]; exists {
		t.Fatalf("Claude Fable 5 must not receive explicit thinking config: %#v", implicitBody["thinking"])
	}
	implicitOutputConfig, _ := implicitBody["output_config"].(map[string]any)
	if implicitOutputConfig["effort"] != "high" {
		t.Fatalf("implicit Claude output_config = %#v", implicitOutputConfig)
	}

	gemini25 := &biz.CatalogModel{Slug: "google/gemini-2.5-pro", Family: "Google", Endpoints: []string{"/v1beta/models/{model}:streamGenerateContent"}}
	geminiRequest, err := buildChatUpstreamRequest(gemini25, gemini25.Slug, nil, "hello", "", "high")
	if err != nil {
		t.Fatalf("build Gemini 2.5 request: %v", err)
	}
	var geminiBody map[string]any
	if err := json.Unmarshal(geminiRequest.Body, &geminiBody); err != nil {
		t.Fatalf("decode Gemini body: %v", err)
	}
	generationConfig, _ := geminiBody["generationConfig"].(map[string]any)
	geminiThinking, _ := generationConfig["thinkingConfig"].(map[string]any)
	if geminiThinking["thinkingBudget"] != float64(24_576) || geminiThinking["includeThoughts"] != true {
		t.Fatalf("Gemini 2.5 thinking = %#v", geminiThinking)
	}
}

func TestBuildAnthropicRequestClampsBinaryCatalogLimitToProviderLimit(t *testing.T) {
	model := &biz.CatalogModel{
		Slug:            "claude-opus-4-8",
		Family:          "Anthropic",
		Endpoints:       []string{"/v1/messages"},
		MaxOutputTokens: 131_072,
	}
	req, err := buildChatUpstreamRequest(model, model.Slug, nil, "hello", "", "high")
	if err != nil {
		t.Fatalf("build Anthropic request: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(req.Body, &body); err != nil {
		t.Fatalf("decode Anthropic body: %v", err)
	}
	if body["max_tokens"] != float64(128_000) {
		t.Fatalf("max_tokens = %#v, want 128000", body["max_tokens"])
	}
}

func TestBuildProviderRequestsPreserveConversationHistory(t *testing.T) {
	history := []*biz.Message{
		{Role: "user", Content: "first"},
		{Role: "assistant", Content: "second", ReasoningContent: "preserved thinking"},
	}
	tests := []struct {
		name      string
		model     *biz.CatalogModel
		arrayKey  string
		wantRoles []string
	}{
		{
			name:     "OpenAI",
			model:    &biz.CatalogModel{Slug: "gpt-5.1", Family: "OpenAI", Endpoints: []string{"/v1/chat/completions"}},
			arrayKey: "messages", wantRoles: []string{"user", "assistant", "user"},
		},
		{
			name:     "Anthropic",
			model:    &biz.CatalogModel{Slug: "claude-opus-4-8", Family: "Anthropic", Endpoints: []string{"/v1/messages"}, MaxOutputTokens: 32_000},
			arrayKey: "messages", wantRoles: []string{"user", "assistant", "user"},
		},
		{
			name:     "Gemini",
			model:    &biz.CatalogModel{Slug: "gemini-3-pro", Family: "Google", Endpoints: []string{"/v1/models/{model}:generateContent"}},
			arrayKey: "contents", wantRoles: []string{"user", "model", "user"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := buildChatUpstreamRequest(tt.model, tt.model.Slug, history, "third", "", "high")
			if err != nil {
				t.Fatalf("build request: %v", err)
			}
			var body map[string]any
			if err := json.Unmarshal(req.Body, &body); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			items, ok := body[tt.arrayKey].([]any)
			if !ok || len(items) != 3 {
				t.Fatalf("%s = %#v, want three conversation messages", tt.arrayKey, body[tt.arrayKey])
			}
			for i, wantRole := range tt.wantRoles {
				item, _ := items[i].(map[string]any)
				if item["role"] != wantRole {
					t.Fatalf("%s[%d].role = %#v, want %q", tt.arrayKey, i, item["role"], wantRole)
				}
			}
			assistant, _ := items[1].(map[string]any)
			if tt.name == "OpenAI" {
				if assistant["reasoning_content"] != "preserved thinking" {
					t.Fatalf("OpenAI assistant reasoning_content = %#v, want preserved thinking", assistant["reasoning_content"])
				}
			} else if _, exists := assistant["reasoning_content"]; exists {
				t.Fatalf("%s request leaked OpenAI reasoning_content: %#v", tt.name, assistant)
			}
		})
	}
}

func TestBuildGeminiRequestRejectsUnsupportedThinkingLevel(t *testing.T) {
	model := &biz.CatalogModel{
		Slug:      "gemini-3.1-flash-lite-image",
		Family:    "Google",
		Endpoints: []string{"/v1/models/{model}:generateContent"},
	}
	if _, err := buildChatUpstreamRequest(model, model.Slug, nil, "hello", "", "medium"); err == nil {
		t.Fatal("buildChatUpstreamRequest() error = nil, want unsupported level error")
	}
	if _, err := buildChatUpstreamRequest(model, model.Slug, nil, "hello", "", "high"); err != nil {
		t.Fatalf("high should remain supported: %v", err)
	}
}

func TestBuildGeminiRequestUsesThinkingLevelForNamespacedModel(t *testing.T) {
	tests := []struct {
		model   string
		effort  string
		wantErr bool
	}{
		{model: "google/gemini-3-pro-preview", effort: "low"},
		{model: "google/gemini-3-pro-preview", effort: "medium", wantErr: true},
		{model: "google/gemini-3.1-flash-lite-image", effort: "high"},
		{model: "google/gemini-3.1-flash-lite-image", effort: "low", wantErr: true},
		{model: "3-pro-preview/google/Gemini-3.1-flash-lite", effort: "medium"},
	}
	for _, tt := range tests {
		t.Run(tt.model+"/"+tt.effort, func(t *testing.T) {
			model := &biz.CatalogModel{Slug: tt.model, APIProtocols: []string{biz.APIProtocolGeminiGenerateContent}}
			req, err := buildChatUpstreamRequest(model, model.Slug, nil, "hello", "", tt.effort)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected unsupported thinking level error")
				}
				return
			}
			if err != nil {
				t.Fatalf("build Gemini request: %v", err)
			}
			var body struct {
				GenerationConfig struct {
					ThinkingConfig map[string]any
				}
			}
			if err := json.Unmarshal(req.Body, &body); err != nil {
				t.Fatalf("decode Gemini request: %v", err)
			}
			config := body.GenerationConfig.ThinkingConfig
			if config["thinkingLevel"] != tt.effort || config["thinkingBudget"] != nil || config["includeThoughts"] != true {
				t.Fatalf("thinkingConfig = %#v, want thinkingLevel %q and includeThoughts", config, tt.effort)
			}
		})
	}
}

func TestBuildChatUpstreamRequestWithoutReasoningStillUsesCatalogProtocol(t *testing.T) {
	tests := []struct {
		name     string
		model    *biz.CatalogModel
		protocol chatWireProtocol
		path     string
	}{
		{name: "OpenAI Chat", model: &biz.CatalogModel{Slug: "gpt-5.1", APIProtocols: []string{biz.APIProtocolOpenAIChatCompletions}}, protocol: chatProtocolOpenAI, path: "/v1/chat/completions"},
		{name: "Anthropic", model: &biz.CatalogModel{Slug: "claude-fable-5", Family: "Anthropic", Endpoints: []string{"/v1/messages"}}, protocol: chatProtocolAnthropic, path: "/v1/messages"},
		{name: "Gemini", model: &biz.CatalogModel{Slug: "gemini-3-pro", Family: "Google", Endpoints: []string{"/v1/models/{model}:generateContent"}}, protocol: chatProtocolGemini, path: "/v1beta/models/gemini-3-pro:streamGenerateContent?alt=sse"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := buildChatUpstreamRequest(tt.model, tt.model.Slug, nil, "hello", "", "")
			if err != nil {
				t.Fatalf("buildChatUpstreamRequest() error = %v", err)
			}
			if req.Protocol != tt.protocol || req.Path != tt.path {
				t.Fatalf("protocol/path = %s %s, want %s %s", req.Protocol, req.Path, tt.protocol, tt.path)
			}
			body := string(req.Body)
			for _, forbidden := range []string{"model_extra", "reasoning_effort", "thinking", "output_config", "thinkingConfig"} {
				if strings.Contains(body, forbidden) {
					t.Fatalf("request without reasoning unexpectedly contains %q: %s", forbidden, body)
				}
			}
		})
	}
}

func TestBuildChatUpstreamRequestMapsSystemPromptByProtocol(t *testing.T) {
	tests := []struct {
		name  string
		model *biz.CatalogModel
		key   string
	}{
		{name: "OpenAI", model: &biz.CatalogModel{Slug: "gpt-5.1", Family: "OpenAI", Endpoints: []string{"/v1/chat/completions"}}, key: "messages"},
		{name: "Anthropic", model: &biz.CatalogModel{Slug: "claude-opus-4-8", Family: "Anthropic", Endpoints: []string{"/v1/messages"}}, key: "system"},
		{name: "Gemini", model: &biz.CatalogModel{Slug: "gemini-3-pro", Family: "Google", Endpoints: []string{"/v1/models/{model}:generateContent"}}, key: "systemInstruction"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := buildChatUpstreamRequest(tt.model, tt.model.Slug, nil, "hello", "be concise", "high")
			if err != nil {
				t.Fatalf("build request: %v", err)
			}
			if !strings.Contains(string(req.Body), "be concise") {
				t.Fatalf("system prompt missing from request: %s", req.Body)
			}
			var body map[string]any
			if err := json.Unmarshal(req.Body, &body); err != nil {
				t.Fatalf("decode request: %v", err)
			}
			if _, ok := body[tt.key]; !ok {
				t.Fatalf("system prompt field %q missing: %#v", tt.key, body)
			}
		})
	}
}

func TestParseProviderReasoningStreams(t *testing.T) {
	openAI := parseChatStreamFrame(chatProtocolOpenAI, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
	if !openAI.Done {
		t.Fatalf("openai finish_reason must terminate the stream: %+v", openAI)
	}
	openAIPartial := parseChatStreamFrame(chatProtocolOpenAI, `{"choices":[{"delta":{"content":"partial"},"finish_reason":null}]}`)
	if openAIPartial.Done || openAIPartial.Text != "partial" {
		t.Fatalf("openai partial frame = %+v", openAIPartial)
	}

	anthropicThinking := parseAnthropicStreamFrame(`{"type":"content_block_delta","delta":{"type":"thinking_delta","thinking":"plan"}}`)
	if anthropicThinking.Reasoning != "plan" || anthropicThinking.Text != "" {
		t.Fatalf("anthropic thinking = %+v", anthropicThinking)
	}
	anthropicText := parseAnthropicStreamFrame(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"answer"}}`)
	if anthropicText.Text != "answer" || anthropicText.Reasoning != "" {
		t.Fatalf("anthropic text = %+v", anthropicText)
	}
	anthropicUsage := parseAnthropicStreamFrame(`{"type":"message_delta","usage":{"output_tokens":21,"output_tokens_details":{"thinking_tokens":13}}}`)
	if anthropicUsage.TokensOutput != 21 || anthropicUsage.TokensReasoning != 13 {
		t.Fatalf("anthropic usage = %+v", anthropicUsage)
	}

	gemini := parseGeminiStreamFrame(`{"candidates":[{"content":{"parts":[{"text":"think","thought":true},{"text":"answer"}]}}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":7,"thoughtsTokenCount":3}}`)
	if gemini.Reasoning != "think" || gemini.Text != "answer" || gemini.TokensInput != 5 || gemini.TokensOutput != 10 || gemini.TokensReasoning != 3 {
		t.Fatalf("gemini frame = %+v", gemini)
	}
}
