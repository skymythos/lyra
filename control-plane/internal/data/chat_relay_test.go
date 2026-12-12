package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type chatLogCapture struct {
	entries []map[string]any
}

func (c *chatLogCapture) Log(level log.Level, keyvals ...any) error {
	entry := map[string]any{"level": level.String()}
	for index := 0; index+1 < len(keyvals); index += 2 {
		entry[fmt.Sprint(keyvals[index])] = keyvals[index+1]
	}
	c.entries = append(c.entries, entry)
	return nil
}

func (c *chatLogCapture) event(message string) map[string]any {
	for _, entry := range c.entries {
		if entry["msg"] == message {
			return entry
		}
	}
	return nil
}

type chatCatalogStub struct {
	model *biz.CatalogModel
	err   error
}

// chatStaticSupply resolves one fixed provider endpoint for every request and
// echoes the requested model slug as the upstream model, mirroring how the
// relay historically forwarded the slug as the wire model name.
type chatStaticSupply struct {
	baseURL, apiKey string
	target          *biz.ChatSupplyTarget
	err             error
	protocols       []string
}

func (s *chatStaticSupply) SelectChatSupply(_ context.Context, modelSlug, protocol string) (*biz.ChatSupplyTarget, error) {
	s.protocols = append(s.protocols, protocol)
	if s.err != nil {
		return nil, s.err
	}
	if s.target != nil {
		return s.target, nil
	}
	return &biz.ChatSupplyTarget{BaseURL: s.baseURL, APIKey: s.apiKey, UpstreamModel: modelSlug}, nil
}

func TestNewChatRelayDefaultsToTenMinuteStreamIdleTimeout(t *testing.T) {
	relay, ok := NewChatRelay(nil, nil, nil, log.NewStdLogger(io.Discard)).(*chatRelay)
	if !ok {
		t.Fatal("NewChatRelay() did not return *chatRelay")
	}
	if relay.streamIdleTimeout != 10*time.Minute {
		t.Fatalf("streamIdleTimeout = %s, want 10m", relay.streamIdleTimeout)
	}
}

func (s chatCatalogStub) List(context.Context, biz.ModelFilter) ([]*biz.CatalogModel, error) {
	return nil, s.err
}

func (s chatCatalogStub) Get(context.Context, string) (*biz.CatalogModel, error) {
	return s.model, s.err
}

func (s chatCatalogStub) Top(context.Context, string, int) ([]*biz.CatalogModel, error) {
	return nil, s.err
}

func TestParseOpenAIStreamFrame(t *testing.T) {
	delta, reasoning, inTok, outTok, reasoningTok, err := parseOpenAIStreamFrame(`{"choices":[{"delta":{"content":"ok","reasoning_content":"why"}}],"usage":{"prompt_tokens":11,"completion_tokens":3,"completion_tokens_details":{"reasoning_tokens":2}}}`)
	if err != nil {
		t.Fatalf("parseOpenAIStreamFrame() error = %v", err)
	}
	if delta != "ok" || reasoning != "why" || inTok != 11 || outTok != 3 || reasoningTok != 2 {
		t.Fatalf("parseOpenAIStreamFrame() = (%q, %q, %d, %d, %d), want (ok, why, 11, 3, 2)", delta, reasoning, inTok, outTok, reasoningTok)
	}
}

func TestParseOpenAIStreamFrameReturnsEmbeddedError(t *testing.T) {
	_, _, _, _, _, err := parseOpenAIStreamFrame(`{"error":{"message":"temporarily unavailable","code":"upstream_unavailable"}}`)
	appErr := apierr.From(err)
	if appErr.Code != apierr.UpstreamError || appErr.Message != "temporarily unavailable" {
		t.Fatalf("parseOpenAIStreamFrame() error = %+v, want provider stream message", appErr)
	}
}

func TestChatRequestIDSupportsProviderHeaders(t *testing.T) {
	tests := []struct {
		name   string
		header string
		value  string
	}{
		{name: "OpenAI compatible", header: "X-Request-Id", value: "openai-request"},
		{name: "Anthropic", header: "Request-Id", value: "anthropic-request"},
		{name: "Gemini", header: "X-Goog-Request-Id", value: "gemini-request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header := make(http.Header)
			header.Set(tt.header, tt.value)
			if got := chatRequestID(header); got != tt.value {
				t.Fatalf("chatRequestID() = %q, want %q", got, tt.value)
			}
		})
	}
}

func TestChatRequestIDRejectsUnsafeProviderHeaders(t *testing.T) {
	for _, value := range []string{
		"request id with spaces",
		"sk-secretvalue123456",
		strings.Repeat("x", 201),
	} {
		header := make(http.Header)
		header.Set("X-Request-Id", value)
		if got := chatRequestID(header); got != "" {
			t.Fatalf("chatRequestID(%q) = %q, want empty", value, got)
		}
	}
}

func TestChatRelayEmitsMetadataBeforeContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Request-ID"); got != "platform-request-1" {
			t.Fatalf("request id header = %q", got)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "req-meta-123")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	events := make([]string, 0, 2)
	relay := &chatRelay{http: server.Client(), supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	ctx := context.WithValue(context.Background(), middleware.CtxRequestID, "platform-request-1")
	_, err := relay.streamUpstream(ctx, nil, "gpt-5.5", nil, "hello", "", "", biz.ChatStreamObserver{
		OnMetadata: func(metadata biz.ChatStreamMetadata) { events = append(events, "meta:"+metadata.RequestID) },
		OnDelta:    func(delta string) { events = append(events, "chunk:"+delta) },
	})
	if err != nil {
		t.Fatalf("streamUpstream() error = %v", err)
	}
	if got, want := strings.Join(events, ","), "meta:req-meta-123,chunk:ok"; got != want {
		t.Fatalf("events = %q, want %q", got, want)
	}
}

func TestChatRelayRejectsReasoningOnlyCompletedResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "req-reasoning-only")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"analysis\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	logs := &chatLogCapture{}
	relay := &chatRelay{http: server.Client(), supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log: log.NewHelper(logs)}
	result, err := relay.streamUpstream(context.Background(), nil, "deepseek-v4-flash", nil, "hello", "", "", biz.ChatStreamObserver{})

	if err == nil {
		t.Fatal("streamUpstream() error = nil, want empty final response rejection")
	}
	if got := apierr.From(err).Code; got != apierr.UpstreamError {
		t.Fatalf("error code = %q, want %q", got, apierr.UpstreamError)
	}
	if result == nil || result.Content != "" || result.ReasoningContent != "analysis" {
		t.Fatalf("result = %#v, want preserved reasoning and empty content", result)
	}
	if event := logs.event("chat_relay_empty_response"); event == nil {
		t.Fatalf("missing chat_relay_empty_response event: %#v", logs.entries)
	}
}

func TestChatRelayRenewsIdleTimeoutOnEverySSEEvent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "req-active-stream")
		flusher := w.(http.Flusher)
		for index := 0; index < 6; index++ {
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
			flusher.Flush()
			time.Sleep(15 * time.Millisecond)
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer server.Close()

	relay := NewChatRelay(&conf.Data{GatewayInternal: &conf.GatewayInternal{
		ResponseHeaderTimeout:   "100ms",
		StreamFirstEventTimeout: "100ms",
		StreamIdleTimeout:       "40ms",
		MaxStreamDuration:       "500ms",
	}}, nil, &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log.NewStdLogger(io.Discard))
	result, err := relay.Stream(context.Background(), "gpt-5.5", nil, "hello", "", "", biz.ChatStreamObserver{})
	if err != nil {
		t.Fatalf("Stream() error = %v", err)
	}
	if result.Content != "xxxxxx" {
		t.Fatalf("content = %q, want six active frames", result.Content)
	}
}

