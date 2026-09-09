package data

import (
	"encoding/json"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

func TestBuildChatWebSearchRequestsByProtocol(t *testing.T) {
	tests := []struct {
		name, family, protocol, wantPath, wantKey string
	}{
		{"OpenAI Chat", "OpenAI", biz.APIProtocolOpenAIChatCompletions, "/v1/chat/completions", "tools"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := buildChatUpstreamMessageRequestWithOptions(
				&biz.CatalogModel{Slug: "model", Family: tt.family, APIProtocols: []string{tt.protocol}, MaxOutputTokens: 1024},
				"model", nil, &biz.Message{Role: "user", Content: "latest"}, "", "",
				biz.ChatOptions{Tools: []biz.ChatTool{{Type: biz.ChatToolWebSearch}}, ToolChoice: "auto"},
			)
			if err != nil {
				t.Fatal(err)
			}
			var body map[string]any
			if err := json.Unmarshal(req.Body, &body); err != nil {
				t.Fatal(err)
			}
			if req.Path != tt.wantPath || body[tt.wantKey] == nil {
				t.Fatalf("request path/body = %q %#v", req.Path, body)
			}
			if tt.protocol == biz.APIProtocolOpenAIChatCompletions {
				tools, ok := body["tools"].([]any)
				if !ok || len(tools) != 1 {
					t.Fatalf("OpenAI Chat tools = %#v", body["tools"])
				}
				tool, _ := tools[0].(map[string]any)
				function, _ := tool["function"].(map[string]any)
				if tool["type"] != "function" || function["name"] != "web_search" || body["tool_choice"] != "auto" {
					t.Fatalf("OpenAI Chat managed web search tool = %#v", body)
				}
				for _, forbidden := range []string{"web_search_options", "enable_search"} {
					if body[forbidden] != nil {
						t.Fatalf("OpenAI Chat request contains provider-native %s: %#v", forbidden, body)
					}
				}
			}
		})
	}
}

func TestBuildStrictChatWebSearchRequestsByAllManagedProtocols(t *testing.T) {
	tests := []struct {
		protocol chatWireProtocol
		api      string
		path     string
	}{
		{chatProtocolOpenAI, biz.APIProtocolOpenAIChatCompletions, "/v1/chat/completions"},
		{chatProtocolResponses, biz.APIProtocolOpenAIResponses, "/v1/responses"},
		{chatProtocolAnthropic, biz.APIProtocolAnthropicMessages, "/v1/messages"},
	}
	for _, tt := range tests {
		t.Run(tt.api, func(t *testing.T) {
			model := &biz.CatalogModel{
				Slug: "model", Family: "OpenAI", APIProtocols: []string{tt.api}, MaxOutputTokens: 1024,
				ModalityOutput: []string{"text"}, BillingUnit: "per_1m_tokens",
			}
			req, err := buildChatUpstreamMessageRequestWithOptions(
				model, model.Slug, nil, &biz.Message{Role: "user", Content: "latest"}, "", "",
				biz.ChatOptions{APIProtocol: tt.api, Tools: []biz.ChatTool{{Type: biz.ChatToolWebSearch}}, ToolChoice: "auto"},
			)
			if err != nil {
				t.Fatal(err)
			}
			if req.Protocol != tt.protocol || req.Path != tt.path {
				t.Fatalf("protocol/path=%s %s, want %s %s", req.Protocol, req.Path, tt.protocol, tt.path)
			}
			var body map[string]any
			if err := json.Unmarshal(req.Body, &body); err != nil {
				t.Fatal(err)
			}
			tools, ok := body["tools"].([]any)
			if !ok || len(tools) != 1 {
				t.Fatalf("tools=%#v", body["tools"])
			}
			tool, _ := tools[0].(map[string]any)
			switch tt.protocol {
			case chatProtocolOpenAI:
				function, _ := tool["function"].(map[string]any)
				if tool["type"] != "function" || function["name"] != "web_search" || body["tool_choice"] != "auto" {
					t.Fatalf("chat body=%#v", body)
				}
			case chatProtocolResponses:
				if tool["type"] != "web_search" || body["tool_choice"] != "auto" {
					t.Fatalf("responses body=%#v", body)
				}
			case chatProtocolAnthropic:
				choice, _ := body["tool_choice"].(map[string]any)
				if tool["type"] != "web_search_20250305" || tool["name"] != "web_search" || tool["max_uses"] != float64(5) || choice["type"] != "auto" {
					t.Fatalf("messages body=%#v", body)
				}
			}
		})
	}
}

