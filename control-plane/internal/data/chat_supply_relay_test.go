package data

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// chatProtocolSupply resolves supply targets per request protocol so tests can
// exercise candidate-protocol fallback when one protocol family has no offer.
type chatProtocolSupply struct {
	targets   map[string]*biz.ChatSupplyTarget
	protocols []string
}

func (s *chatProtocolSupply) SelectChatSupply(_ context.Context, _, protocol string) (*biz.ChatSupplyTarget, error) {
	s.protocols = append(s.protocols, protocol)
	if target, ok := s.targets[protocol]; ok {
		return target, nil
	}
	return nil, apierr.New(apierr.ModelNotAvailable, "no enabled provider offer is available for this model; ask an administrator to connect a supplier")
}

func TestChatRelayTargetsSelectedProviderPerProtocol(t *testing.T) {
	tests := []struct {
		name                 string
		model                *biz.CatalogModel
		target               *biz.ChatSupplyTarget
		frames               string
		wantPath             string
		wantQueryKey         string
		wantAuthorization    string
		wantAPIKeyHeader     string
		wantAnthropicVersion string
	}{
		{
			name:  "openai chat completions",
			model: &biz.CatalogModel{Slug: "deepseek-v4-flash", Family: "DeepSeek", Endpoints: []string{"/v1/chat/completions"}},
			target: &biz.ChatSupplyTarget{
				Protocol: "openai_chat_completions", BaseURL: "BASE/api/v1",
				APIKey: "provider-secret", UpstreamModel: "deepseek-chat-upstream",
			},
			frames:            "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n",
			wantPath:          "/api/v1/v1/chat/completions",
			wantAuthorization: "Bearer provider-secret",
		},
		{
			name:  "anthropic messages",
			model: &biz.CatalogModel{Slug: "claude-opus-4-8", Family: "Anthropic", Endpoints: []string{"/v1/messages"}, MaxOutputTokens: 32_000},
			target: &biz.ChatSupplyTarget{
				Protocol: "anthropic_messages", BaseURL: "BASE",
				APIKey: "Bearer sk-ant-upstream", UpstreamModel: "claude-upstream-sonnet",
			},
			frames: "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n" +
				"data: {\"type\":\"message_stop\"}\n\n",
			wantPath:             "/v1/messages",
			wantAPIKeyHeader:     "sk-ant-upstream",
			wantAnthropicVersion: "2023-06-01",
		},
		{
			name:  "gemini generate content",
			model: &biz.CatalogModel{Slug: "gemini-3-pro", Family: "Google", Endpoints: []string{"/v1beta/models/{model}:streamGenerateContent"}},
			target: &biz.ChatSupplyTarget{
				Protocol: "gemini_generate_content", BaseURL: "BASE",
				APIKey: "gemini-secret", UpstreamModel: "gemini-upstream-pro",
			},
			frames:       "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":3,\"candidatesTokenCount\":1}}\n\n",
			wantPath:     "/v1beta/models/gemini-upstream-pro:streamGenerateContent",
			wantQueryKey: "gemini-secret",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var requestBody []byte
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tt.wantPath {
					t.Errorf("path = %q, want %q", r.URL.Path, tt.wantPath)
				}
				if got := r.URL.Query().Get("key"); got != tt.wantQueryKey {
					t.Errorf("key query = %q, want %q", got, tt.wantQueryKey)
				}
				if got := r.Header.Get("Authorization"); got != tt.wantAuthorization {
					t.Errorf("Authorization = %q, want %q", got, tt.wantAuthorization)
				}
				if got := r.Header.Get("x-api-key"); got != tt.wantAPIKeyHeader {
					t.Errorf("x-api-key = %q, want %q", got, tt.wantAPIKeyHeader)
				}
				if got := r.Header.Get("Anthropic-Version"); got != tt.wantAnthropicVersion {
					t.Errorf("Anthropic-Version = %q, want %q", got, tt.wantAnthropicVersion)
				}
				requestBody, _ = io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, tt.frames)
			}))
			defer server.Close()

			target := *tt.target
			target.BaseURL = strings.ReplaceAll(target.BaseURL, "BASE", server.URL)
			relay := &chatRelay{http: server.Client(), supply: &chatStaticSupply{target: &target}, log: log.NewHelper(log.NewStdLogger(io.Discard))}
			result, err := relay.streamUpstream(context.Background(), tt.model, tt.model.Slug, nil, "hello", "", "", biz.ChatStreamObserver{})
			if err != nil {
				t.Fatalf("streamUpstream() error = %v", err)
			}
			if result.Content != "ok" {
				t.Fatalf("content = %q, want ok", result.Content)
			}
			if tt.wantQueryKey == "" {
				var body map[string]any
				if err := json.Unmarshal(requestBody, &body); err != nil {
					t.Fatalf("request body is not JSON: %v", err)
				}
				if got := body["model"]; got != target.UpstreamModel {
					t.Fatalf("body model = %v, want upstream model %q", got, target.UpstreamModel)
				}
			}
		})
	}
}