func TestChatRelayStopsWhenFirstSSEEventDoesNotArrive(t *testing.T) {
	upstreamCanceled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "req-first-event-timeout")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(upstreamCanceled)
	}))
	defer server.Close()

	relay := NewChatRelay(&conf.Data{GatewayInternal: &conf.GatewayInternal{
		ResponseHeaderTimeout:   "100ms",
		StreamFirstEventTimeout: "30ms",
		StreamIdleTimeout:       "200ms",
		MaxStreamDuration:       "500ms",
	}}, nil, &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log.NewStdLogger(io.Discard))
	result, err := relay.Stream(context.Background(), "gpt-5.5", nil, "hello", "", "", biz.ChatStreamObserver{})
	if !errors.Is(err, errChatStreamFirstEventTimeout) {
		t.Fatalf("Stream() error = %v, want first-event timeout", err)
	}
	if result == nil || result.RequestID != "req-first-event-timeout" {
		t.Fatalf("result = %+v, want request ID", result)
	}
	select {
	case <-upstreamCanceled:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("first-event timeout did not cancel the upstream request")
	}
}

func TestChatRelayStopsAfterFrameIdleTimeout(t *testing.T) {
	upstreamCanceled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "req-idle-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(upstreamCanceled)
	}))
	defer server.Close()

	relay := NewChatRelay(&conf.Data{GatewayInternal: &conf.GatewayInternal{
		ResponseHeaderTimeout: "100ms",
		StreamIdleTimeout:     "30ms",
		MaxStreamDuration:     "500ms",
	}}, nil, &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log.NewStdLogger(io.Discard))
	result, err := relay.Stream(context.Background(), "gpt-5.5", nil, "hello", "", "", biz.ChatStreamObserver{})
	if !errors.Is(err, errChatStreamIdleTimeout) {
		t.Fatalf("Stream() error = %v, want idle timeout", err)
	}
	if result == nil || result.RequestID != "req-idle-stream" || result.Content != "partial" {
		t.Fatalf("result = %+v, want partial content and request ID", result)
	}
	select {
	case <-upstreamCanceled:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("idle timeout did not cancel the upstream request")
	}
}

func TestChatRelayPropagatesClientCancellation(t *testing.T) {
	upstreamCanceled := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "req-client-cancel")
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(upstreamCanceled)
	}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	metadataReceived := make(chan struct{})
	relay := NewChatRelay(&conf.Data{GatewayInternal: &conf.GatewayInternal{
		ResponseHeaderTimeout: "100ms",
		StreamIdleTimeout:     "500ms",
		MaxStreamDuration:     "1s",
	}}, nil, &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log.NewStdLogger(io.Discard))
	resultCh := make(chan error, 1)
	go func() {
		_, err := relay.Stream(ctx, "gpt-5.5", nil, "hello", "", "", biz.ChatStreamObserver{
			OnMetadata: func(biz.ChatStreamMetadata) { close(metadataReceived) },
		})
		resultCh <- err
	}()
	<-metadataReceived
	cancel()

	if err := <-resultCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("Stream() error = %v, want context canceled", err)
	}
	select {
	case <-upstreamCanceled:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("client cancellation did not reach the upstream request")
	}
}

func TestChatRelayEnforcesMaximumDurationEvenWhenFramesStayActive(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "req-max-duration")
		flusher := w.(http.Flusher)
		for {
			select {
			case <-r.Context().Done():
				return
			default:
				_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"x\"}}]}\n\n")
				flusher.Flush()
				time.Sleep(10 * time.Millisecond)
			}
		}
	}))
	defer server.Close()

	relay := NewChatRelay(&conf.Data{GatewayInternal: &conf.GatewayInternal{
		ResponseHeaderTimeout: "100ms",
		StreamIdleTimeout:     "30ms",
		MaxStreamDuration:     "70ms",
	}}, nil, &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log.NewStdLogger(io.Discard))
	result, err := relay.Stream(context.Background(), "gpt-5.5", nil, "hello", "", "", biz.ChatStreamObserver{})
	if !errors.Is(err, errChatMaxDuration) {
		t.Fatalf("Stream() error = %v, want maximum duration", err)
	}
	if result == nil || result.RequestID != "req-max-duration" || result.Content == "" {
		t.Fatalf("result = %+v, want active partial stream metadata", result)
	}
}

func TestChatRelayRetriesTransientStatusBeforeStreaming(t *testing.T) {
	var attempts atomic.Int32
	var requestBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestBody, _ = io.ReadAll(r.Body)
		if attempts.Add(1) < 3 {
			http.Error(w, "provider temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "11111111-1111-1111-1111-111111111111")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	relay := &chatRelay{
		http:   server.Client(),
		supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"},
		log:    log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	result, err := relay.streamUpstream(context.Background(), nil, "gpt-5.5", nil, "hello", "", "high", biz.ChatStreamObserver{})
	if err != nil {
		t.Fatalf("streamUpstream() error = %v", err)
	}
	if result.Content != "ok" {
		t.Fatalf("streamUpstream() full = %q, want ok", result.Content)
	}
	if result.RequestID != "11111111-1111-1111-1111-111111111111" {
		t.Fatalf("streamUpstream() request ID = %q", result.RequestID)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
	var sent map[string]any
	if err := json.Unmarshal(requestBody, &sent); err != nil {
		t.Fatalf("decode upstream request: %v", err)
	}
	if sent["reasoning_effort"] != "high" {
		t.Fatalf("reasoning_effort = %v, want high", sent["reasoning_effort"])
	}
}

func TestChatRelaySendsReasoningEffortToPinnedOpenAIProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode upstream request: %v", err)
		}
		if r.URL.Path != "/v1/chat/completions" || body["model"] != "gpt-upstream" || body["reasoning_effort"] != "low" {
			t.Errorf("upstream path = %q, body = %#v", r.URL.Path, body)
		}
		if _, exists := body["model_extra"]; exists {
			t.Errorf("unexpected model_extra field: %#v", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()

	supply := &chatPinSupply{target: &biz.ChatSupplyTarget{
		Protocol: "openai_chat_completions", BaseURL: server.URL, APIKey: "test-key", UpstreamModel: "gpt-upstream",
	}}
	relay := &chatRelay{http: server.Client(), supply: supply, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	result, err := relay.StreamMessageWithOptions(
		context.Background(), "gpt-5.1", nil, &biz.Message{Role: "user", Content: "hello"},
		"", "low", biz.ChatOptions{ProviderID: 91}, biz.ChatStreamObserver{},
	)
	if err != nil || result == nil || result.Content != "ok" {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	if supply.gotProvider != 91 {
		t.Fatalf("pinned provider = %d, want 91", supply.gotProvider)
	}
}

func TestChatRelayLogsSafeGatewayErrorDetails(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "gateway-request-503")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":{"code":"provider_overloaded","type":"server_error","message":"provider capacity temporarily exhausted"}}`)
	}))
	defer server.Close()

	logs := &chatLogCapture{}
	relay := &chatRelay{http: server.Client(), supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log: log.NewHelper(logs)}
	_, _ = relay.streamUpstream(context.Background(), nil, "gpt-5.5", nil, "hello", "", "", biz.ChatStreamObserver{})

	event := logs.event("chat_relay_upstream_status")
	if event == nil {
		t.Fatalf("missing chat_relay_upstream_status event: %#v", logs.entries)
	}
	for field, want := range map[string]any{
		"request_id": "gateway-request-503", "error_kind": "upstream_http_error",
		"upstream_error_code": "provider_overloaded", "upstream_error_type": "server_error",
		"upstream_error_message": "provider capacity temporarily exhausted",
	} {
		if got := event[field]; got != want {
			t.Errorf("%s = %#v, want %#v; event=%#v", field, got, want, event)
		}
	}
	if bodyBytes, ok := event["response_body_bytes"].(int); !ok || bodyBytes <= 0 {
		t.Errorf("response_body_bytes = %#v, want positive int", event["response_body_bytes"])
	}
}

func TestChatRelayLogsInterruptedStreamCause(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "gateway-stream-interrupted")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
	}))
	defer server.Close()

	logs := &chatLogCapture{}
	relay := &chatRelay{http: server.Client(), supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log: log.NewHelper(logs)}
	_, _ = relay.streamUpstream(context.Background(), nil, "gpt-5.5", nil, "hello", "", "", biz.ChatStreamObserver{})

	event := logs.event("chat_relay_stream_terminated")
	if event == nil {
		t.Fatalf("missing chat_relay_stream_terminated event: %#v", logs.entries)
	}
	for field, want := range map[string]any{
		"request_id": "gateway-stream-interrupted", "error_kind": "unexpected_eof",
		"protocol": chatProtocolOpenAI, "model": "gpt-5.5",
	} {
		if got := event[field]; got != want {
			t.Errorf("%s = %#v, want %#v; event=%#v", field, got, want, event)
		}
	}
	if got := fmt.Sprint(event["err"]); got != io.ErrUnexpectedEOF.Error() {
		t.Errorf("err = %q, want %q", got, io.ErrUnexpectedEOF)
	}
}

