package biz

import (
	"context"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type chatFakeRelay struct {
	gotModel           string
	gotPrompt          string
	gotSystemPrompt    string
	gotReasoningEffort string
	gotHistory         []*Message
	called             bool
	err                error
	result             *RelayResult
}

type chatOptionsAttachmentRelay struct {
	chatFakeRelay
	prompt  *Message
	history []*Message
	options ChatOptions
}

func TestNormalizeChatHistoryPreservesBoundedAssistantReasoning(t *testing.T) {
	history, err := normalizeChatHistory([]*Message{
		{Role: "user", Content: "question"},
		{Role: "assistant", Content: "answer", ReasoningContent: "preserved thinking"},
	})
	if err != nil {
		t.Fatalf("normalizeChatHistory() error = %v", err)
	}
	if len(history) != 2 || history[1].ReasoningContent != "preserved thinking" {
		t.Fatalf("normalizeChatHistory() = %+v, want preserved assistant reasoning", history)
	}
	if _, err := normalizeChatHistory([]*Message{{
		Role: "user", Content: "question", ReasoningContent: "client supplied thinking",
	}}); err == nil {
		t.Fatal("normalizeChatHistory() error = nil, want user reasoning_content rejected")
	}
}

func (r *chatOptionsAttachmentRelay) StreamMessageWithOptions(_ context.Context, model string, history []*Message, prompt *Message, _, _ string, options ChatOptions, _ ChatStreamObserver) (*RelayResult, error) {
	r.called = true
	r.gotModel = model
	r.prompt = prompt
	r.history = history
	r.options = options
	return &RelayResult{Content: "ok", RequestID: "req-chat-attachment"}, nil
}

func (r *chatFakeRelay) Stream(_ context.Context, model string, history []*Message, prompt, systemPrompt, reasoningEffort string, observer ChatStreamObserver) (*RelayResult, error) {
	r.called = true
	r.gotModel = model
	r.gotPrompt = prompt
	r.gotSystemPrompt = systemPrompt
	r.gotReasoningEffort = reasoningEffort
	r.gotHistory = history
	if r.err != nil {
		return r.result, r.err
	}
	if observer.OnMetadata != nil {
		observer.OnMetadata(ChatStreamMetadata{RequestID: "11111111-1111-1111-1111-111111111111", Model: model})
	}
	if observer.OnDelta != nil {
		observer.OnDelta("ok")
	}
	if observer.OnReasoningDelta != nil {
		observer.OnReasoningDelta("why")
	}
	return &RelayResult{
		Content: "ok", ReasoningContent: "why", TokensInput: 1, TokensOutput: 2,
		TokensReasoning: 1, RequestID: "11111111-1111-1111-1111-111111111111",
	}, nil
}

func TestChatSendPreservesRequestIDWhenStreamFails(t *testing.T) {
	relay := &chatFakeRelay{
		result: &RelayResult{RequestID: "req-interrupted-123"},
		err:    apierr.New(apierr.UpstreamError, "stream interrupted"),
	}
	uc := newChatUC(relay)

	usage, err := uc.Send(context.Background(), 7, nil, "hi", "gpt-5.5", "", "", nil, ChatStreamObserver{})
	if err == nil {
		t.Fatal("Send() error = nil, want upstream error")
	}
	if usage == nil || usage.RequestID != "req-interrupted-123" {
		t.Fatalf("Send() usage = %+v, want request ID on interrupted stream", usage)
	}
}

func TestChatSendPreservesSafeUpstreamError(t *testing.T) {
	relayErr := apierr.New(apierr.ValidationFailed, "model not allowed for this api key: gpt-5.5").
		WithDetails(map[string]any{"upstream_code": "model_not_allowed"})
	relay := &chatFakeRelay{
		result: &RelayResult{RequestID: "req-model-not-allowed"},
		err:    relayErr,
	}
	uc := newChatUC(relay)

	usage, err := uc.Send(context.Background(), 7, nil, "hi", "gpt-5.5", "", "", nil, ChatStreamObserver{})
	if usage == nil || usage.RequestID != "req-model-not-allowed" {
		t.Fatalf("Send() usage = %+v, want request ID", usage)
	}
	appErr := apierr.From(err)
	if appErr.Message != relayErr.Message || appErr.Details["upstream_code"] != "model_not_allowed" {
		t.Fatalf("Send() error = %+v, want preserved upstream error", appErr)
	}
}

func TestChatSendPreservesInsufficientBalance(t *testing.T) {
	relayErr := apierr.New(apierr.InsufficientBalance, "insufficient balance").
		WithDetails(map[string]any{"upstream_code": "insufficient_balance"})
	relay := &chatFakeRelay{
		result: &RelayResult{RequestID: "req-insufficient-balance"},
		err:    relayErr,
	}
	uc := newChatUC(relay)

	usage, err := uc.Send(context.Background(), 7, nil, "hi", "gpt-5.5", "", "", nil, ChatStreamObserver{})
	if usage == nil || usage.RequestID != "req-insufficient-balance" {
		t.Fatalf("Send() usage = %+v, want request ID", usage)
	}
	appErr := apierr.From(err)
	if appErr.Code != apierr.InsufficientBalance || appErr.Details["upstream_code"] != "insufficient_balance" {
		t.Fatalf("Send() error = %+v, want preserved insufficient balance", appErr)
	}
}

func TestChatSendPreservesModelNotAvailable(t *testing.T) {
	relayErr := apierr.New(apierr.ModelNotAvailable,
		"no enabled provider offer is available for this model; ask an administrator to connect a supplier")
	relay := &chatFakeRelay{err: relayErr}
	uc := newChatUC(relay)

	_, err := uc.Send(context.Background(), 7, nil, "hi", "gpt-5.5", "", "", nil, ChatStreamObserver{})
	appErr := apierr.From(err)
	if appErr.Code != apierr.ModelNotAvailable || appErr.Message != relayErr.Message {
		t.Fatalf("Send() error = %+v, want preserved ModelNotAvailable", appErr)
	}
}

func TestChatSendPreservesModelValidationError(t *testing.T) {
	relay := &chatFakeRelay{err: apierr.New(apierr.ValidationFailed, "model is not available")}
	uc := newChatUC(relay)

	_, err := uc.Send(context.Background(), 7, nil, "hi", "image-model", "", "", nil, ChatStreamObserver{})
	if got := apierr.From(err).Code; got != apierr.ValidationFailed {
		t.Fatalf("error = %v, want ValidationFailed", err)
	}
}

type chatModelAuthorizerStub struct {
	allowed      bool
	toolEnabled  bool
	toolDisabled bool
	err          error
}

func (s *chatModelAuthorizerStub) IsAuthorized(context.Context, string) (bool, error) {
	return s.allowed, s.err
}

func (s *chatModelAuthorizerStub) VisibleChatModels(context.Context) ([]*CatalogModel, string, error) {
	return nil, "", s.err
}

func (s *chatModelAuthorizerStub) SupportsTool(context.Context, string, string) (bool, error) {
	if s.toolDisabled {
		return false, s.err
	}
	return s.toolEnabled || s.allowed, s.err
}

func newChatUC(relay ChatRelay) *ChatUsecase {
	identity := NewIdentityUsecase(&keyIdentityRepo{roles: map[int64]string{7: RoleMember}})
	return NewChatUsecase(identity, relay, &chatModelAuthorizerStub{allowed: true}, nil)
}

func TestChatSendForwardsWithoutPlatformCatalogCheck(t *testing.T) {
	relay := &chatFakeRelay{}
	identity := NewIdentityUsecase(&keyIdentityRepo{roles: map[int64]string{7: RoleMember}})
	uc := NewChatUsecase(identity, relay, &chatModelAuthorizerStub{allowed: false}, nil)

	_, err := uc.Send(context.Background(), 7, nil, "hi", "minimax-m3", "", "", nil, ChatStreamObserver{})
	if err != nil {
		t.Fatalf("Send() error = %v", err)
	}
	if !relay.called || relay.gotModel != "minimax-m3" {
		t.Fatalf("playground send = model=%q called=%v", relay.gotModel, relay.called)
	}
}

func TestChatSendPinnedProviderAllowsSupplyOnlyModel(t *testing.T) {
	relay := &chatOptionsAttachmentRelay{}
	identity := NewIdentityUsecase(&keyIdentityRepo{roles: map[int64]string{7: RoleMember}})
	uc := NewChatUsecase(identity, relay, &chatModelAuthorizerStub{allowed: false}, nil)

	_, err := uc.SendMessageWithOptions(
		context.Background(), 7, nil, &Message{Role: "user", Content: "hi"},
		"minimax-m3", "", "", nil, ChatOptions{ProviderID: 91}, ChatStreamObserver{},
	)
	if err != nil {
		t.Fatalf("SendMessageWithOptions() error = %v", err)
	}
	if !relay.called || relay.gotModel != "minimax-m3" || relay.options.ProviderID != 91 {
		t.Fatalf("pinned playground send = model=%q provider=%d called=%v", relay.gotModel, relay.options.ProviderID, relay.called)
	}
}

func TestChatSendIsStatelessAndForwardsClientHistory(t *testing.T) {
	const userID = int64(7)
	relay := &chatFakeRelay{}
	uc := newChatUC(relay)
	history := []*Message{{Role: "user", Content: "first"}, {Role: "assistant", Content: "second"}}

	// api_key_id stays accepted for wire compatibility and must be ignored.
	selectedKeyID := int64(91)
	usage, err := uc.Send(context.Background(), userID, &selectedKeyID, "hi", "gpt-5.5", "be concise", "high", history, ChatStreamObserver{})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if !relay.called {
		t.Fatal("relay was not called")
	}
	if relay.gotModel != "gpt-5.5" || relay.gotPrompt != "hi" {
		t.Fatalf("relay request = model %q prompt %q", relay.gotModel, relay.gotPrompt)
	}
	if relay.gotSystemPrompt != "be concise" || relay.gotReasoningEffort != "high" {
		t.Fatalf("relay options = system %q reasoning %q", relay.gotSystemPrompt, relay.gotReasoningEffort)
	}
	if len(relay.gotHistory) != 2 || relay.gotHistory[0].Content != "first" || relay.gotHistory[1].Content != "second" {
		t.Fatalf("relay history = %+v", relay.gotHistory)
	}
	if usage.RequestID == "" || usage.TokensInput != 1 || usage.TokensOutput != 2 || usage.TokensReasoning != 1 {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestChatSendRejectsNonMemberBeforeRelay(t *testing.T) {
	relay := &chatFakeRelay{}
	uc := newChatUC(relay)

	_, err := uc.Send(context.Background(), 8, nil, "hi", "gpt-5.5", "", "", nil, ChatStreamObserver{})
	if got := apierr.From(err).Code; got != apierr.PermissionDenied {
		t.Fatalf("platform membership error = %v, want PermissionDenied", err)
	}
	if relay.called {
		t.Fatal("relay must not run for a non-member")
	}
}

func TestChatSendRequiresModelSlug(t *testing.T) {
	relay := &chatFakeRelay{}
	uc := newChatUC(relay)

	_, err := uc.Send(context.Background(), 7, nil, "hi", "", "", "", nil, ChatStreamObserver{})
	if got := apierr.From(err).Code; got != apierr.ValidationFailed {
		t.Fatalf("model error = %v, want ValidationFailed", err)
	}
	if relay.called {
		t.Fatal("relay must not run without a model")
	}
}

func TestChatSendRejectsInvalidReasoningEffort(t *testing.T) {
	relay := &chatFakeRelay{}
	uc := newChatUC(relay)

	_, err := uc.Send(context.Background(), 7, nil, "hi", "gpt-5.5", "", "extreme", nil, ChatStreamObserver{})
	if got := apierr.From(err).Code; got != apierr.ValidationFailed {
		t.Fatalf("error = %v, want ValidationFailed", err)
	}
	if relay.called {
		t.Fatal("relay must not be called for invalid reasoning effort")
	}
}

func TestChatSendRejectsInvalidHistoryBeforeRelay(t *testing.T) {
	relay := &chatFakeRelay{}
	uc := newChatUC(relay)

	_, err := uc.Send(context.Background(), 7, nil, "hi", "gpt-5.5", "", "", []*Message{{Role: "system", Content: "not allowed"}}, ChatStreamObserver{})
	if got := apierr.From(err).Code; got != apierr.ValidationFailed {
		t.Fatalf("error = %v, want ValidationFailed", err)
	}
	if relay.called {
		t.Fatal("relay must not be called for invalid history")
	}
}
