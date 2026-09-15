package biz

import (
	"context"
	"reflect"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type chatOptionsFakeRelay struct {
	legacyMessageCalled bool
	optionsCalled       bool
	options             ChatOptions
}

func (r *chatOptionsFakeRelay) Stream(context.Context, string, []*Message, string, string, string, ChatStreamObserver) (*RelayResult, error) {
	return &RelayResult{}, nil
}

func (r *chatOptionsFakeRelay) StreamMessage(context.Context, string, []*Message, *Message, string, string, ChatStreamObserver) (*RelayResult, error) {
	r.legacyMessageCalled = true
	return &RelayResult{}, nil
}

func (r *chatOptionsFakeRelay) StreamMessageWithOptions(_ context.Context, _ string, _ []*Message, _ *Message, _, _ string, options ChatOptions, _ ChatStreamObserver) (*RelayResult, error) {
	r.optionsCalled = true
	r.options = options
	return &RelayResult{}, nil
}

func TestChatSendForwardsSelectedProtocolWithoutTools(t *testing.T) {
	relay := &chatOptionsFakeRelay{}
	uc := newChatUC(relay)

	_, err := uc.SendMessageWithOptions(
		context.Background(), 7, nil, &Message{Role: "user", Content: "hello"},
		"gpt-5.6-sol", "", "", nil,
		ChatOptions{APIProtocol: APIProtocolOpenAIResponses}, ChatStreamObserver{},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !relay.optionsCalled || relay.legacyMessageCalled || relay.options.APIProtocol != APIProtocolOpenAIResponses {
		t.Fatalf("selected protocol was dropped: optionsCalled=%v legacyMessageCalled=%v protocol=%q", relay.optionsCalled, relay.legacyMessageCalled, relay.options.APIProtocol)
	}
}

func TestChatSendRejectsWebSearchWhenModelIsNotBound(t *testing.T) {
	relay := &chatOptionsAttachmentRelay{}
	uc := newChatUC(relay)
	uc.modelAccess = &chatModelAuthorizerStub{allowed: true, toolDisabled: true}

	_, err := uc.SendMessageWithOptions(context.Background(), 7, nil, &Message{Role: "user", Content: "latest"}, "gpt-unbound", "", "", nil,
		ChatOptions{APIProtocol: APIProtocolOpenAIChatCompletions, Tools: []ChatTool{{Type: ChatToolWebSearch}}, ToolChoice: "auto"}, ChatStreamObserver{})
	if apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("error=%v, want validation failure", err)
	}
	if relay.called {
		t.Fatal("unbound model must fail before relay")
	}
}

func TestChatSendRejectsSelectedProtocolWhenRelayCannotAcceptOptions(t *testing.T) {
	relay := &chatFakeRelay{}
	uc := newChatUC(relay)

	_, err := uc.SendMessageWithOptions(
		context.Background(), 7, nil, &Message{Role: "user", Content: "hello"},
		"gpt-5.6-sol", "", "", nil,
		ChatOptions{APIProtocol: APIProtocolOpenAIResponses}, ChatStreamObserver{},
	)
	if got := apierr.From(err).Code; got != apierr.InternalError {
		t.Fatalf("error = %v, want InternalError", err)
	}
	if relay.called {
		t.Fatal("relay without options support must not receive an option-less fallback call")
	}
}

func TestNormalizeChatOptions(t *testing.T) {
	got, err := normalizeChatOptions(ChatOptions{APIProtocol: " OPENAI_RESPONSES ", Tools: []ChatTool{{Type: " WEB_SEARCH "}}})
	if err != nil || got.APIProtocol != APIProtocolOpenAIResponses || len(got.Tools) != 1 || got.Tools[0].Type != ChatToolWebSearch || got.ToolChoice != "auto" {
		t.Fatalf("normalizeChatOptions() = %#v, %v", got, err)
	}
	pinned, err := normalizeChatOptions(ChatOptions{APIProtocol: APIProtocolOpenAIChatCompletions, ProviderID: 91})
	if err != nil || pinned.APIProtocol != APIProtocolOpenAIChatCompletions || pinned.ProviderID != 91 {
		t.Fatalf("normalizeChatOptions() dropped provider pin: %#v, %v", pinned, err)
	}
	for _, invalid := range []ChatOptions{
		{APIProtocol: "gemini_generate_content"},
		{APIProtocol: "future_protocol"},
		{ToolChoice: "auto"},
		{Tools: []ChatTool{{Type: "code_interpreter"}}},
		{Tools: []ChatTool{{Type: ChatToolWebSearch}}, ToolChoice: "required"},
	} {
		if _, err := normalizeChatOptions(invalid); err == nil {
			t.Fatalf("normalizeChatOptions(%#v) unexpectedly succeeded", invalid)
		}
	}
}

func TestSupportedChatToolAPIProtocolsPreservesCatalogOrder(t *testing.T) {
	model := chatToolModel("gpt-5", "OpenAI", APIProtocolOpenAIResponses)
	model.APIProtocols = []string{APIProtocolOpenAIResponses, APIProtocolOpenAIChatCompletions, APIProtocolAnthropicMessages}
	got := SupportedChatToolAPIProtocols(model, ChatToolWebSearch)
	want := []string{APIProtocolOpenAIResponses, APIProtocolOpenAIChatCompletions, APIProtocolAnthropicMessages}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SupportedChatToolAPIProtocols() = %#v", got)
	}
}

func TestSupportedChatToolsIsFailClosed(t *testing.T) {
	tests := []struct {
		name  string
		model *CatalogModel
		want  bool
	}{
		{"OpenAI responses only", chatToolModel("gpt-5", "OpenAI", APIProtocolOpenAIResponses), true},
		{"Anthropic messages only", chatToolModel("claude-sonnet", "Anthropic", APIProtocolAnthropicMessages), true},
		{"Gemini native only", chatToolModel("gemini-3", "Google", APIProtocolGeminiGenerateContent), false},
		{"Zhipu native", chatToolModel("glm-5.2", "Zhipu AI", APIProtocolOpenAIChatCompletions), true},
		{"Qwen responses only", chatToolModel("qwen3.7-max", "Alibaba", APIProtocolOpenAIResponses), true},
		{"DeepSeek Chat compatible", chatToolModel("deepseek-v4-pro", "DeepSeek", APIProtocolOpenAIChatCompletions), true},
		{"Kimi Chat compatible", chatToolModel("kimi-k3", "Moonshot", APIProtocolOpenAIChatCompletions), true},
		{"MiniMax messages only", chatToolModel("minimax-m3", "MiniMax", APIProtocolAnthropicMessages), true},
		{"Aggregator Chat compatible", chatToolModel("other", "Other", APIProtocolOpenAIChatCompletions), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SupportedChatTools(tt.model)
			if (len(got) == 1 && got[0] == ChatToolWebSearch) != tt.want {
				t.Fatalf("SupportedChatTools() = %#v, want support=%v", got, tt.want)
			}
		})
	}
}

func chatToolModel(slug, family, protocol string) *CatalogModel {
	return &CatalogModel{Slug: slug, Family: family, APIProtocols: []string{protocol}, ModalityOutput: []string{"text"}, BillingUnit: "per_1m_tokens", Status: "live"}
}