func TestParseChatUpstreamLogDetailsOmitsSecretMessage(t *testing.T) {
	details := parseChatUpstreamLogDetails([]byte(`{"error":{"code":"provider_failed","type":"server_error","message":"authorization: Bearer sk-secretvalue123456"}}`))
	if details.Code != "provider_failed" || details.Type != "server_error" {
		t.Fatalf("details = %+v", details)
	}
	if details.Message != "" {
		t.Fatalf("secret-bearing message was logged: %q", details.Message)
	}
}

func TestChatRelayFallsBackToChatCompletionsWhenDualProtocolGPTResponsesIsUnavailable(t *testing.T) {
	var chatAttempts atomic.Int32
	var responsesAttempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			chatAttempts.Add(1)
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), `"type":"image_url"`) ||
				!strings.Contains(string(body), `"url":"data:image/png;base64,iVBORw0KGgo="`) {
				t.Errorf("Chat Completions request missing image data URL: %s", body)
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("X-Request-Id", "req-gpt-image-chat-fallback")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"image ok\"}}]}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		case "/v1/responses":
			responsesAttempts.Add(1)
			http.Error(w, "provider temporarily unavailable", http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	model := &biz.CatalogModel{
		Slug: "gpt-5.6-sol", Family: "OpenAI", Status: "live", BillingUnit: "per_1m_tokens",
		APIProtocols:  []string{biz.APIProtocolOpenAIChatCompletions, biz.APIProtocolOpenAIResponses},
		ModalityInput: []string{"text", "image"}, ModalityOutput: []string{"text"},
	}
	relay := NewChatRelay(nil, chatCatalogStub{model: model}, &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log.NewStdLogger(io.Discard))
	attachmentRelay := relay.(biz.ChatAttachmentRelay)
	result, err := attachmentRelay.StreamMessage(context.Background(), model.Slug, nil, &biz.Message{
		Role: "user", Content: "describe this image", Attachments: []*biz.Attachment{{
			Filename: "pixel.png", MIMEType: "image/png", Representation: "native",
			Encoding: "base64", Data: "iVBORw0KGgo=", SizeBytes: 8,
		}},
	}, "", "", biz.ChatStreamObserver{})
	if err != nil {
		t.Fatalf("StreamMessage() error = %v", err)
	}
	if result.Content != "image ok" || result.RequestID != "req-gpt-image-chat-fallback" {
		t.Fatalf("result = %+v, want successful Chat Completions image fallback", result)
	}
	if got := chatAttempts.Load(); got != 1 {
		t.Fatalf("Chat Completions attempts = %d, want 1", got)
	}
	if got := responsesAttempts.Load(); got != chatUpstreamMaxAttempts {
		t.Fatalf("Responses attempts = %d, want %d", got, chatUpstreamMaxAttempts)
	}
}

func TestChatRelayForwardsNativeImageWithoutCatalogImageModality(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.URL.Path != "/v1/responses" {
			t.Errorf("path = %q, want /v1/responses", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), `"type":"input_image"`) ||
			!strings.Contains(string(body), `"image_url":"data:image/png;base64,iVBORw0KGgo="`) {
			t.Errorf("Responses request missing native image: %s", body)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "req-provider-modality-check")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"provider accepted\"}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":12,\"output_tokens\":2}}}\n\n")
	}))
	defer server.Close()

	model := &biz.CatalogModel{
		Slug: "provider-owned-modality", Family: "OpenAI", Status: "live", BillingUnit: "per_1m_tokens",
		APIProtocols: []string{biz.APIProtocolOpenAIResponses},
		// Website consumes this field to control the upload UI. Platform deliberately
		// does not use it as an admission check for direct API clients.
		ModalityInput: []string{"text"}, ModalityOutput: []string{"text"},
	}
	relay := NewChatRelay(nil, chatCatalogStub{model: model}, &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log.NewStdLogger(io.Discard))
	result, err := relay.(biz.ChatAttachmentRelay).StreamMessage(context.Background(), model.Slug, nil, &biz.Message{
		Role: "user", Attachments: []*biz.Attachment{{
			Filename: "pixel.png", MIMEType: "image/png", Representation: "native",
			Encoding: "base64", Data: "iVBORw0KGgo=", SizeBytes: 8,
		}},
	}, "", "", biz.ChatStreamObserver{})
	if err != nil {
		t.Fatalf("StreamMessage() error = %v", err)
	}
	if result.Content != "provider accepted" || result.RequestID != "req-provider-modality-check" {
		t.Fatalf("result = %+v, want successful provider response", result)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("upstream attempts = %d, want 1", got)
	}
}