func TestChatRelayFallsBackWhenPrimaryProtocolHasNoOffer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %q, want only the chat completions fallback to reach the provider", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"fallback ok\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	model := &biz.CatalogModel{
		Slug: "gpt-5.6-sol", Family: "OpenAI", Status: "live", BillingUnit: "per_1m_tokens",
		APIProtocols:  []string{biz.APIProtocolOpenAIResponses, biz.APIProtocolOpenAIChatCompletions},
		ModalityInput: []string{"text", "image"}, ModalityOutput: []string{"text"},
	}
	supply := &chatProtocolSupply{targets: map[string]*biz.ChatSupplyTarget{
		"openai_chat_completions": {
			Protocol: "openai_chat_completions", BaseURL: server.URL,
			APIKey: "provider-secret", UpstreamModel: "gpt-upstream",
		},
	}}
	relay := NewChatRelay(nil, chatCatalogStub{model: model}, supply, log.NewStdLogger(io.Discard))
	result, err := relay.(biz.ChatAttachmentRelay).StreamMessage(context.Background(), model.Slug, nil, &biz.Message{
		Role: "user", Attachments: []*biz.Attachment{{
			Filename: "pixel.png", MIMEType: "image/png", Representation: "native",
			Encoding: "base64", Data: "iVBORw0KGgo=", SizeBytes: 8,
		}},
	}, "", "", biz.ChatStreamObserver{})
	if err != nil {
		t.Fatalf("StreamMessage() error = %v", err)
	}
	if result.Content != "fallback ok" {
		t.Fatalf("content = %q, want fallback ok", result.Content)
	}
	wantProtocols := []string{"openai_responses", "openai_chat_completions"}
	if !reflect.DeepEqual(supply.protocols, wantProtocols) {
		t.Fatalf("selector protocols = %v, want %v", supply.protocols, wantProtocols)
	}
}

func TestChatRelaySurfacesModelNotAvailableWhenNoOfferExists(t *testing.T) {
	called := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		called = true
		http.Error(w, "must not be reached", http.StatusInternalServerError)
	}))
	defer server.Close()

	model := &biz.CatalogModel{
		Slug: "deepseek-v4-flash", Family: "DeepSeek", Status: "live", BillingUnit: "per_1m_tokens",
		APIProtocols: []string{biz.APIProtocolOpenAIChatCompletions}, ModalityOutput: []string{"text"},
	}
	relay := NewChatRelay(nil, chatCatalogStub{model: model}, &chatProtocolSupply{}, log.NewStdLogger(io.Discard))
	_, err := relay.Stream(context.Background(), model.Slug, nil, "hello", "", "", biz.ChatStreamObserver{})
	appErr := apierr.From(err)
	if appErr.Code != apierr.ModelNotAvailable {
		t.Fatalf("Stream() error code = %v, want ModelNotAvailable (%v)", appErr.Code, apierr.ModelNotAvailable)
	}
	if !strings.Contains(appErr.Message, "ask an administrator") {
		t.Fatalf("Stream() message = %q, want actionable guidance", appErr.Message)
	}
	if called {
		t.Fatal("provider endpoint must not be called when no supply offer exists")
	}
}

func TestChatRelayStreamsSupplyModelMissingFromCatalog(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()

	supply := &chatStaticSupply{target: &biz.ChatSupplyTarget{
		Protocol: "openai_chat_completions", BaseURL: server.URL,
		APIKey: "provider-secret", UpstreamModel: "minimax-m3",
	}}
	relay := NewChatRelay(nil, chatCatalogStub{}, supply, log.NewStdLogger(io.Discard))
	result, err := relay.Stream(context.Background(), "minimax-m3", nil, "hello", "", "", biz.ChatStreamObserver{})
	if err != nil {
		t.Fatalf("Stream() error = %v", err)
	}
	if result == nil || result.Content != "ok" {
		t.Fatalf("content = %+v, want ok", result)
	}
}

type chatPinSupply struct {
	target                *biz.ChatSupplyTarget
	gotModel, gotProtocol string
	gotProvider           int64
}

func (s *chatPinSupply) SelectChatSupply(ctx context.Context, modelSlug, protocol string) (*biz.ChatSupplyTarget, error) {
	return s.SelectChatSupplyForProvider(ctx, modelSlug, protocol, 0)
}

