package biz

import (
	"context"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type chatFakeRelay struct {
	gotAPIKey          string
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

func (r *chatOptionsAttachmentRelay) StreamMessageWithOptions(_ context.Context, apiKey, model string, history []*Message, prompt *Message, _, _ string, options ChatOptions, _ ChatStreamObserver) (*RelayResult, error) {
	r.called = true
	r.gotAPIKey = apiKey
	r.gotModel = model
	r.prompt = prompt
	r.history = history
	r.options = options
	return &RelayResult{Content: "ok", RequestID: "req-chat-attachment"}, nil
}

func (r *chatFakeRelay) Stream(_ context.Context, apiKey, model string, history []*Message, prompt, systemPrompt, reasoningEffort string, observer ChatStreamObserver) (*RelayResult, error) {
	r.called = true
	r.gotAPIKey = apiKey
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
	uc := newChatUC(relay, &chatFakeKeys{secret: "sk-apg-test"})

	usage, err := uc.Send(context.Background(), 7, 3, nil, "hi", "gpt-5.5", "", "", nil, ChatStreamObserver{})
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
	uc := newChatUC(relay, &chatFakeKeys{secret: "sk-apg-test"})

	usage, err := uc.Send(context.Background(), 7, 3, nil, "hi", "gpt-5.5", "", "", nil, ChatStreamObserver{})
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
	uc := newChatUC(relay, &chatFakeKeys{secret: "sk-apg-test"})

	usage, err := uc.Send(context.Background(), 7, 3, nil, "hi", "gpt-5.5", "", "", nil, ChatStreamObserver{})
	if usage == nil || usage.RequestID != "req-insufficient-balance" {
		t.Fatalf("Send() usage = %+v, want request ID", usage)
	}
	appErr := apierr.From(err)
	if appErr.Code != apierr.InsufficientBalance || appErr.Details["upstream_code"] != "insufficient_balance" {
		t.Fatalf("Send() error = %+v, want preserved insufficient balance", appErr)
	}
}

func TestChatSendPreservesModelValidationError(t *testing.T) {
	relay := &chatFakeRelay{err: apierr.New(apierr.ValidationFailed, "model is not available")}
	uc := newChatUC(relay, &chatFakeKeys{secret: "sk-apg-test"})

	_, err := uc.Send(context.Background(), 7, 3, nil, "hi", "image-model", "", "", nil, ChatStreamObserver{})
	if got := apierr.From(err).Code; got != apierr.ValidationFailed {
		t.Fatalf("error = %v, want ValidationFailed", err)
	}
}

type chatFakeKeys struct {
	secret         string
	err            error
	gotUserID      int64
	gotWorkspaceID int64
	gotKeyID       *int64
}

type chatModelAuthorizerStub struct {
	allowed      bool
	toolEnabled  bool
	toolDisabled bool
	err          error
}

func (s *chatModelAuthorizerStub) IsAuthorized(context.Context, int64, string) (bool, error) {
	return s.allowed, s.err
}

func (s *chatModelAuthorizerStub) VisibleChatModels(context.Context, int64) ([]*CatalogModel, string, error) {
	return nil, "", s.err
}

func (s *chatModelAuthorizerStub) SupportsTool(context.Context, string, string) (bool, error) {
	if s.toolDisabled {
		return false, s.err
	}
	return s.toolEnabled || s.allowed, s.err
}

func (f *chatFakeKeys) ResolveForChat(_ context.Context, userID, workspaceID int64, keyID *int64) (string, error) {
	f.gotUserID = userID
	f.gotWorkspaceID = workspaceID
	f.gotKeyID = keyID
	return f.secret, f.err
}

func newChatUC(relay ChatRelay, keys ChatAPIKeyResolver) *ChatUsecase {
	wsRepo := newWorkspaceTestRepo()
	wsRepo.roles[[2]int64{7, 3}] = RoleMember
	ws := NewWorkspaceUsecase(wsRepo, nil, nil, nil, nil, log.DefaultLogger)
	return NewChatUsecase(ws, relay, keys, &chatModelAuthorizerStub{allowed: true})
}

func TestChatSendRejectsWorkspaceUnauthorizedModelBeforeResolvingKey(t *testing.T) {
	relay := &chatFakeRelay{}
	keys := &chatFakeKeys{secret: "sk-apg-test"}
	wsRepo := newWorkspaceTestRepo()
	wsRepo.roles[[2]int64{7, 3}] = RoleMember
	ws := NewWorkspaceUsecase(wsRepo, nil, nil, nil, nil, log.DefaultLogger)
	uc := NewChatUsecase(ws, relay, keys, &chatModelAuthorizerStub{allowed: false})

	_, err := uc.Send(context.Background(), 7, 3, nil, "hi", "private-model", "", "", nil, ChatStreamObserver{})
	if got := apierr.From(err).Code; got != apierr.ModelNotAvailable {
		t.Fatalf("error = %v, want ModelNotAvailable", err)
	}
	if relay.called || keys.gotUserID != 0 {
		t.Fatal("unauthorized model must be rejected before key resolution and relay")
	}
}

func TestChatSendIsStatelessAndForwardsClientHistory(t *testing.T) {
	const userID, wsID = int64(7), int64(3)
	relay := &chatFakeRelay{}
	keys := &chatFakeKeys{secret: "sk-apg-test-secret-123"}
	uc := newChatUC(relay, keys)
	history := []*Message{{Role: "user", Content: "first"}, {Role: "assistant", Content: "second"}}

	selectedKeyID := int64(91)
	usage, err := uc.Send(context.Background(), userID, wsID, &selectedKeyID, "hi", "gpt-5.5", "be concise", "high", history, ChatStreamObserver{})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if !relay.called {
		t.Fatal("relay was not called")
	}
	if relay.gotAPIKey != keys.secret || relay.gotModel != "gpt-5.5" || relay.gotPrompt != "hi" {
		t.Fatalf("relay request = key %q model %q prompt %q", relay.gotAPIKey, relay.gotModel, relay.gotPrompt)
	}
	if relay.gotSystemPrompt != "be concise" || relay.gotReasoningEffort != "high" {
		t.Fatalf("relay options = system %q reasoning %q", relay.gotSystemPrompt, relay.gotReasoningEffort)
	}
	if len(relay.gotHistory) != 2 || relay.gotHistory[0].Content != "first" || relay.gotHistory[1].Content != "second" {
		t.Fatalf("relay history = %+v", relay.gotHistory)
	}
	if keys.gotUserID != userID || keys.gotWorkspaceID != wsID {
		t.Fatalf("key resolver scope = user %d workspace %d", keys.gotUserID, keys.gotWorkspaceID)
	}
	if keys.gotKeyID == nil || *keys.gotKeyID != selectedKeyID {
		t.Fatalf("key resolver id = %v, want %d", keys.gotKeyID, selectedKeyID)
	}
	if usage.RequestID == "" || usage.TokensInput != 1 || usage.TokensOutput != 2 || usage.TokensReasoning != 1 {
		t.Fatalf("usage = %+v", usage)
	}
}

func TestChatSendRejectsNonMemberBeforeResolvingKey(t *testing.T) {
	relay := &chatFakeRelay{}
	keys := &chatFakeKeys{secret: "sk-apg-test"}
	uc := newChatUC(relay, keys)

	_, err := uc.Send(context.Background(), 7, 4, nil, "hi", "gpt-5.5", "", "", nil, ChatStreamObserver{})
	if got := apierr.From(err).Code; got != apierr.WorkspaceForbidden {
		t.Fatalf("workspace membership error = %v, want WorkspaceForbidden", err)
	}
	if relay.called || keys.gotUserID != 0 {
		t.Fatal("relay and key resolution must not run for a non-member")
	}
}

func TestChatSendRequiresModelSlug(t *testing.T) {
	relay := &chatFakeRelay{}
	keys := &chatFakeKeys{secret: "sk-apg-test"}
	uc := newChatUC(relay, keys)

	_, err := uc.Send(context.Background(), 7, 3, nil, "hi", "", "", "", nil, ChatStreamObserver{})
	if got := apierr.From(err).Code; got != apierr.ValidationFailed {
		t.Fatalf("model error = %v, want ValidationFailed", err)
	}
	if relay.called || keys.gotUserID != 0 {
		t.Fatal("relay and key resolution must not run without a model")
	}
}

func TestChatSendErrorsWhenNoActiveKey(t *testing.T) {
	relay := &chatFakeRelay{}
	keys := &chatFakeKeys{err: apierr.New(apierr.APIKeyRequired, "no active key")}
	uc := newChatUC(relay, keys)

	_, err := uc.Send(context.Background(), 7, 3, nil, "hi", "gpt-5.5", "", "", nil, ChatStreamObserver{})
	if got := apierr.From(err).Code; got != apierr.APIKeyRequired {
		t.Fatalf("error = %v, want APIKeyRequired", err)
	}
	if relay.called {
		t.Fatal("relay must not be called when key resolution fails")
	}
}

func TestChatSendRejectsInvalidReasoningEffort(t *testing.T) {
	relay := &chatFakeRelay{}
	uc := newChatUC(relay, &chatFakeKeys{secret: "sk-apg-test"})

	_, err := uc.Send(context.Background(), 7, 3, nil, "hi", "gpt-5.5", "", "extreme", nil, ChatStreamObserver{})
	if got := apierr.From(err).Code; got != apierr.ValidationFailed {
		t.Fatalf("error = %v, want ValidationFailed", err)
	}
	if relay.called {
		t.Fatal("relay must not be called for invalid reasoning effort")
	}
}

func TestChatSendRejectsInvalidHistoryBeforeRelay(t *testing.T) {
	relay := &chatFakeRelay{}
	uc := newChatUC(relay, &chatFakeKeys{secret: "sk-apg-test"})

	_, err := uc.Send(context.Background(), 7, 3, nil, "hi", "gpt-5.5", "", "", []*Message{{Role: "system", Content: "not allowed"}}, ChatStreamObserver{})
	if got := apierr.From(err).Code; got != apierr.ValidationFailed {
		t.Fatalf("error = %v, want ValidationFailed", err)
	}
	if relay.called {
		t.Fatal("relay must not be called for invalid history")
	}
}