func TestChatRelayKeepsResponsesWhenDualProtocolGPTImageSucceeds(t *testing.T) {
	var chatAttempts atomic.Int32
	var responsesAttempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			chatAttempts.Add(1)
			http.Error(w, "unexpected fallback", http.StatusInternalServerError)
		case "/v1/responses":
			responsesAttempts.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"image ok\"}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":12,\"output_tokens\":2}}}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	model := &biz.CatalogModel{
		Slug: "gpt-5.6-sol", Family: "OpenAI", Status: "live", BillingUnit: "per_1m_tokens",
		APIProtocols:  []string{biz.APIProtocolOpenAIChatCompletions, biz.APIProtocolOpenAIResponses},
		ModalityInput: []string{"text", "image"}, ModalityOutput: []string{"text"},
	}
	relay := NewChatRelay(nil, chatCatalogStub{model: model}, &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log.NewStdLogger(io.Discard))
	result, err := relay.(biz.ChatAttachmentRelay).StreamMessage(context.Background(), model.Slug, nil, &biz.Message{
		Role: "user", Attachments: []*biz.Attachment{{
			Filename: "pixel.png", MIMEType: "image/png", Representation: "native",
			Encoding: "base64", Data: "iVBORw0KGgo=", SizeBytes: 8,
		}},
	}, "", "", biz.ChatStreamObserver{})
	if err != nil || result.Content != "image ok" {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	if got := responsesAttempts.Load(); got != 1 {
		t.Fatalf("Responses attempts = %d, want 1", got)
	}
	if got := chatAttempts.Load(); got != 0 {
		t.Fatalf("Chat Completions attempts = %d, want 0", got)
	}
}

func TestChatRelayUsesChatCompletionsForDualProtocolGPTWebSearch(t *testing.T) {
	var chatAttempts atomic.Int32
	var responsesAttempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			chatAttempts.Add(1)
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode Chat request: %v", err)
			}
			tools, _ := body["tools"].([]any)
			if len(tools) != 1 {
				t.Errorf("Chat tools = %#v", body["tools"])
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"fresh\"}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":1}}\n\ndata: [DONE]\n\n")
		case "/v1/responses":
			responsesAttempts.Add(1)
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode Responses request: %v", err)
			}
			tools, _ := body["tools"].([]any)
			if len(tools) != 1 {
				t.Errorf("Responses tools = %#v", body["tools"])
			} else if tool, ok := tools[0].(map[string]any); !ok || tool["type"] != "web_search" {
				t.Errorf("Responses tool = %#v", tools[0])
			}
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.web_search_call.searching\"}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"fresh\"}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":8,\"output_tokens\":1}}}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	model := &biz.CatalogModel{Slug: "gpt-5.6-sol", Family: "OpenAI", APIProtocols: []string{
		biz.APIProtocolOpenAIChatCompletions,
		biz.APIProtocolOpenAIResponses,
	}}
	relay := &chatRelay{http: server.Client(), supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	result, err := relay.streamUpstreamMessageWithOptions(
		context.Background(), model, model.Slug, nil,
		&biz.Message{Role: "user", Content: "latest news"}, "", "",
		biz.ChatOptions{Tools: []biz.ChatTool{{Type: biz.ChatToolWebSearch}}, ToolChoice: "auto"},
		biz.ChatStreamObserver{},
	)
	if err != nil || result.Content != "fresh" {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	if got := responsesAttempts.Load(); got != 0 {
		t.Fatalf("Responses attempts = %d, want 0", got)
	}
	if got := chatAttempts.Load(); got != 1 {
		t.Fatalf("Chat attempts = %d, want 1", got)
	}
}

func TestChatRelayKeepsSafeResponsesFailedError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"code\":\"invalid_request_error\",\"message\":\"Web search is not supported by this model.\"}}}\n\n")
	}))
	defer server.Close()

	model := &biz.CatalogModel{Slug: "gpt-5.6-sol", Family: "OpenAI", APIProtocols: []string{
		biz.APIProtocolOpenAIChatCompletions,
		biz.APIProtocolOpenAIResponses,
	}}
	relay := &chatRelay{http: server.Client(), supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	_, err := relay.streamUpstreamMessageWithOptions(
		context.Background(), model, model.Slug, nil,
		&biz.Message{Role: "user", Content: "latest news"}, "", "",
		biz.ChatOptions{APIProtocol: biz.APIProtocolOpenAIResponses},
		biz.ChatStreamObserver{},
	)
	appErr := apierr.From(err)
	if appErr.Code != apierr.ValidationFailed || appErr.Message != "Web search is not supported by this model." {
		t.Fatalf("error = %+v", appErr)
	}
}

func TestChatRelayDoesNotRetryNonTransientStatus(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.Header().Set("X-Request-Id", "req-rejected-123")
		http.Error(w, "invalid model", http.StatusBadRequest)
	}))
	defer server.Close()

	relay := &chatRelay{
		http:   server.Client(),
		supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"},
		log:    log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	result, err := relay.streamUpstream(context.Background(), nil, "bad-model", nil, "hello", "", "", biz.ChatStreamObserver{})
	if err == nil {
		t.Fatal("streamUpstream() error = nil, want upstream error")
	}
	if result == nil || result.RequestID != "req-rejected-123" {
		t.Fatalf("streamUpstream() result = %+v, want request ID from rejected response", result)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts = %d, want 1", got)
	}
}

func TestChatGatewayDoesNotReplayTransientFailure(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if r.Header.Get("Authorization") != "Bearer user-key" {
			t.Error("gateway request did not use the user key")
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode gateway request: %v", err)
		}
		if body["reasoning_effort"] != "medium" {
			t.Errorf("gateway reasoning_effort = %v, want medium", body["reasoning_effort"])
		}
		if _, exists := body["model_extra"]; exists {
			t.Errorf("unexpected model_extra field: %#v", body)
		}
		w.Header().Set("X-Request-Id", "req-gateway-123")
		http.Error(w, "gateway failure", http.StatusBadGateway)
	}))
	defer server.Close()
	relay := &chatRelay{http: server.Client(), log: log.NewHelper(log.NewStdLogger(io.Discard))}
	model := &biz.CatalogModel{Slug: "lyra/test", APIProtocols: []string{biz.APIProtocolOpenAIChatCompletions, biz.APIProtocolOpenAIResponses}}
	result, err := relay.streamChatMessage(context.Background(), model, model.Slug, nil,
		&biz.Message{Role: "user", Content: "hello"}, "", "medium", biz.ChatOptions{}, biz.ChatStreamObserver{},
		&chatGatewayTarget{baseURL: server.URL, secret: "user-key"})
	if err == nil || result == nil || result.RequestID != "req-gateway-123" {
		t.Fatalf("result = %+v, err = %v", result, err)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("gateway attempts = %d, want 1", got)
	}
}

