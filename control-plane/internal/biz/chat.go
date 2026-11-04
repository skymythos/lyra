package biz

import (
	"context"
	"encoding/base64"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// Message is a client-supplied conversation turn. Platform validates and
// forwards it for the current request, but never persists its content.
type Message struct {
	Role             string
	Content          string
	ReasoningContent string
	Attachments      []*Attachment
}

// Attachment is the provider-neutral representation accepted by Chat. Data is
// always raw Base64 (without a data-URL prefix); Platform validates it before
// the data adapter maps it to a provider-native content block.
type Attachment struct {
	Filename       string
	MIMEType       string
	SourceMIMEType string
	Representation string
	Encoding       string
	Data           string
	SizeBytes      int
}

// ChatRelay streams ordinary playground completions directly from supply.
type ChatRelay interface {
	Stream(ctx context.Context, model string, history []*Message, prompt, systemPrompt, reasoningEffort string, observer ChatStreamObserver) (*RelayResult, error)
}

// ChatAttachmentRelay is implemented by relays that can map canonical
// attachments to provider-native request bodies. Keeping the legacy Stream
// seam preserves pure-text callers and test doubles.
type ChatAttachmentRelay interface {
	StreamMessage(ctx context.Context, model string, history []*Message, prompt *Message, systemPrompt, reasoningEffort string, observer ChatStreamObserver) (*RelayResult, error)
}

const ChatToolWebSearch = "web_search"

type ChatTool struct {
	Type string
}

type ChatOptions struct {
	APIProtocol string
	Tools       []ChatTool
	ToolChoice  string
	// ProviderID pins console chat to one supply provider. Zero leaves
	// selection to the highest-weight eligible offer.
	ProviderID int64
}

// ChatOptionsRelay preserves protocol and tool choices together with the
// canonical message. Callers must not silently fall back to an option-less
// relay when any explicit option was supplied.
type ChatOptionsRelay interface {
	StreamMessageWithOptions(ctx context.Context, model string, history []*Message, prompt *Message, systemPrompt, reasoningEffort string, options ChatOptions, observer ChatStreamObserver) (*RelayResult, error)
}

// ChatGatewayRelay sends Lyra calls through the normal Gateway entry point
// with a real, authorized member credential. The secret stays server-side.
type ChatGatewayRelay interface {
	StreamGatewayMessageWithOptions(ctx context.Context, model string, history []*Message, prompt *Message, systemPrompt, reasoningEffort string, options ChatOptions, secret string, observer ChatStreamObserver) (*RelayResult, error)
}

// ChatToolRelay is kept as a compatibility alias for callers that adopted the
// original tool-only interface name.
type ChatToolRelay = ChatOptionsRelay

type ChatCitation struct {
	URL   string
	Title string
}

// ChatStreamMetadata is available as soon as the gateway accepts the request,
// before the first model content frame arrives.
type ChatStreamMetadata struct {
	RequestID string
	Model     string
}

// ChatStreamObserver is the single streaming seam shared by the service and
// relay adapters. Every callback is optional.
type ChatStreamObserver struct {
	OnMetadata       func(ChatStreamMetadata)
	OnDelta          func(string)
	OnReasoningDelta func(string)
	OnSearchStatus   func(string)
	OnCitation       func(ChatCitation)
}

// RelayResult is the normalized result returned by the provider relay.
type RelayResult struct {
	Content          string
	ReasoningContent string
	TokensInput      int
	TokensOutput     int
	TokensReasoning  int
	RequestID        string
}

// ChatUsecase implements stateless in-console chat. Conversation state belongs
// to the client; Platform forwards one model call to the selected supplier.
type ChatUsecase struct {
	identity    *IdentityUsecase
	relay       ChatRelay
	modelAccess ModelAuthorizer
	keys        *APIKeyUsecase
}

// ModelAuthorizer is the Platform model-access seam Chat uses for the model
// list and optional web-search capability checks. Playground send does not
// consult catalog entitlements.
type ModelAuthorizer interface {
	IsAuthorized(context.Context, string) (bool, error)
	VisibleChatModels(context.Context) ([]*CatalogModel, string, error)
	SupportsTool(context.Context, string, string) (bool, error)
}

// NewChatUsecase constructs the stateless chat usecase.
func NewChatUsecase(identity *IdentityUsecase, relay ChatRelay, modelAccess ModelAuthorizer, keys *APIKeyUsecase) *ChatUsecase {
	return &ChatUsecase{identity: identity, relay: relay, modelAccess: modelAccess, keys: keys}
}

// ListModels returns the caller's Platform-scoped Chat inventory. Membership
// and model entitlement are checked on the server; Website filtering is only a
// presentation convenience.
func (uc *ChatUsecase) ListModels(ctx context.Context, userID int64) ([]*CatalogModel, string, error) {
	if uc.identity == nil || uc.modelAccess == nil {
		return nil, "", apierr.New(apierr.InternalError, "chat model access is not configured")
	}
	if _, err := uc.identity.Resolve(ctx, userID); err != nil {
		return nil, "", err
	}
	models, defaultSlug, err := uc.modelAccess.VisibleChatModels(ctx)
	if err != nil {
		return nil, "", err
	}
	return models, defaultSlug, nil
}

const (
	maxMessageContent      = 262144 // 256 KB
	maxSystemPromptContent = 65536  // 64 KB
	maxChatHistoryMessages = 64
	// Leave room under the public 1 MiB request-body limit for the current
	// message, system prompt, JSON structure, and escaping overhead.
	maxChatHistoryContent = 512 * 1024
	maxChatAttachments    = 4
	maxAttachmentBytes    = 8 * 1024 * 1024
	maxAttachmentTotal    = 12 * 1024 * 1024
)

// SendUsage is the terminal usage event of a stream. The authoritative charge
// and call log are produced by the gateway usage pipeline.
type SendUsage struct {
	TokensInput     int
	TokensOutput    int
	TokensReasoning int
	RequestID       string
	Model           string
}

// Send validates caller-owned context and streams one stateless model call.
// It does not create threads, persist messages, or retain prompt/response text.
// apiKeyID selects a member credential for Lyra; ordinary supply chat ignores it.
func (uc *ChatUsecase) Send(ctx context.Context, userID int64, apiKeyID *int64, content, modelSlug,
	systemPrompt, reasoningEffort string, history []*Message, observer ChatStreamObserver) (*SendUsage, error) {
	return uc.SendMessage(ctx, userID, apiKeyID, &Message{Role: "user", Content: content}, modelSlug,
		systemPrompt, reasoningEffort, history, observer)
}

// SendMessage validates and relays a canonical user message with optional
// attachments. Attachments-only messages are valid.
func (uc *ChatUsecase) SendMessage(ctx context.Context, userID int64, apiKeyID *int64, prompt *Message, modelSlug,
	systemPrompt, reasoningEffort string, history []*Message, observer ChatStreamObserver) (*SendUsage, error) {
	return uc.SendMessageWithOptions(ctx, userID, apiKeyID, prompt, modelSlug, systemPrompt, reasoningEffort, history, ChatOptions{}, observer)
}

func (uc *ChatUsecase) SendMessageWithOptions(ctx context.Context, userID int64, apiKeyID *int64, prompt *Message, modelSlug,
	systemPrompt, reasoningEffort string, history []*Message, options ChatOptions, observer ChatStreamObserver) (*SendUsage, error) {
	return uc.sendMessageWithOptions(ctx, userID, apiKeyID, prompt, modelSlug, systemPrompt, reasoningEffort, history, options, observer)
}

func (uc *ChatUsecase) sendMessageWithOptions(ctx context.Context, userID int64, apiKeyID *int64, prompt *Message, modelSlug,
	systemPrompt, reasoningEffort string, history []*Message, options ChatOptions, observer ChatStreamObserver) (*SendUsage, error) {
	if prompt == nil {
		return nil, apierr.New(apierr.ValidationFailed, "message is required")
	}
	if l := len(prompt.Content); l > maxMessageContent || (l < 1 && len(prompt.Attachments) == 0) {
		return nil, apierr.New(apierr.ValidationFailed, "content length out of range")
	}
	attachments, err := normalizeChatAttachments(prompt.Attachments)
	if err != nil {
		return nil, err
	}
	prompt = &Message{Role: "user", Content: prompt.Content, Attachments: attachments}
	model := strings.TrimSpace(modelSlug)
	if model == "" {
		return nil, apierr.New(apierr.ValidationFailed, "model_slug is required")
	}
	if len(systemPrompt) > maxSystemPromptContent {
		return nil, apierr.New(apierr.ValidationFailed, "system_prompt length out of range")
	}
	systemPrompt = strings.TrimSpace(systemPrompt)
	normalizedHistory, err := normalizeChatHistory(history)
	if err != nil {
		return nil, err
	}
	if attachmentBytes(prompt)+attachmentBytesInMessages(normalizedHistory) > maxAttachmentTotal {
		return nil, apierr.New(apierr.ValidationFailed, "attachments are too large")
	}
	reasoningEffort = strings.ToLower(strings.TrimSpace(reasoningEffort))
	if reasoningEffort != "" && reasoningEffort != "low" && reasoningEffort != "medium" && reasoningEffort != "high" {
		return nil, apierr.New(apierr.ValidationFailed, "reasoning_effort must be low, medium, or high")
	}
	options, err = normalizeChatOptions(options)
	if err != nil {
		return nil, err
	}

	if uc.identity == nil {
		return nil, apierr.New(apierr.InternalError, "platform usecase not configured")
	}
	if _, err := uc.identity.Resolve(ctx, userID); err != nil {
		return nil, err
	}
	if uc.modelAccess == nil {
		return nil, apierr.New(apierr.InternalError, "model access resolver not configured")
	}
	// Console chat is an unmetered playground: it forwards to the selected
	// supply provider. Platform catalog entitlements do not apply; the supply
	// offer is the only availability gate.
	if len(options.Tools) > 0 {
		enabled, toolErr := uc.modelAccess.SupportsTool(ctx, model, options.Tools[0].Type)
		if toolErr != nil {
			return nil, toolErr
		}
		if !enabled {
			return nil, apierr.New(apierr.ValidationFailed, "WebSearch is not enabled for this model")
		}
	}
	if uc.relay == nil {
		return nil, apierr.New(apierr.InternalError, "chat relay not configured")
	}
	var relayResult *RelayResult
	if strings.HasPrefix(model, "lyra/") {
		if options.ProviderID != 0 {
			return nil, apierr.New(apierr.ValidationFailed, "provider_id is not valid for a Lyra model")
		}
		if uc.keys == nil {
			return nil, apierr.New(apierr.InternalError, "Lyra API key access is not configured")
		}
		keyID := int64(0)
		if apiKeyID == nil {
			key, keyErr := uc.keys.Personal(ctx, userID)
			if keyErr != nil {
				return nil, keyErr
			}
			keyID = key.ID
		} else {
			keyID = *apiKeyID
		}
		secret, keyErr := uc.keys.Reveal(ctx, userID, keyID)
		if keyErr != nil {
			return nil, keyErr
		}
		gatewayRelay, ok := uc.relay.(ChatGatewayRelay)
		if !ok {
			return nil, apierr.New(apierr.InternalError, "Lyra chat relay not configured")
		}
		relayResult, err = gatewayRelay.StreamGatewayMessageWithOptions(ctx, model, normalizedHistory, prompt, systemPrompt, reasoningEffort, options, secret, observer)
	} else if optionsRelay, ok := uc.relay.(ChatOptionsRelay); ok {
		relayResult, err = optionsRelay.StreamMessageWithOptions(ctx, model, normalizedHistory, prompt, systemPrompt, reasoningEffort, options, observer)
	} else if options.APIProtocol != "" || len(options.Tools) > 0 {
		return nil, apierr.New(apierr.InternalError, "chat options relay not configured")
	} else if attachmentRelay, ok := uc.relay.(ChatAttachmentRelay); ok {
		relayResult, err = attachmentRelay.StreamMessage(ctx, model, normalizedHistory, prompt, systemPrompt, reasoningEffort, observer)
	} else if len(prompt.Attachments) > 0 {
		return nil, apierr.New(apierr.InternalError, "chat attachment relay not configured")
	} else {
		relayResult, err = uc.relay.Stream(ctx, model, normalizedHistory, prompt.Content, systemPrompt, reasoningEffort, observer)
	}
	if err != nil {
		relayErr := apierr.From(err)
		switch relayErr.Code {
		case apierr.ValidationFailed, apierr.RateLimited, apierr.LimitExceedsBudget,
			apierr.InsufficientBalance, apierr.ModelNotAvailable, apierr.UpstreamError:
			return sendUsageFromRelayResult(relayResult, model), err
		}
		return sendUsageFromRelayResult(relayResult, model), apierr.New(apierr.UpstreamError, "upstream stream failed").WithCause(err)
	}
	return sendUsageFromRelayResult(relayResult, model), nil
}

func normalizeChatOptions(options ChatOptions) (ChatOptions, error) {
	protocol := strings.ToLower(strings.TrimSpace(options.APIProtocol))
	switch protocol {
	case APIProtocolOpenAIChatCompletions, APIProtocolOpenAIResponses, APIProtocolAnthropicMessages:
	case "":
	default:
		return ChatOptions{}, apierr.New(apierr.ValidationFailed, "api_protocol is not supported by Chat")
	}
	if len(options.Tools) == 0 {
		if strings.TrimSpace(options.ToolChoice) != "" {
			return ChatOptions{}, apierr.New(apierr.ValidationFailed, "tool_choice requires tools")
		}
		return ChatOptions{APIProtocol: protocol, ProviderID: options.ProviderID}, nil
	}
	if len(options.Tools) != 1 || strings.ToLower(strings.TrimSpace(options.Tools[0].Type)) != ChatToolWebSearch {
		return ChatOptions{}, apierr.New(apierr.ValidationFailed, "unsupported chat tool")
	}
	choice := strings.ToLower(strings.TrimSpace(options.ToolChoice))
	if choice == "" {
		choice = "auto"
	}
	if choice != "auto" {
		return ChatOptions{}, apierr.New(apierr.ValidationFailed, "tool_choice must be auto")
	}
	return ChatOptions{
		APIProtocol: protocol,
		Tools:       []ChatTool{{Type: ChatToolWebSearch}},
		ToolChoice:  choice,
		ProviderID:  options.ProviderID,
	}, nil
}

func attachmentBytes(message *Message) int {
	total := 0
	if message != nil {
		for _, attachment := range message.Attachments {
			if attachment != nil {
				total += attachment.SizeBytes
			}
		}
	}
	return total
}

func attachmentBytesInMessages(messages []*Message) int {
	total := 0
	for _, message := range messages {
		total += attachmentBytes(message)
	}
	return total
}

func normalizeChatAttachments(attachments []*Attachment) ([]*Attachment, error) {
	if len(attachments) > maxChatAttachments {
		return nil, apierr.New(apierr.ValidationFailed, "at most 4 attachments are allowed")
	}
	normalized := make([]*Attachment, 0, len(attachments))
	total := 0
	for _, attachment := range attachments {
		if attachment == nil {
			return nil, apierr.New(apierr.ValidationFailed, "attachment is required")
		}
		filename := strings.TrimSpace(attachment.Filename)
		mimeType := strings.ToLower(strings.TrimSpace(attachment.MIMEType))
		representation := strings.ToLower(strings.TrimSpace(attachment.Representation))
		encoding := strings.ToLower(strings.TrimSpace(attachment.Encoding))
		if filename == "" || len(filename) > 255 || strings.ContainsAny(filename, "\\/\x00") {
			return nil, apierr.New(apierr.ValidationFailed, "attachment filename is invalid")
		}
		if encoding != "base64" {
			return nil, apierr.New(apierr.ValidationFailed, "attachment encoding must be base64")
		}
		decoded, decodeErr := base64.StdEncoding.Strict().DecodeString(attachment.Data)
		if decodeErr != nil {
			return nil, apierr.New(apierr.ValidationFailed, "attachment data is not valid base64")
		}
		if len(decoded) == 0 || len(decoded) > maxAttachmentBytes {
			return nil, apierr.New(apierr.ValidationFailed, "attachment size is out of range")
		}
		if attachment.SizeBytes > 0 && attachment.SizeBytes != len(decoded) {
			return nil, apierr.New(apierr.ValidationFailed, "attachment size_bytes does not match data")
		}
		total += len(decoded)
		if total > maxAttachmentTotal {
			return nil, apierr.New(apierr.ValidationFailed, "attachments are too large")
		}
		switch representation {
		case "native":
			if err := validateNativeAttachment(mimeType, decoded); err != nil {
				return nil, err
			}
		case "extracted_text":
			if mimeType != "text/plain" || !utf8.Valid(decoded) {
				return nil, apierr.New(apierr.ValidationFailed, "extracted attachment must be UTF-8 text/plain")
			}
		default:
			return nil, apierr.New(apierr.ValidationFailed, "attachment representation is invalid")
		}
		normalized = append(normalized, &Attachment{
			Filename: filename, MIMEType: mimeType, SourceMIMEType: strings.ToLower(strings.TrimSpace(attachment.SourceMIMEType)),
			Representation: representation, Encoding: encoding, Data: attachment.Data, SizeBytes: len(decoded),
		})
	}
	return normalized, nil
}

func validateNativeAttachment(mimeType string, decoded []byte) error {
	valid := false
	switch mimeType {
	case "application/pdf":
		valid = len(decoded) >= 5 && string(decoded[:5]) == "%PDF-"
	case "image/png":
		valid = len(decoded) >= 8 && string(decoded[:8]) == "\x89PNG\r\n\x1a\n"
	case "image/jpeg":
		valid = len(decoded) >= 3 && decoded[0] == 0xff && decoded[1] == 0xd8 && decoded[2] == 0xff
	case "image/gif":
		valid = len(decoded) >= 6 && (string(decoded[:6]) == "GIF87a" || string(decoded[:6]) == "GIF89a")
	case "image/webp":
		valid = len(decoded) >= 12 && string(decoded[:4]) == "RIFF" && string(decoded[8:12]) == "WEBP"
	default:
		return apierr.New(apierr.ValidationFailed, fmt.Sprintf("attachment MIME type %s is not supported", mimeType))
	}
	if !valid {
		return apierr.New(apierr.ValidationFailed, "attachment data does not match MIME type")
	}
	return nil
}

func sendUsageFromRelayResult(result *RelayResult, model string) *SendUsage {
	if result == nil {
		return nil
	}
	return &SendUsage{
		TokensInput: result.TokensInput, TokensOutput: result.TokensOutput,
		TokensReasoning: result.TokensReasoning, RequestID: result.RequestID,
		Model: model,
	}
}

func normalizeChatHistory(history []*Message) ([]*Message, error) {
	if len(history) > maxChatHistoryMessages {
		return nil, apierr.New(apierr.ValidationFailed, "history must contain at most 64 messages")
	}
	normalized := make([]*Message, 0, len(history))
	totalContent := 0
	for _, message := range history {
		if message == nil {
			return nil, apierr.New(apierr.ValidationFailed, "history message is required")
		}
		role := strings.ToLower(strings.TrimSpace(message.Role))
		if role != "user" && role != "assistant" {
			return nil, apierr.New(apierr.ValidationFailed, "history role must be user or assistant")
		}
		if len(message.Content) > maxMessageContent || len(message.ReasoningContent) > maxMessageContent ||
			(len(message.Content) < 1 && len(message.ReasoningContent) < 1 && len(message.Attachments) == 0) {
			return nil, apierr.New(apierr.ValidationFailed, "history content length out of range")
		}
		if role != "assistant" && message.ReasoningContent != "" {
			return nil, apierr.New(apierr.ValidationFailed, "history reasoning_content is allowed only for assistant messages")
		}
		attachments, err := normalizeChatAttachments(message.Attachments)
		if err != nil {
			return nil, err
		}
		totalContent += len(message.Content) + len(message.ReasoningContent)
		if totalContent > maxChatHistoryContent {
			return nil, apierr.New(apierr.ValidationFailed, "history content is too large")
		}
		normalized = append(normalized, &Message{
			Role: role, Content: message.Content, ReasoningContent: message.ReasoningContent, Attachments: attachments,
		})
	}
	return normalized, nil
}