func TestBuildDualProtocolGPTWebSearchUsesManagedChatProtocol(t *testing.T) {
	model := &biz.CatalogModel{
		Slug:   "gpt-5.6-sol",
		Family: "OpenAI",
		APIProtocols: []string{
			biz.APIProtocolOpenAIChatCompletions,
			biz.APIProtocolOpenAIResponses,
		},
	}
	req, err := buildChatUpstreamMessageRequestWithOptions(
		model, model.Slug, nil, &biz.Message{Role: "user", Content: "latest news"}, "", "",
		biz.ChatOptions{Tools: []biz.ChatTool{{Type: biz.ChatToolWebSearch}}, ToolChoice: "auto"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if req.Protocol != chatProtocolOpenAI || req.Path != "/v1/chat/completions" {
		t.Fatalf("protocol/path = %s %s, want %s /v1/chat/completions", req.Protocol, req.Path, chatProtocolOpenAI)
	}
}

func TestBuildManagedWebSearchUsesSupportedProtocol(t *testing.T) {
	tests := []struct {
		name         string
		model        *biz.CatalogModel
		wantProtocol chatWireProtocol
		wantPath     string
	}{
		{
			name: "Claude",
			model: &biz.CatalogModel{Slug: "claude-opus-5", Family: "Anthropic", MaxOutputTokens: 1024, APIProtocols: []string{
				biz.APIProtocolOpenAIResponses,
				biz.APIProtocolAnthropicMessages,
			}},
			wantProtocol: chatProtocolResponses,
			wantPath:     "/v1/responses",
		},
		{
			name: "Gemini",
			model: &biz.CatalogModel{Slug: "gemini-3.6-flash", Family: "Google", APIProtocols: []string{
				biz.APIProtocolOpenAIChatCompletions,
				biz.APIProtocolGeminiGenerateContent,
			}},
			wantProtocol: chatProtocolOpenAI,
			wantPath:     "/v1/chat/completions",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := buildChatUpstreamMessageRequestWithOptions(
				tt.model, tt.model.Slug, nil, &biz.Message{Role: "user", Content: "latest news"}, "", "",
				biz.ChatOptions{Tools: []biz.ChatTool{{Type: biz.ChatToolWebSearch}}, ToolChoice: "auto"},
			)
			if err != nil {
				t.Fatal(err)
			}
			if req.Protocol != tt.wantProtocol || req.Path != tt.wantPath {
				t.Fatalf("protocol/path = %s %s, want %s %s", req.Protocol, req.Path, tt.wantProtocol, tt.wantPath)
			}
		})
	}
}

func TestBuildOpenAICompatibleChatUsesGatewayManagedWebSearchTool(t *testing.T) {
	tests := []struct {
		name       string
		model      *biz.CatalogModel
		wantPath   string
		assertBody func(*testing.T, map[string]any)
	}{
		{
			name: "Zhipu Chat uses managed function tool",
			model: &biz.CatalogModel{Slug: "glm-5.2", Family: "Zhipu AI", APIProtocols: []string{
				biz.APIProtocolOpenAIResponses,
				biz.APIProtocolAnthropicMessages,
				biz.APIProtocolOpenAIChatCompletions,
			}},
			wantPath: "/v1/chat/completions",
			assertBody: func(t *testing.T, body map[string]any) {
				tools, ok := body["tools"].([]any)
				if !ok || len(tools) != 1 {
					t.Fatalf("tools = %#v", body["tools"])
				}
				tool, _ := tools[0].(map[string]any)
				function, _ := tool["function"].(map[string]any)
				if tool["type"] != "function" || function["name"] != "web_search" || body["tool_choice"] != "auto" {
					t.Fatalf("Zhipu managed web search body = %#v", body)
				}
				if body["web_search_options"] != nil || body["enable_search"] != nil {
					t.Fatalf("Zhipu request contains provider-native search controls: %#v", body)
				}
			},
		},
		{
			name: "Qwen Chat uses managed function tool",
			model: &biz.CatalogModel{Slug: "qwen-plus", Family: "Alibaba", APIProtocols: []string{
				biz.APIProtocolOpenAIChatCompletions,
			}},
			wantPath: "/v1/chat/completions",
			assertBody: func(t *testing.T, body map[string]any) {
				tools, ok := body["tools"].([]any)
				if !ok || len(tools) != 1 {
					t.Fatalf("tools = %#v", body["tools"])
				}
				tool, _ := tools[0].(map[string]any)
				function, _ := tool["function"].(map[string]any)
				if tool["type"] != "function" || function["name"] != "web_search" || body["tool_choice"] != "auto" {
					t.Fatalf("Qwen managed web search body = %#v", body)
				}
				if body["web_search_options"] != nil || body["enable_search"] != nil {
					t.Fatalf("Qwen request contains provider-native search controls: %#v", body)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req, err := buildChatUpstreamMessageRequestWithOptions(
				tt.model, tt.model.Slug, nil, &biz.Message{Role: "user", Content: "latest"}, "", "",
				biz.ChatOptions{Tools: []biz.ChatTool{{Type: biz.ChatToolWebSearch}}, ToolChoice: "auto"},
			)
			if err != nil {
				t.Fatal(err)
			}
			if req.Path != tt.wantPath {
				t.Fatalf("path = %q, want %q", req.Path, tt.wantPath)
			}
			var body map[string]any
			if err := json.Unmarshal(req.Body, &body); err != nil {
				t.Fatal(err)
			}
			tt.assertBody(t, body)
		})
	}
}

func TestBuildQwenWebSearchUsesSingleManagedChatRequest(t *testing.T) {
	model := &biz.CatalogModel{Slug: "qwen3.7-max", Family: "Alibaba", APIProtocols: []string{
		biz.APIProtocolAnthropicMessages,
		biz.APIProtocolOpenAIResponses,
		biz.APIProtocolOpenAIChatCompletions,
	}}
	requests, err := buildChatUpstreamMessageRequestsWithOptions(
		model, model.Slug, nil, &biz.Message{Role: "user", Content: "latest"}, "", "",
		biz.ChatOptions{Tools: []biz.ChatTool{{Type: biz.ChatToolWebSearch}}, ToolChoice: "auto"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want one managed Chat request", len(requests))
	}
	if requests[0].Protocol != chatProtocolOpenAI || requests[0].Path != "/v1/chat/completions" {
		t.Fatalf("primary = %s %s", requests[0].Protocol, requests[0].Path)
	}
	var fallback map[string]any
	if err := json.Unmarshal(requests[0].Body, &fallback); err != nil {
		t.Fatal(err)
	}
	tools, ok := fallback["tools"].([]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("managed tools = %#v", fallback["tools"])
	}
}

func TestBuildManagedWebSearchIsProtocolBasedNotVendorBased(t *testing.T) {
	for _, family := range []string{"DeepSeek", "Moonshot", "MiniMax"} {
		for _, protocol := range []string{biz.APIProtocolOpenAIChatCompletions, biz.APIProtocolOpenAIResponses} {
			t.Run(family+"/"+protocol, func(t *testing.T) {
				model := &biz.CatalogModel{Slug: "model", Family: family, APIProtocols: []string{protocol}}
				_, err := buildChatUpstreamMessageRequestWithOptions(
					model, model.Slug, nil, &biz.Message{Role: "user", Content: "latest"}, "", "",
					biz.ChatOptions{Tools: []biz.ChatTool{{Type: biz.ChatToolWebSearch}}, ToolChoice: "auto"},
				)
				if err != nil {
					t.Fatalf("managed WebSearch error = %v", err)
				}
			})
		}
	}
}

func TestParseChatWebSearchFrames(t *testing.T) {
	tests := []struct {
		name                string
		protocol            chatWireProtocol
		data                string
		wantStatus, wantURL string
	}{
		{"Responses searching", chatProtocolResponses, `{"type":"response.web_search_call.searching"}`, "searching", ""},
		{"Responses citation", chatProtocolResponses, `{"type":"response.output_text.annotation.added","annotation":{"type":"url_citation","url":"https://example.com/a","title":"A"}}`, "", "https://example.com/a"},
		{"OpenAI Chat citation", chatProtocolOpenAI, `{"choices":[{"delta":{"annotations":[{"type":"url_citation","url_citation":{"url":"https://example.com/b","title":"B"}}]}}]}`, "completed", "https://example.com/b"},
		{"Qwen Chat search info", chatProtocolOpenAI, `{"choices":[{"delta":{"content":"answer"}}],"search_info":{"search_results":[{"url":"https://example.com/qwen","title":"Qwen"}]}}`, "completed", "https://example.com/qwen"},
		{"Zhipu search result link", chatProtocolOpenAI, `{"choices":[{"delta":{"content":"answer"}}],"search_result":[{"link":"https://example.com/glm","title":"GLM"}]}`, "completed", "https://example.com/glm"},
		{"Anthropic searching", chatProtocolAnthropic, `{"type":"content_block_start","content_block":{"type":"server_tool_use","name":"web_search"}}`, "searching", ""},
		{"Anthropic citation", chatProtocolAnthropic, `{"type":"content_block_delta","delta":{"type":"citations_delta","citation":{"type":"web_search_result_location","url":"https://example.com/c","title":"C"}}}`, "", "https://example.com/c"},
		{"Gemini grounding", chatProtocolGemini, `{"candidates":[{"content":{"parts":[]},"groundingMetadata":{"groundingChunks":[{"web":{"uri":"https://example.com/d","title":"D"}}]}}]}`, "completed", "https://example.com/d"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseChatStreamFrame(tt.protocol, tt.data)
			if got.SearchStatus != tt.wantStatus {
				t.Fatalf("status = %q, want %q", got.SearchStatus, tt.wantStatus)
			}
			if tt.wantURL != "" && (len(got.Citations) != 1 || got.Citations[0].URL != tt.wantURL) {
				t.Fatalf("citations = %#v", got.Citations)
			}
		})
	}
	if got := collectChatCitations(map[string]any{"url": "javascript:alert(1)"}); len(got) != 0 {
		t.Fatalf("unsafe citation accepted: %#v", got)
	}
}

func TestParseResponsesFailedEventKeepsSafeProviderError(t *testing.T) {
	got := parseOpenAIResponsesStreamFrame(`{"type":"response.failed","response":{"error":{"code":"invalid_request_error","message":"Web search is not supported by this model."}}}`)
	appErr := apierr.From(got.Err)
	if appErr.Code != apierr.ValidationFailed || appErr.Message != "Web search is not supported by this model." {
		t.Fatalf("error = %+v", appErr)
	}
}