func TestChatRelayForwardsManagedWebSearchAcrossResponsesAndMessages(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		switch r.URL.Path {
		case "/v1/responses":
			if !strings.Contains(string(body), `"tools":[{"type":"web_search"}]`) {
				t.Errorf("Responses WebSearch body = %s", body)
			}
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n")
		case "/v1/messages":
			if !strings.Contains(string(body), `"tools":[{"max_uses":5,"name":"web_search","type":"web_search_20250305"}]`) {
				t.Errorf("Messages WebSearch body = %s", body)
			}
			_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n")
			_, _ = io.WriteString(w, "data: {\"type\":\"message_stop\"}\n\n")
		default:
			t.Errorf("unexpected path %q", r.URL.Path)
		}
	}))
	defer server.Close()

	relay := &chatRelay{
		http:   server.Client(),
		supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"},
		log:    log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	models := []*biz.CatalogModel{
		{Slug: "deepseek-v4-pro", Family: "DeepSeek", APIProtocols: []string{biz.APIProtocolOpenAIResponses}},
		{Slug: "kimi-k3", Family: "Moonshot", APIProtocols: []string{biz.APIProtocolAnthropicMessages}},
		{Slug: "minimax-m3", Family: "MiniMax", APIProtocols: []string{biz.APIProtocolAnthropicMessages}},
	}
	for _, model := range models {
		result, err := relay.streamUpstreamMessageWithOptions(
			context.Background(), model,
			model.Slug, nil, &biz.Message{Role: "user", Content: "latest"}, "", "",
			biz.ChatOptions{Tools: []biz.ChatTool{{Type: biz.ChatToolWebSearch}}, ToolChoice: "auto"},
			biz.ChatStreamObserver{},
		)
		if err != nil || result == nil {
			t.Fatalf("%s result=%#v err=%v", model.Slug, result, err)
		}
	}
	if got := attempts.Load(); got != int32(len(models)) {
		t.Fatalf("upstream attempts = %d, want %d", got, len(models))
	}
}

func TestChatRelaySurfacesUnauthorizedProviderMessage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "req-invalid-key")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"invalid api key","type":"invalid_request_error","code":"invalid_api_key"}}`)
	}))
	defer server.Close()

	relay := &chatRelay{
		http:   server.Client(),
		supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"},
		log:    log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	_, err := relay.streamUpstream(context.Background(), nil, "minimax-m3", nil, "hello", "", "", biz.ChatStreamObserver{})
	appErr := apierr.From(err)
	if appErr.Code != apierr.UpstreamError ||
		appErr.Message != "invalid api key" ||
		appErr.Details["upstream_code"] != "invalid_api_key" ||
		appErr.Details["upstream_status"] != http.StatusUnauthorized {
		t.Fatalf("streamUpstream() error = %+v, want provider 401 body", appErr)
	}
}

func TestChatRelayReturnsStructuredUpstreamError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "req-model-not-allowed")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"code":"model_not_allowed","message":"model not allowed for this api key: gpt-5.5"},"request_id":"req-body-must-not-win"}`)
	}))
	defer server.Close()

	relay := &chatRelay{
		http:   server.Client(),
		supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"},
		log:    log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	result, err := relay.streamUpstream(
		context.Background(),
		nil,
		"gpt-5.5",
		nil,
		"hello",
		"",
		"",
		biz.ChatStreamObserver{},
	)
	if result == nil || result.RequestID != "req-model-not-allowed" {
		t.Fatalf("streamUpstream() result = %+v, want Gateway request ID", result)
	}
	appErr := apierr.From(err)
	if appErr.Code != apierr.ValidationFailed {
		t.Fatalf("error code = %v, want ValidationFailed", appErr.Code)
	}
	if appErr.Message != "model not allowed for this api key: gpt-5.5" {
		t.Fatalf("error message = %q", appErr.Message)
	}
	if appErr.Details["upstream_code"] != "model_not_allowed" {
		t.Fatalf("upstream_code = %v", appErr.Details["upstream_code"])
	}
}

func TestChatRelayPreservesPreciseInsufficientBalance(t *testing.T) {
	const message = "Account balance is insufficient; add funds before retrying"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "req-insufficient-balance")
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = io.WriteString(w, `{"error":{"message":"`+message+`","code":"insufficient_balance"}}`)
	}))
	defer server.Close()

	relay := &chatRelay{
		http:   server.Client(),
		supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"},
		log:    log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	result, err := relay.streamUpstream(
		context.Background(), nil, "gpt-5.5", nil, "hello", "", "",
		biz.ChatStreamObserver{},
	)
	if result == nil || result.RequestID != "req-insufficient-balance" {
		t.Fatalf("streamUpstream() result = %+v, want Gateway request ID", result)
	}
	appErr := apierr.From(err)
	if appErr.Code != apierr.InsufficientBalance ||
		appErr.Message != message ||
		appErr.Details["upstream_code"] != "insufficient_balance" {
		t.Fatalf("streamUpstream() error = %+v, want precise insufficient balance", appErr)
	}
}

func TestChatRelayUsesStructuredBodyRequestIDWhenHeaderIsAbsent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens is invalid"},"request_id":"req-anthropic-body"}`)
	}))
	defer server.Close()

	relay := &chatRelay{
		http:   server.Client(),
		supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"},
		log:    log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	result, err := relay.streamUpstream(
		context.Background(),
		nil,
		"gpt-5.5",
		nil,
		"hello",
		"",
		"",
		biz.ChatStreamObserver{},
	)
	if err == nil {
		t.Fatal("streamUpstream() error = nil")
	}
	if result == nil || result.RequestID != "req-anthropic-body" {
		t.Fatalf("streamUpstream() result = %+v, want body request ID", result)
	}
}

func TestChatRelayFallsBackToBodyRequestIDWhenHeaderIsInvalid(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "invalid request id")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens is invalid"},"request_id":"req-valid-body"}`)
	}))
	defer server.Close()

	relay := &chatRelay{
		http:   server.Client(),
		supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"},
		log:    log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	result, err := relay.streamUpstream(
		context.Background(),
		nil,
		"gpt-5.5",
		nil,
		"hello",
		"",
		"",
		biz.ChatStreamObserver{},
	)
	if err == nil {
		t.Fatal("streamUpstream() error = nil")
	}
	if result == nil || result.RequestID != "req-valid-body" {
		t.Fatalf("streamUpstream() result = %+v, want body request ID", result)
	}
}

func TestChatRelayUsesStreamErrorBodyRequestID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"error\",\"error\":{\"type\":\"invalid_request_error\",\"message\":\"max_tokens is invalid\"},\"request_id\":\"req-stream-body\"}\n\n")
	}))
	defer server.Close()

	model := &biz.CatalogModel{
		Slug: "claude-opus-4-8", Family: "Anthropic", Endpoints: []string{"/v1/messages"},
	}
	relay := &chatRelay{
		http:   server.Client(),
		supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"},
		log:    log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	result, err := relay.streamUpstream(
		context.Background(),
		model,
		model.Slug,
		nil,
		"hello",
		"",
		"",
		biz.ChatStreamObserver{},
	)
	if err == nil {
		t.Fatal("streamUpstream() error = nil")
	}
	if result == nil || result.RequestID != "req-stream-body" {
		t.Fatalf("streamUpstream() result = %+v, want stream body request ID", result)
	}
}

func TestChatRelayPreservesSafeStreamRateLimitError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"error\":{\"code\":\"rate_limit_exceeded\",\"message\":\"rate limit exceeded\"},\"request_id\":\"req-stream-rate-limit\"}\n\n")
	}))
	defer server.Close()

	relay := &chatRelay{
		http:   server.Client(),
		supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"},
		log:    log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	result, err := relay.streamUpstream(
		context.Background(),
		nil,
		"gpt-5.5",
		nil,
		"hello",
		"",
		"",
		biz.ChatStreamObserver{},
	)
	appErr := apierr.From(err)
	if appErr.Code != apierr.RateLimited || appErr.Message != "rate limit exceeded" {
		t.Fatalf("streamUpstream() error = %+v, want preserved rate limit", appErr)
	}
	if appErr.Details["upstream_code"] != "rate_limit_exceeded" ||
		appErr.Details["dimension"] != nil ||
		appErr.Details["scope"] != nil {
		t.Fatalf("streamUpstream() details = %#v", appErr.Details)
	}
	if result == nil || result.RequestID != "req-stream-rate-limit" {
		t.Fatalf("streamUpstream() result = %+v, want stream request ID", result)
	}
}