func (s *chatPinSupply) SelectChatSupplyForProvider(_ context.Context, modelSlug, protocol string, providerID int64) (*biz.ChatSupplyTarget, error) {
	s.gotModel = modelSlug
	s.gotProtocol = protocol
	s.gotProvider = providerID
	if s.target == nil {
		return nil, apierr.New(apierr.ModelNotAvailable, "no enabled provider offer is available for this model; ask an administrator to connect a supplier")
	}
	return s.target, nil
}

func TestChatRelayPinsProviderWithoutCatalog(t *testing.T) {
	var gotPath, gotKey string
	var requestBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotKey = r.Header.Get("x-api-key")
		requestBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"ok\"}}\n\n")
		_, _ = io.WriteString(w, "data: {\"type\":\"message_stop\"}\n\n")
	}))
	defer server.Close()

	supply := &chatPinSupply{target: &biz.ChatSupplyTarget{
		Protocol: "anthropic_messages", BaseURL: server.URL,
		APIKey: "sk-ant-upstream", UpstreamModel: "claude-upstream",
	}}
	relay := NewChatRelay(nil, chatCatalogStub{}, supply, log.NewStdLogger(io.Discard))
	optionsRelay, ok := relay.(biz.ChatOptionsRelay)
	if !ok {
		t.Fatal("NewChatRelay() does not implement ChatOptionsRelay")
	}
	result, err := optionsRelay.StreamMessageWithOptions(
		context.Background(), "minimax-m3", nil, &biz.Message{Role: "user", Content: "hello"},
		"", "", biz.ChatOptions{ProviderID: 91}, biz.ChatStreamObserver{},
	)
	if err != nil {
		t.Fatalf("StreamMessageWithOptions() error = %v", err)
	}
	if result == nil || result.Content != "ok" {
		t.Fatalf("content = %+v, want ok", result)
	}
	if supply.gotProtocol != "" || supply.gotProvider != 91 || supply.gotModel != "minimax-m3" {
		t.Fatalf("pinned selector = model=%q protocol=%q provider=%d", supply.gotModel, supply.gotProtocol, supply.gotProvider)
	}
	if gotPath != "/v1/messages" {
		t.Fatalf("path = %q, want Anthropic messages path from the offer, not the catalog", gotPath)
	}
	if gotKey != "sk-ant-upstream" {
		t.Fatalf("x-api-key = %q, want provider key", gotKey)
	}
	var body map[string]any
	if err := json.Unmarshal(requestBody, &body); err != nil {
		t.Fatalf("request body is not JSON: %v", err)
	}
	if got := body["model"]; got != "claude-upstream" {
		t.Fatalf("body model = %v, want upstream model", got)
	}
}

func TestChatRelayCollapsesSelectorInfrastructureFailures(t *testing.T) {
	model := &biz.CatalogModel{
		Slug: "deepseek-v4-flash", Family: "DeepSeek", Status: "live", BillingUnit: "per_1m_tokens",
		APIProtocols: []string{biz.APIProtocolOpenAIChatCompletions}, ModalityOutput: []string{"text"},
	}
	supply := &chatStaticSupply{err: io.ErrUnexpectedEOF}
	relay := NewChatRelay(nil, chatCatalogStub{model: model}, supply, log.NewStdLogger(io.Discard))
	_, err := relay.Stream(context.Background(), model.Slug, nil, "hello", "", "", biz.ChatStreamObserver{})
	appErr := apierr.From(err)
	if appErr.Code != apierr.UpstreamError || appErr.Message != "chat service is temporarily unavailable" {
		t.Fatalf("Stream() error = %+v, want generic upstream error", appErr)
	}
}

