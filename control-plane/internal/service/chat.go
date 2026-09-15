package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// ChatService exposes model discovery and stateless console chat.
type ChatService struct {
	uc      *biz.ChatUsecase
	catalog *biz.CatalogUsecase
	runtime *live.Live
}

// NewChatService constructs the chat service.
func NewChatService(uc *biz.ChatUsecase, catalog *biz.CatalogUsecase, runtime *live.Live) *ChatService {
	return &ChatService{uc: uc, catalog: catalog, runtime: runtime}
}

func resolveConfiguredChatDefault(models []*biz.CatalogModel, fallback, configured string) string {
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return fallback
	}
	for _, model := range models {
		if model != nil && model.Slug == configured {
			return configured
		}
	}
	return fallback
}

// ListModels handles GET /api/v1/chat/model/list.
func (s *ChatService) ListModels(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	models, defaultSlug, err := s.uc.ListModels(ctx, userID)
	if err != nil {
		return fail(ctx, err)
	}
	if s.runtime != nil {
		defaultSlug = resolveConfiguredChatDefault(
			models,
			defaultSlug,
			s.runtime.Snapshot().Chat.DefaultModelSlug,
		)
	}
	return writeChatModels(ctx, models, defaultSlug)
}

// ListCatalogModels serves the internal Admin selector from the provider catalog.
func (s *ChatService) ListCatalogModels(ctx transporthttp.Context) error {
	if s == nil || s.catalog == nil {
		return fail(ctx, apierr.New(apierr.InternalError, "chat model catalog unavailable"))
	}
	models, defaultSlug, err := s.catalog.ChatCapable(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	if s.runtime != nil {
		defaultSlug = resolveConfiguredChatDefault(models, defaultSlug, s.runtime.Snapshot().Chat.DefaultModelSlug)
	}
	return writeChatModels(ctx, models, defaultSlug)
}

func writeChatModels(ctx transporthttp.Context, models []*biz.CatalogModel, defaultSlug string) error {
	type chatModelView struct {
		Slug                  string   `json:"slug"`
		Family                string   `json:"family"`
		APIProtocols          []string `json:"api_protocols"`
		ContextWindow         int      `json:"context_window"`
		SupportsVision        bool     `json:"supports_vision"`
		SupportsTools         bool     `json:"supports_tools"`
		Capabilities          []string `json:"capabilities"`
		ModalityInput         []string `json:"modality_input"`
		SupportedTools        []string `json:"supported_tools"`
		WebSearchAPIProtocols []string `json:"web_search_api_protocols"`
	}
	views := make([]chatModelView, 0, len(models))
	for _, m := range models {
		v := chatModelView{
			Slug:           m.Slug,
			Family:         m.Family,
			APIProtocols:   orEmpty(m.APIProtocols),
			ContextWindow:  m.ContextWindow,
			Capabilities:   orEmpty(m.Capabilities),
			ModalityInput:  orEmpty(m.ModalityInput),
			SupportedTools: orEmpty(m.SupportedTools),
			WebSearchAPIProtocols: func() []string {
				for _, tool := range m.SupportedTools {
					if tool == biz.ChatToolWebSearch {
						return biz.SupportedChatToolAPIProtocols(m, biz.ChatToolWebSearch)
					}
				}
				return []string{}
			}(),
		}
		for _, c := range m.Capabilities {
			if c == "vision" {
				v.SupportsVision = true
			}
			if c == "tools" {
				v.SupportsTools = true
			}
		}
		views = append(views, v)
	}
	ctx.Response().Header().Set("Cache-Control", "private, no-store")
	return success(ctx, map[string]any{
		"items":        views,
		"default_slug": defaultSlug,
	})
}

type sendMessageRequest struct {
	// APIKeyID is accepted for wire compatibility and ignored: console chat is
	// an unmetered playground that calls the configured supply provider
	// directly, never a member API key.
	APIKeyID        string `json:"api_key_id"`
	ProviderID      string `json:"provider_id"`
	Content         string `json:"content"`
	ModelSlug       string `json:"model_slug"`
	APIProtocol     string `json:"api_protocol"`
	SystemPrompt    string `json:"system_prompt"`
	ReasoningEffort string `json:"reasoning_effort"`
	History         []struct {
		Role             string                  `json:"role"`
		Content          string                  `json:"content"`
		ReasoningContent string                  `json:"reasoning_content"`
		Attachments      []chatAttachmentRequest `json:"attachments"`
	} `json:"history"`
	Attachments []chatAttachmentRequest `json:"attachments"`
	Tools       []struct {
		Type string `json:"type"`
	} `json:"tools"`
	ToolChoice string `json:"tool_choice"`
}

type chatAttachmentRequest struct {
	Filename       string `json:"filename"`
	MIMEType       string `json:"mime_type"`
	SourceMIMEType string `json:"source_mime_type"`
	Representation string `json:"representation"`
	Encoding       string `json:"encoding"`
	Data           string `json:"data"`
	SizeBytes      int    `json:"size_bytes"`
}

func toBizChatAttachments(items []chatAttachmentRequest) []*biz.Attachment {
	attachments := make([]*biz.Attachment, 0, len(items))
	for _, item := range items {
		attachments = append(attachments, &biz.Attachment{
			Filename: item.Filename, MIMEType: item.MIMEType, SourceMIMEType: item.SourceMIMEType,
			Representation: item.Representation, Encoding: item.Encoding, Data: item.Data, SizeBytes: item.SizeBytes,
		})
	}
	return attachments
}

type chatTimingEvent struct {
	FirstTokenAt        string `json:"first_token_at,omitempty"`
	FirstTokenLatencyMs *int64 `json:"first_token_latency_ms,omitempty"`
	CompletedAt         string `json:"completed_at,omitempty"`
	TotalLatencyMs      *int64 `json:"total_latency_ms,omitempty"`
}

type chatStreamTiming struct {
	mu                  sync.Mutex
	startedAt           time.Time
	firstTokenAt        string
	firstTokenLatencyMs *int64
}

func newChatStreamTiming(startedAt time.Time) *chatStreamTiming {
	return &chatStreamTiming{startedAt: startedAt}
}

func nonNegativeMilliseconds(duration time.Duration) int64 {
	milliseconds := duration.Milliseconds()
	if milliseconds < 0 {
		return 0
	}
	return milliseconds
}

func (t *chatStreamTiming) markFirstToken(at time.Time) (chatTimingEvent, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.firstTokenLatencyMs != nil {
		return chatTimingEvent{}, false
	}
	latencyMs := nonNegativeMilliseconds(at.Sub(t.startedAt))
	t.firstTokenAt = at.UTC().Format(time.RFC3339Nano)
	t.firstTokenLatencyMs = &latencyMs
	return chatTimingEvent{
		FirstTokenAt:        t.firstTokenAt,
		FirstTokenLatencyMs: &latencyMs,
	}, true
}

func (t *chatStreamTiming) complete(at time.Time) chatTimingEvent {
	t.mu.Lock()
	defer t.mu.Unlock()
	totalLatencyMs := nonNegativeMilliseconds(at.Sub(t.startedAt))
	return chatTimingEvent{
		FirstTokenAt:        t.firstTokenAt,
		FirstTokenLatencyMs: t.firstTokenLatencyMs,
		CompletedAt:         at.UTC().Format(time.RFC3339Nano),
		TotalLatencyMs:      &totalLatencyMs,
	}
}

// SendMessage handles POST /api/v1/chat/message/send. Conversation history is
// supplied by the client for this request and is not persisted by Platform.
func (s *ChatService) SendMessage(ctx transporthttp.Context) error {
	return s.sendMessage(ctx)
}

func (s *ChatService) sendMessage(ctx transporthttp.Context) error {
	timing := newChatStreamTiming(time.Now())
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req sendMessageRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	apiKeyID, err := decodeChatAPIKeySelector(req.APIKeyID)
	if err != nil {
		return fail(ctx, err)
	}
	providerID, err := decodeChatProviderID(req.ProviderID)
	if err != nil {
		return fail(ctx, err)
	}
	history := make([]*biz.Message, 0, len(req.History))
	for _, message := range req.History {
		history = append(history, &biz.Message{
			Role: message.Role, Content: message.Content, ReasoningContent: message.ReasoningContent,
			Attachments: toBizChatAttachments(message.Attachments),
		})
	}

	w := ctx.Response()
	flusher, ok := w.(http.Flusher)
	if !ok {
		return fail(ctx, apierr.New(apierr.InternalError, "streaming unsupported"))
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	writeEvent := func(event string, payload any) {
		data, _ := json.Marshal(payload)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data)
		flusher.Flush()
	}
	writeFirstTokenTiming := func(delta string) {
		if delta == "" {
			return
		}
		if payload, first := timing.markFirstToken(time.Now()); first {
			writeEvent("timing", payload)
		}
	}

	tools := make([]biz.ChatTool, 0, len(req.Tools))
	for _, tool := range req.Tools {
		tools = append(tools, biz.ChatTool{Type: tool.Type})
	}
	observer := biz.ChatStreamObserver{
		OnMetadata: func(metadata biz.ChatStreamMetadata) {
			writeEvent("meta", map[string]any{"request_id": metadata.RequestID, "model": metadata.Model})
		},
		OnDelta: func(delta string) {
			writeFirstTokenTiming(delta)
			writeEvent("chunk", map[string]any{"delta": delta})
		},
		OnReasoningDelta: func(delta string) {
			writeFirstTokenTiming(delta)
			writeEvent("reasoning", map[string]any{"delta": delta})
		},
		OnSearchStatus: func(status string) {
			writeEvent("search", map[string]any{"status": status})
		},
		OnCitation: func(citation biz.ChatCitation) {
			writeEvent("citation", map[string]any{"url": citation.URL, "title": citation.Title})
		},
	}
	usage, sendErr := s.uc.SendMessageWithOptions(ctx, userID, apiKeyID,
		&biz.Message{Role: "user", Content: req.Content, Attachments: toBizChatAttachments(req.Attachments)},
		req.ModelSlug, req.SystemPrompt, req.ReasoningEffort, history, biz.ChatOptions{APIProtocol: req.APIProtocol, Tools: tools, ToolChoice: req.ToolChoice, ProviderID: providerID}, observer)
	writeEvent("timing", timing.complete(time.Now()))
	if sendErr != nil {
		writeEvent("error", chatErrorEventPayload(sendErr, usage))
		return nil
	}
	writeEvent("usage", map[string]any{
		"tokens_input":     usage.TokensInput,
		"tokens_output":    usage.TokensOutput,
		"tokens_reasoning": usage.TokensReasoning,
		"request_id":       usage.RequestID,
		"model":            usage.Model,
	})
	writeEvent("done", map[string]any{"finish_reason": "stop"})
	return nil
}

func chatErrorEventPayload(err error, usage *biz.SendUsage) map[string]any {
	appErr := apierr.From(err)
	code := appErr.Code.String()
	payload := map[string]any{"code": code, "message": appErr.Message}
	if appErr.Details != nil {
		if upstreamCode, ok := appErr.Details["upstream_code"].(string); ok && upstreamCode != "" {
			payload["reason_code"] = upstreamCode
		}
		if status, ok := appErr.Details["upstream_status"].(int); ok && status > 0 {
			payload["upstream_status"] = status
		}
	}
	if usage != nil && usage.RequestID != "" {
		payload["request_id"] = usage.RequestID
	}
	return payload
}

func decodeChatProviderID(raw string) (int64, error) {
	selector := strings.TrimSpace(raw)
	if selector == "" {
		return 0, nil
	}
	return supplyID(selector)
}

func decodeChatAPIKeySelector(raw string) (*int64, error) {
	selector := strings.TrimSpace(raw)
	if selector == "" || selector == "default" {
		return nil, nil
	}
	decoded, err := idcodec.Decode(idcodec.PrefixAPIKey, selector)
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "invalid api_key_id")
	}
	return &decoded, nil
}