func TestParseChatUpstreamErrorSupportsProviderFormats(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		body        string
		wantCode    string
		wantMessage string
	}{
		{
			name:        "gateway and openai",
			status:      http.StatusBadRequest,
			body:        `{"error":{"code":"model_not_allowed","message":"model not allowed for this api key: gpt-5.5"}}`,
			wantCode:    "model_not_allowed",
			wantMessage: "model not allowed for this api key: gpt-5.5",
		},
		{
			name:        "anthropic",
			status:      http.StatusBadRequest,
			body:        `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens is invalid"}}`,
			wantCode:    "invalid_request_error",
			wantMessage: "max_tokens is invalid",
		},
		{
			name:        "anthropic rate limit",
			status:      http.StatusTooManyRequests,
			body:        `{"type":"error","error":{"type":"rate_limit_error","message":"Your account has reached its rate limit."}}`,
			wantCode:    "rate_limit_error",
			wantMessage: "Your account has reached its rate limit.",
		},
		{
			name:        "gemini",
			status:      http.StatusBadRequest,
			body:        `{"error":{"code":400,"message":"Request contains an invalid argument.","status":"INVALID_ARGUMENT"}}`,
			wantCode:    "INVALID_ARGUMENT",
			wantMessage: "Request contains an invalid argument.",
		},
		{
			name:        "flat gateway",
			status:      http.StatusTooManyRequests,
			body:        `{"code":"rate_limit_exceeded","message":"request rate exceeded"}`,
			wantCode:    "rate_limit_exceeded",
			wantMessage: "request rate exceeded",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseChatUpstreamError(tt.status, []byte(tt.body))
			if got == nil {
				t.Fatal("parseChatUpstreamError() = nil")
			}
			if got.Message != tt.wantMessage || got.Details["upstream_code"] != tt.wantCode {
				t.Fatalf(
					"parseChatUpstreamError() = message %q, code %v; want %q, %q",
					got.Message,
					got.Details["upstream_code"],
					tt.wantMessage,
					tt.wantCode,
				)
			}
		})
	}
}

func TestParseChatUpstreamErrorMapsGatewayInsufficientBalance(t *testing.T) {
	got := parseChatUpstreamError(http.StatusPaymentRequired, []byte(
		`{"error":{"message":"insufficient balance","code":"insufficient_balance"}}`,
	))
	if got == nil {
		t.Fatal("parseChatUpstreamError() = nil")
	}
	if got.Code != apierr.InsufficientBalance || got.Message != "insufficient balance" {
		t.Fatalf("parseChatUpstreamError() = %+v, want InsufficientBalance", got)
	}
	if got.Details["upstream_code"] != "insufficient_balance" {
		t.Fatalf("details = %#v, want insufficient_balance", got.Details)
	}
}

func TestParseChatUpstreamErrorMapsPreciseGatewayInsufficientBalance(t *testing.T) {
	const message = "Account balance is insufficient; add funds before retrying"
	got := parseChatUpstreamError(http.StatusPaymentRequired, []byte(
		`{"error":{"message":"`+message+`","code":"insufficient_balance"}}`,
	))
	if got == nil {
		t.Fatal("parseChatUpstreamError() = nil")
	}
	if got.Code != apierr.InsufficientBalance || got.Message != message {
		t.Fatalf("parseChatUpstreamError() = %+v, want precise InsufficientBalance", got)
	}
	if got.Details["upstream_code"] != "insufficient_balance" {
		t.Fatalf("details = %#v, want insufficient_balance", got.Details)
	}
}

func TestParseChatUpstreamErrorMapsLegacyAndPreciseGatewayCostLimits(t *testing.T) {
	tests := []struct {
		code     string
		messages []string
	}{
		{
			code: "quota_exceeded",
			messages: []string{
				"apikey quota exceeded",
				"API key quota is exhausted; review or increase the API key quota before retrying",
			},
		},
		{
			code: "day_limit_reached",
			messages: []string{
				"daily spend limit reached",
				"API key daily spend limit reached; increase the limit or retry after it resets",
			},
		},
		{
			code: "d7_limit_reached",
			messages: []string{
				"7-day spend limit reached",
				"API key rolling 7-day spend limit reached; increase the limit or retry after usage falls below it",
			},
		},
		{
			code: "d30_limit_reached",
			messages: []string{
				"30-day spend limit reached",
				"API key rolling 30-day spend limit reached; increase the limit or retry after usage falls below it",
			},
		},
	}
	for _, tt := range tests {
		for index, message := range tt.messages {
			version := "legacy"
			if index == 1 {
				version = "precise"
			}
			t.Run(tt.code+"/"+version, func(t *testing.T) {
				got := parseChatUpstreamError(http.StatusPaymentRequired, []byte(
					`{"error":{"message":"`+message+`","code":"`+tt.code+`"}}`,
				))
				if got == nil {
					t.Fatal("parseChatUpstreamError() = nil")
				}
				if got.Code != apierr.LimitExceedsBudget || got.Message != message {
					t.Fatalf("parseChatUpstreamError() = %+v, want LimitExceedsBudget", got)
				}
				if got.Details["upstream_code"] != tt.code {
					t.Fatalf("details = %#v, want %s", got.Details, tt.code)
				}
			})
		}
	}
}

func TestParseChatUpstreamErrorMapsGatewaySpendLimits(t *testing.T) {
	tests := []struct {
		code    string
		message string
	}{
		{
			code:    "member_spend_limit_reached",
			message: "The member USD spending limit has been reached; ask an administrator or wait for the fixed period to reset",
		},
		{
			code:    "apikey_spend_limit_reached",
			message: "The API key USD spending limit has been reached; ask an administrator or wait for the fixed period to reset",
		},
	}
	for _, tt := range tests {
		t.Run(tt.code, func(t *testing.T) {
			got := parseChatUpstreamError(http.StatusPaymentRequired, []byte(
				`{"error":{"message":"`+tt.message+`","code":"`+tt.code+`"}}`,
			))
			if got == nil {
				t.Fatal("parseChatUpstreamError() = nil")
			}
			if got.Code != apierr.LimitExceedsBudget || got.Message != tt.message {
				t.Fatalf("parseChatUpstreamError() = %+v, want LimitExceedsBudget", got)
			}
			if got.Details["upstream_code"] != tt.code {
				t.Fatalf("details = %#v, want %s", got.Details, tt.code)
			}
		})
	}
}