func TestJoinChatProviderURL(t *testing.T) {
	tests := []struct {
		name    string
		baseURL string
		path    string
		want    string
		wantErr bool
	}{
		{name: "origin only", baseURL: "https://api.deepseek.com", path: "/v1/chat/completions", want: "https://api.deepseek.com/v1/chat/completions"},
		{name: "base path prefix", baseURL: "https://api.example.com/api/v1/", path: "/v1/chat/completions", want: "https://api.example.com/api/v1/v1/chat/completions"},
		{name: "query preserved", baseURL: "https://generativelanguage.googleapis.com", path: "/v1beta/models/gemini:streamGenerateContent?alt=sse", want: "https://generativelanguage.googleapis.com/v1beta/models/gemini:streamGenerateContent?alt=sse"},
		{name: "escaped path kept verbatim", baseURL: "https://api.example.com", path: "/v1beta/models/gemini%20pro:streamGenerateContent", want: "https://api.example.com/v1beta/models/gemini%20pro:streamGenerateContent"},
		{name: "http allowed for local providers", baseURL: "http://127.0.0.1:11434", path: "/v1/chat/completions", want: "http://127.0.0.1:11434/v1/chat/completions"},
		{name: "rejects non http scheme", baseURL: "ftp://api.example.com", path: "/v1", wantErr: true},
		{name: "rejects userinfo", baseURL: "https://user:pw@api.example.com", path: "/v1", wantErr: true},
		{name: "rejects base query", baseURL: "https://api.example.com?key=1", path: "/v1", wantErr: true},
		{name: "rejects fragment", baseURL: "https://api.example.com#frag", path: "/v1", wantErr: true},
		{name: "rejects empty base", baseURL: " ", path: "/v1", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := joinChatProviderURL(tt.baseURL, tt.path)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("joinChatProviderURL(%q, %q) = %q, want error", tt.baseURL, tt.path, got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("joinChatProviderURL(%q, %q) = %q, %v; want %q", tt.baseURL, tt.path, got, err, tt.want)
			}
		})
	}
}

func TestChatProviderAuthHeader(t *testing.T) {
	tests := []struct {
		name       string
		protocol   chatWireProtocol
		apiKey     string
		wantHeader string
		wantValue  string
	}{
		{name: "openai bearer", protocol: chatProtocolOpenAI, apiKey: "sk-1", wantHeader: "Authorization", wantValue: "Bearer sk-1"},
		{name: "bearer prefix stripped", protocol: chatProtocolOpenAI, apiKey: "Bearer sk-1", wantHeader: "Authorization", wantValue: "Bearer sk-1"},
		{name: "responses bearer", protocol: chatProtocolResponses, apiKey: "sk-2", wantHeader: "Authorization", wantValue: "Bearer sk-2"},
		{name: "anthropic x-api-key", protocol: chatProtocolAnthropic, apiKey: "sk-ant-1", wantHeader: "x-api-key", wantValue: "sk-ant-1"},
		{name: "gemini uses query param", protocol: chatProtocolGemini, apiKey: "gm-1", wantHeader: "", wantValue: ""},
		{name: "empty key", protocol: chatProtocolOpenAI, apiKey: "  ", wantHeader: "", wantValue: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header, value := chatProviderAuthHeader(tt.protocol, tt.apiKey)
			if header != tt.wantHeader || value != tt.wantValue {
				t.Fatalf("chatProviderAuthHeader() = %q, %q; want %q, %q", header, value, tt.wantHeader, tt.wantValue)
			}
		})
	}
}

func TestRetargetChatUpstreamRequest(t *testing.T) {
	t.Run("rewrites body model", func(t *testing.T) {
		req := &chatUpstreamRequest{Protocol: chatProtocolOpenAI, Path: "/v1/chat/completions", Body: []byte(`{"model":"wire-name","messages":[]}`)}
		out, err := retargetChatUpstreamRequest(req, "upstream-name")
		if err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if err := json.Unmarshal(out.Body, &body); err != nil {
			t.Fatal(err)
		}
		if body["model"] != "upstream-name" || out.Path != req.Path {
			t.Fatalf("retargeted request = path %q body %s", out.Path, out.Body)
		}
	})

	t.Run("rewrites gemini path segment", func(t *testing.T) {
		req := &chatUpstreamRequest{Protocol: chatProtocolGemini, Path: "/v1beta/models/gemini-wire:streamGenerateContent"}
		out, err := retargetChatUpstreamRequest(req, "gemini pro/1")
		if err != nil {
			t.Fatal(err)
		}
		if out.Path != "/v1beta/models/"+url.PathEscape("gemini pro/1")+":streamGenerateContent" {
			t.Fatalf("path = %q", out.Path)
		}
	})

	t.Run("rejects empty upstream model", func(t *testing.T) {
		req := &chatUpstreamRequest{Protocol: chatProtocolOpenAI, Path: "/v1/chat/completions", Body: []byte(`{"model":"wire"}`)}
		if _, err := retargetChatUpstreamRequest(req, "  "); err == nil {
			t.Fatal("retargetChatUpstreamRequest() error = nil, want failure")
		}
	})

	t.Run("rejects invalid gemini path", func(t *testing.T) {
		req := &chatUpstreamRequest{Protocol: chatProtocolGemini, Path: "/v1/chat/completions"}
		if _, err := retargetChatUpstreamRequest(req, "gemini-upstream"); err == nil {
			t.Fatal("retargetChatUpstreamRequest() error = nil, want failure")
		}
	})
}