func TestParseChatUpstreamErrorRejectsUnsafeBodies(t *testing.T) {
	tests := []string{
		`provider temporarily unavailable`,
		`<html><body>proxy error</body></html>`,
		`{"error":{"code":"invalid_api_key","message":"Authorization: Bearer secret-token-value"}}`,
		`{"error":{"code":"invalid_api_key","message":"invalid key sk-secretvalue123456"}}`,
		`{"error":{"code":"invalid_request_error","message":"API key: AIzaSyDUMMYSECRET123456789"}}`,
		`{"error":{"code":"invalid_request_error","message":"api_key: AIzaSyDUMMYSECRET123456789"}}`,
		`{"error":{"code":"invalid_request_error","message":"password: hunter2"}}`,
		`{"error":{"code":"bad code with spaces","message":"invalid request"}}`,
		`{"error":{"code":{},"type":"invalid_request_error","message":"max_tokens is invalid"}}`,
		`{"error":{"code":[],"type":"invalid_request_error","message":"max_tokens is invalid"}}`,
		`{"error":{"code":true,"type":"invalid_request_error","message":"max_tokens is invalid"}}`,
		`{"error":{"code":"invalid_request_error","message":"database failed at postgresql://user:pass@db/internal"}}`,
		`{"error":{"code":"invalid_request_error","message":"failed in /Users/service/private/config.go"}}`,
		`{"error":{"code":"invalid_request_error","message":"backend 10.0.0.12 refused the request"}}`,
		"{\"error\":{\"code\":\"invalid_request_error\",\"message\":\"SELECT *\\nFROM private_users\"}}",
		"{\"error\":{\"code\":\"invalid_request_error\",\"message\":\"panic:\\ngoroutine 123\"}}",
		`{"error":{"code":"invalid_request","message":"` + strings.Repeat("x", 1025) + `"}}`,
		`{"error":{"code":"invalid_request","message":"invalid request"}}` + strings.Repeat(" ", maxChatUpstreamErrorBodyBytes),
	}
	for _, body := range tests {
		if got := parseChatUpstreamError(http.StatusBadRequest, []byte(body)); got != nil {
			t.Fatalf("parseChatUpstreamError(%q) = %+v, want nil", body, got)
		}
	}
}

func TestParseChatUpstreamErrorSurfacesProviderHTTPErrors(t *testing.T) {
	tests := []struct {
		name         string
		status       int
		body         string
		wantCode     apierr.Code
		wantMessage  string
		wantUpstream string
	}{
		{
			name:         "openai 401 invalid api key",
			status:       http.StatusUnauthorized,
			body:         `{"error":{"code":"invalid_api_key","message":"invalid api key"}}`,
			wantCode:     apierr.UpstreamError,
			wantMessage:  "invalid api key",
			wantUpstream: "invalid_api_key",
		},
		{
			name:         "provider 403",
			status:       http.StatusForbidden,
			body:         `{"error":{"code":"permission_denied","message":"your organization is not allowed to use this model"}}`,
			wantCode:     apierr.UpstreamError,
			wantMessage:  "your organization is not allowed to use this model",
			wantUpstream: "permission_denied",
		},
		{
			name:        "message-only 404",
			status:      http.StatusNotFound,
			body:        `{"message":"The model minimax-m3 does not exist"}`,
			wantCode:    apierr.UpstreamError,
			wantMessage: "The model minimax-m3 does not exist",
		},
		{
			name:         "unknown 400 code keeps provider text",
			status:       http.StatusBadRequest,
			body:         `{"error":{"code":"invalid_request","message":"model does not exist"}}`,
			wantCode:     apierr.UpstreamError,
			wantMessage:  "model does not exist",
			wantUpstream: "invalid_request",
		},
		{
			name:         "503 with safe overload text",
			status:       http.StatusServiceUnavailable,
			body:         `{"error":{"code":"overloaded","message":"The engine is currently overloaded, please try again later"}}`,
			wantCode:     apierr.UpstreamError,
			wantMessage:  "The engine is currently overloaded, please try again later",
			wantUpstream: "overloaded",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseChatUpstreamError(tt.status, []byte(tt.body))
			if got == nil {
				t.Fatal("parseChatUpstreamError() = nil")
			}
			if got.Code != tt.wantCode || got.Message != tt.wantMessage {
				t.Fatalf("parseChatUpstreamError() = %+v, want code %v message %q", got, tt.wantCode, tt.wantMessage)
			}
			if tt.wantUpstream != "" && got.Details["upstream_code"] != tt.wantUpstream {
				t.Fatalf("upstream_code = %v, want %q", got.Details["upstream_code"], tt.wantUpstream)
			}
		})
	}
}

func TestParseChatUpstreamErrorKeepsProviderCode(t *testing.T) {
	got := parseChatUpstreamError(http.StatusTooManyRequests, []byte(
		`{"error":{"code":"rate_limit_exceeded","message":"rate limit exceeded"}}`,
	))
	if got == nil {
		t.Fatal("parseChatUpstreamError() = nil")
	}
	if got.Code != apierr.RateLimited {
		t.Fatalf("code = %v, want RateLimited", got.Code)
	}
	if got.Details["upstream_code"] != "rate_limit_exceeded" {
		t.Fatalf("details = %#v", got.Details)
	}
}

func TestChatRelayKeepsRetryableServerErrorsGeneric(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"error":{"code":"backend_secret","message":"redis failed at secret=do-not-expose"}}`)
	}))
	defer server.Close()

	relay := &chatRelay{
		http:   server.Client(),
		supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"},
		log:    log.NewHelper(log.NewStdLogger(io.Discard)),
	}
	_, err := relay.streamUpstream(
		context.Background(),
		nil,
		"gpt-5.5",
		nil,
		"hello",
		"",
		"",
		biz.ChatStreamObserver{},
	)
	appErr := apierr.From(err)
	if appErr.Message != "upstream returned HTTP 503" || appErr.Details["upstream_status"] != 503 {
		t.Fatalf("error = %+v, want HTTP 503 fallback without the secret body", appErr)
	}
	if got := attempts.Load(); got != chatUpstreamMaxAttempts {
		t.Fatalf("attempts = %d, want %d", got, chatUpstreamMaxAttempts)
	}
}

func TestParseProviderStreamFramesReturnSafeErrorDetails(t *testing.T) {
	tests := []struct {
		name             string
		protocol         chatWireProtocol
		frame            string
		wantCode         string
		wantPlatformCode apierr.Code
	}{
		{
			name:             "openai numeric code uses type",
			protocol:         chatProtocolOpenAI,
			frame:            `{"error":{"code":400,"type":"invalid_request_error","message":"model is invalid"}}`,
			wantCode:         "invalid_request_error",
			wantPlatformCode: apierr.ValidationFailed,
		},
		{
			name:             "anthropic",
			protocol:         chatProtocolAnthropic,
			frame:            `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens is invalid"}}`,
			wantCode:         "invalid_request_error",
			wantPlatformCode: apierr.ValidationFailed,
		},
		{
			name:             "gemini",
			protocol:         chatProtocolGemini,
			frame:            `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"request is invalid"}}`,
			wantCode:         "INVALID_ARGUMENT",
			wantPlatformCode: apierr.ValidationFailed,
		},
		{
			name:             "openai rate limit",
			protocol:         chatProtocolOpenAI,
			frame:            `{"error":{"code":"rate_limit_exceeded","message":"rate limit exceeded"}}`,
			wantCode:         "rate_limit_exceeded",
			wantPlatformCode: apierr.RateLimited,
		},
		{
			name:             "anthropic rate limit",
			protocol:         chatProtocolAnthropic,
			frame:            `{"type":"error","error":{"type":"rate_limit_error","message":"Your account has reached its rate limit."}}`,
			wantCode:         "rate_limit_error",
			wantPlatformCode: apierr.RateLimited,
		},
		{
			name:             "gemini rate limit",
			protocol:         chatProtocolGemini,
			frame:            `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"Resource has been exhausted."}}`,
			wantCode:         "RESOURCE_EXHAUSTED",
			wantPlatformCode: apierr.RateLimited,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			frame := parseChatStreamFrame(tt.protocol, tt.frame)
			if frame.Err == nil {
				t.Fatal("frame.Err = nil")
			}
			appErr := apierr.From(frame.Err)
			if appErr.Details["upstream_code"] != tt.wantCode {
				t.Fatalf("upstream_code = %v, want %q", appErr.Details["upstream_code"], tt.wantCode)
			}
			if appErr.Code != tt.wantPlatformCode {
				t.Fatalf("platform code = %v, want %v", appErr.Code, tt.wantPlatformCode)
			}
		})
	}
}

func TestChatRelayRejectsTruncatedStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "req-truncated-123")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
	}))
	defer server.Close()

	relay := &chatRelay{http: server.Client(), supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
	result, err := relay.streamUpstream(context.Background(), nil, "gpt-5.5", nil, "hello", "", "", biz.ChatStreamObserver{})
	if err == nil {
		t.Fatal("streamUpstream() error = nil, want truncated stream error")
	}
	if result == nil || result.RequestID != "req-truncated-123" {
		t.Fatalf("streamUpstream() result = %+v, want request ID on interrupted stream", result)
	}
}

func TestChatRelayRejectsUnknownOrUnavailableCatalogModel(t *testing.T) {
	for _, tt := range []struct {
		name  string
		model *biz.CatalogModel
	}{
		{name: "not live", model: &biz.CatalogModel{Slug: "retired-model", Status: "deprecated"}},
		{name: "not chat capable", model: &biz.CatalogModel{Slug: "image-model", Status: "live", BillingUnit: "per_image"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			relay := NewChatRelay(nil, chatCatalogStub{model: tt.model}, &chatStaticSupply{baseURL: "https://provider.invalid", apiKey: "test-key"}, log.NewStdLogger(io.Discard))
			if _, err := relay.Stream(context.Background(), tt.model.Slug, nil, "hello", "", "", biz.ChatStreamObserver{}); err == nil {
				t.Fatal("Stream() error = nil, want unavailable model error")
			}
		})
	}
}

func TestChatRelayStreamsNativeReasoningProtocols(t *testing.T) {
	tests := []struct {
		name                 string
		model                *biz.CatalogModel
		frames               string
		wantPath             string
		wantBodyField        string
		wantReasoning        string
		wantText             string
		wantAnthropicVersion string
		wantInput            int
		wantOutput           int
		wantReasoningTokens  int
	}{
		{
			name:  "anthropic",
			model: &biz.CatalogModel{Slug: "claude-opus-4-8", Family: "Anthropic", Endpoints: []string{"/v1/messages"}, MaxOutputTokens: 32_000},
			frames: "data: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":6}}}\n\n" +
				"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"plan\"}}\n\n" +
				"data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"answer\"}}\n\n" +
				"data: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":9}}\n\n" +
				"data: {\"type\":\"message_stop\"}\n\n",
			wantPath: "/v1/messages", wantBodyField: "thinking", wantReasoning: "plan", wantText: "answer", wantAnthropicVersion: "2023-06-01", wantInput: 6, wantOutput: 9,
		},
		{
			name:     "gemini",
			model:    &biz.CatalogModel{Slug: "gemini-3-pro", Family: "Google", Endpoints: []string{"/v1beta/models/{model}:streamGenerateContent"}},
			frames:   "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"plan\",\"thought\":true},{\"text\":\"answer\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":6,\"candidatesTokenCount\":7,\"thoughtsTokenCount\":2}}\n\n",
			wantPath: "/v1beta/models/gemini-3-pro:streamGenerateContent", wantBodyField: "generationConfig", wantReasoning: "plan", wantText: "answer", wantInput: 6, wantOutput: 9, wantReasoningTokens: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requestBody []byte
			var anthropicVersion string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tt.wantPath {
					t.Errorf("path = %q, want %q", r.URL.Path, tt.wantPath)
				}
				requestBody, _ = io.ReadAll(r.Body)
				anthropicVersion = r.Header.Get("Anthropic-Version")
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tt.frames)
			}))
			defer server.Close()

			relay := &chatRelay{http: server.Client(), supply: &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
			result, err := relay.streamUpstream(context.Background(), tt.model, tt.model.Slug, nil, "hello", "", "high", biz.ChatStreamObserver{})
			if err != nil {
				t.Fatalf("streamUpstream() error = %v", err)
			}
			if result.Content != tt.wantText || result.ReasoningContent != tt.wantReasoning || result.TokensInput != tt.wantInput || result.TokensOutput != tt.wantOutput || result.TokensReasoning != tt.wantReasoningTokens {
				t.Fatalf("result = %+v", result)
			}
			if !strings.Contains(string(requestBody), tt.wantBodyField) {
				t.Fatalf("request body %s does not contain %q", requestBody, tt.wantBodyField)
			}
			if anthropicVersion != tt.wantAnthropicVersion {
				t.Fatalf("Anthropic-Version = %q, want %q", anthropicVersion, tt.wantAnthropicVersion)
			}
		})
	}
}

func TestChatRelayWithoutReasoningUsesNativeCatalogProtocol(t *testing.T) {
	model := &biz.CatalogModel{
		Slug: "claude-fable-5", Family: "Anthropic", Status: "live",
		Endpoints: []string{"/v1/messages"}, ModalityOutput: []string{"text"},
		BillingUnit: "per_1m_tokens", MaxOutputTokens: 128_000,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("path = %q, want /v1/messages", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		for _, forbidden := range []string{"thinking", "output_config"} {
			if strings.Contains(string(body), forbidden) {
				t.Errorf("request without reasoning contains %q: %s", forbidden, body)
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"message_stop\"}\n\n")
	}))
	defer server.Close()

	relay := NewChatRelay(nil, chatCatalogStub{model: model}, &chatStaticSupply{baseURL: server.URL, apiKey: "test-key"}, log.NewStdLogger(io.Discard))
	result, err := relay.Stream(context.Background(), model.Slug, nil, "hello", "", "", biz.ChatStreamObserver{})
	if err != nil {
		t.Fatalf("Stream() error = %v", err)
	}
	if result.Content != "ok" {
		t.Fatalf("content = %q, want ok", result.Content)
	}
}

func TestChatRelayFailsWithoutSupplySelector(t *testing.T) {
	model := &biz.CatalogModel{Slug: "gpt-test", Family: "OpenAI", Status: "live", BillingUnit: "per_1m_tokens", Endpoints: []string{"/v1/chat/completions"}, ModalityOutput: []string{"text"}}
	relay := NewChatRelay(nil, chatCatalogStub{model: model}, nil, log.NewStdLogger(io.Discard))

	_, err := relay.Stream(context.Background(), model.Slug, nil, "hello", "", "", biz.ChatStreamObserver{})
	appErr := apierr.From(err)
	if appErr.Code != apierr.UpstreamError || appErr.Message != "chat service is temporarily unavailable" {
		t.Fatalf("Stream() error = %+v, want generic upstream error", appErr)
	}
}
