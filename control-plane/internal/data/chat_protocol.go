package data

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type chatWireProtocol string

const (
	chatProtocolOpenAI    chatWireProtocol = "openai_chat"
	chatProtocolResponses chatWireProtocol = "openai_responses"
	chatProtocolAnthropic chatWireProtocol = "anthropic_messages"
	chatProtocolGemini    chatWireProtocol = "gemini_generate_content"
	chatAnthropicVersion                   = "2023-06-01"
	// Some catalogs expose the binary-friendly 128 Ki token capacity as
	// 131072, while Anthropic-compatible Bedrock routes validate max_tokens
	// against the provider's decimal 128000 ceiling.
	chatAnthropicMaxOutputTokens = 128_000
)

var errChatWebSearchNeedsOrchestration = errors.New("chat web search requires external orchestration")

type normalizedChatFrame struct {
	Text            string
	Reasoning       string
	TokensInput     int
	TokensOutput    int
	TokensReasoning int
	Done            bool
	Err             error
	ErrorRequestID  string
	SearchStatus    string
	Citations       []biz.ChatCitation
}

type chatUpstreamRequest struct {
	Path     string
	Body     []byte
	Protocol chatWireProtocol
}

func selectChatProtocol(model *biz.CatalogModel, reasoningEffort string) chatWireProtocol {
	// The catalog protocol is authoritative even when the user leaves reasoning
	// on automatic/default. Falling back to OpenAI solely because effort is
	// empty can send native-only models to the wrong endpoint and also makes the
	// gateway reject otherwise valid native-protocol fallback candidates.
	if model == nil {
		return chatProtocolOpenAI
	}
	protocols := model.APIProtocols
	if len(protocols) == 0 {
		protocols = biz.APIProtocolsForModel(model.Slug, model.Family, model.Endpoints)
	}
	for _, protocol := range protocols {
		switch protocol {
		case biz.APIProtocolOpenAIResponses:
			return chatProtocolResponses
		case biz.APIProtocolOpenAIChatCompletions:
			return chatProtocolOpenAI
		case biz.APIProtocolAnthropicMessages:
			return chatProtocolAnthropic
		case biz.APIProtocolGeminiGenerateContent:
			return chatProtocolGemini
		}
	}
	return chatProtocolOpenAI
}

func buildChatUpstreamRequest(model *biz.CatalogModel, modelSlug string, history []*biz.Message, prompt, systemPrompt, reasoningEffort string) (*chatUpstreamRequest, error) {
	return buildChatUpstreamMessageRequest(model, modelSlug, history, &biz.Message{Role: "user", Content: prompt}, systemPrompt, reasoningEffort)
}

func buildChatUpstreamMessageRequest(model *biz.CatalogModel, modelSlug string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string) (*chatUpstreamRequest, error) {
	return buildChatUpstreamMessageRequestWithOptions(model, modelSlug, history, prompt, systemPrompt, reasoningEffort, biz.ChatOptions{})
}

func buildChatUpstreamMessageRequestWithOptions(model *biz.CatalogModel, modelSlug string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string, options biz.ChatOptions) (*chatUpstreamRequest, error) {
	requests, err := buildChatUpstreamMessageRequestsWithOptions(model, modelSlug, history, prompt, systemPrompt, reasoningEffort, options)
	if err != nil {
		return nil, err
	}
	return requests[0], nil
}

func buildChatUpstreamMessageRequests(model *biz.CatalogModel, modelSlug string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string) ([]*chatUpstreamRequest, error) {
	return buildChatUpstreamMessageRequestsWithOptions(model, modelSlug, history, prompt, systemPrompt, reasoningEffort, biz.ChatOptions{})
}

func buildChatUpstreamMessageRequestsWithOptions(model *biz.CatalogModel, modelSlug string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string, options biz.ChatOptions) ([]*chatUpstreamRequest, error) {
	if hasChatWebSearch(options) &&
		!modelSupportsAPIProtocol(model, biz.APIProtocolOpenAIChatCompletions) &&
		!modelSupportsAPIProtocol(model, biz.APIProtocolOpenAIResponses) &&
		!modelSupportsAPIProtocol(model, biz.APIProtocolAnthropicMessages) {
		return nil, errChatWebSearchNeedsOrchestration
	}
	protocol := selectChatProtocolForMessages(model, reasoningEffort, history, prompt, options)
	strict := strings.TrimSpace(options.APIProtocol) != ""
	if strict {
		var err error
		protocol, err = strictChatProtocol(model, history, prompt, options)
		if err != nil {
			return nil, err
		}
	}
	primary, err := buildChatUpstreamRequestForWire(protocol, model, modelSlug, history, prompt, systemPrompt, reasoningEffort, options)
	if err != nil {
		return nil, err
	}
	requests := []*chatUpstreamRequest{primary}
	if strict {
		return requests, nil
	}
	if primary.Protocol != chatProtocolResponses ||
		!modelSupportsAPIProtocol(model, biz.APIProtocolOpenAIChatCompletions) ||
		!shouldOfferOpenAIChatFallback(model, history, prompt, options) {
		return requests, nil
	}
	fallback, err := buildOpenAIChatRequest(model, modelSlug, history, prompt, systemPrompt, reasoningEffort, options)
	if err != nil {
		return nil, err
	}
	return append(requests, fallback), nil
}

func buildChatUpstreamRequestForWire(protocol chatWireProtocol, model *biz.CatalogModel, modelSlug string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string, options biz.ChatOptions) (*chatUpstreamRequest, error) {
	switch protocol {
	case chatProtocolResponses:
		return buildOpenAIResponsesRequest(modelSlug, history, prompt, systemPrompt, reasoningEffort, options)
	case chatProtocolAnthropic:
		return buildAnthropicChatRequest(model, modelSlug, history, prompt, systemPrompt, reasoningEffort, options)
	case chatProtocolGemini:
		return buildGeminiChatRequest(modelSlug, history, prompt, systemPrompt, reasoningEffort, options)
	default:
		return buildOpenAIChatRequest(model, modelSlug, history, prompt, systemPrompt, reasoningEffort, options)
	}
}

func strictChatProtocol(model *biz.CatalogModel, history []*biz.Message, prompt *biz.Message, options biz.ChatOptions) (chatWireProtocol, error) {
	if !modelSupportsAPIProtocol(model, options.APIProtocol) {
		return "", apierr.New(apierr.ValidationFailed, "selected api_protocol is not supported by the model")
	}
	if hasChatWebSearch(options) {
		supported := biz.SupportedChatToolAPIProtocols(model, biz.ChatToolWebSearch)
		found := false
		for _, protocol := range supported {
			if protocol == options.APIProtocol {
				found = true
				break
			}
		}
		if !found {
			return "", apierr.New(apierr.ValidationFailed, "Web Search is not supported by the selected api_protocol")
		}
	}
	if options.APIProtocol == biz.APIProtocolOpenAIChatCompletions && messagesHaveNativePDFs(history, prompt) {
		return "", apierr.New(apierr.ValidationFailed, "native PDF attachments are not supported by the selected api_protocol")
	}
	switch options.APIProtocol {
	case biz.APIProtocolOpenAIChatCompletions:
		return chatProtocolOpenAI, nil
	case biz.APIProtocolOpenAIResponses:
		return chatProtocolResponses, nil
	case biz.APIProtocolAnthropicMessages:
		return chatProtocolAnthropic, nil
	default:
		return "", apierr.New(apierr.ValidationFailed, "api_protocol is not supported by Chat")
	}
}

func messagesHaveNativePDFs(history []*biz.Message, prompt *biz.Message) bool {
	for _, message := range append(append([]*biz.Message{}, history...), prompt) {
		if message == nil {
			continue
		}
		for _, attachment := range message.Attachments {
			if attachment != nil && attachment.Representation == "native" && attachment.MIMEType == "application/pdf" {
				return true
			}
		}
	}
	return false
}

func selectChatProtocolForMessages(model *biz.CatalogModel, reasoningEffort string, history []*biz.Message, prompt *biz.Message, options biz.ChatOptions) chatWireProtocol {
	if hasChatWebSearch(options) {
		if modelSupportsAPIProtocol(model, biz.APIProtocolOpenAIChatCompletions) {
			return chatProtocolOpenAI
		}
	}
	protocol := selectChatProtocol(model, reasoningEffort)
	if protocol != chatProtocolOpenAI || !modelSupportsAPIProtocol(model, biz.APIProtocolOpenAIResponses) {
		return protocol
	}
	if !messagesHaveNativeAttachments(history, prompt) {
		return protocol
	}
	// Resource Center can advertise both OpenAI protocols while an aggregator's
	// Chat Completions compatibility route does not expose the model's native
	// multimodal path. Keep pure/extracted text on the existing route, but use
	// Responses for native images/PDFs.
	return chatProtocolResponses
}

func shouldOfferOpenAIChatFallback(model *biz.CatalogModel, history []*biz.Message, prompt *biz.Message, options biz.ChatOptions) bool {
	if messagesHaveOnlyNativeImageAttachments(history, prompt) {
		return true
	}
	return false
}

func messagesHaveNativeAttachments(history []*biz.Message, prompt *biz.Message) bool {
	for _, message := range history {
		if messageHasNativeAttachments(message) {
			return true
		}
	}
	return messageHasNativeAttachments(prompt)
}

func messagesHaveOnlyNativeImageAttachments(history []*biz.Message, prompt *biz.Message) bool {
	sawNativeImage := false
	for _, message := range append(append([]*biz.Message{}, history...), prompt) {
		if message == nil {
			continue
		}
		for _, attachment := range message.Attachments {
			if attachment == nil || attachment.Representation != "native" {
				continue
			}
			if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(attachment.MIMEType)), "image/") {
				return false
			}
			sawNativeImage = true
		}
	}
	return sawNativeImage
}

func messageHasNativeAttachments(message *biz.Message) bool {
	if message == nil {
		return false
	}
	for _, attachment := range message.Attachments {
		if attachment != nil && attachment.Representation == "native" {
			return true
		}
	}
	return false
}

func modelSupportsAPIProtocol(model *biz.CatalogModel, want string) bool {
	if model == nil {
		return false
	}
	protocols := model.APIProtocols
	if len(protocols) == 0 {
		protocols = biz.APIProtocolsForModel(model.Slug, model.Family, model.Endpoints)
	}
	for _, protocol := range protocols {
		if protocol == want {
			return true
		}
	}
	return false
}

func buildOpenAIChatRequest(catalogModel *biz.CatalogModel, model string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string, optionList ...biz.ChatOptions) (*chatUpstreamRequest, error) {
	options := firstChatOptions(optionList)
	messages := make([]map[string]any, 0, len(history)+2)
	if systemPrompt != "" {
		messages = append(messages, map[string]any{"role": "system", "content": systemPrompt})
	}
	for _, message := range history {
		item := map[string]any{"role": message.Role, "content": openAIChatContent(message)}
		if message.Role == "assistant" && message.ReasoningContent != "" {
			item["reasoning_content"] = message.ReasoningContent
		}
		messages = append(messages, item)
	}
	messages = append(messages, map[string]any{"role": "user", "content": openAIChatContent(prompt)})
	body := map[string]any{
		"model":          model,
		"messages":       messages,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	if reasoningEffort != "" {
		body["reasoning_effort"] = reasoningEffort
	}
	if len(options.Tools) > 0 {
		applyOpenAIChatWebSearch(body)
	}
	return marshalChatUpstreamRequest("/v1/chat/completions", chatProtocolOpenAI, body)
}

func applyOpenAIChatWebSearch(body map[string]any) {
	body["tools"] = []map[string]any{{
		"type": "function",
		"function": map[string]any{
			"name":        "web_search",
			"description": "Search the public web for current information.",
			"parameters": map[string]any{
				"type":                 "object",
				"properties":           map[string]any{"query": map[string]any{"type": "string", "minLength": 1}},
				"required":             []string{"query"},
				"additionalProperties": false,
			},
		},
	}}
	body["tool_choice"] = "auto"
}

func hasChatWebSearch(options biz.ChatOptions) bool {
	for _, tool := range options.Tools {
		if tool.Type == biz.ChatToolWebSearch {
			return true
		}
	}
	return false
}

func isZhipuFamily(model *biz.CatalogModel) bool {
	return biz.ChatWebSearchAdapterForModel(model) == biz.ChatWebSearchAdapterZhipu
}

func isAlibabaFamily(model *biz.CatalogModel) bool {
	return biz.ChatWebSearchAdapterForModel(model) == biz.ChatWebSearchAdapterAlibaba
}

func buildOpenAIResponsesRequest(model string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string, optionList ...biz.ChatOptions) (*chatUpstreamRequest, error) {
	options := firstChatOptions(optionList)
	input := make([]map[string]any, 0, len(history)+1)
	for _, message := range append(append([]*biz.Message{}, history...), prompt) {
		input = append(input, map[string]any{"role": message.Role, "content": openAIResponsesContent(message)})
	}
	body := map[string]any{"model": model, "input": input, "stream": true}
	if systemPrompt != "" {
		body["instructions"] = systemPrompt
	}
	if reasoningEffort != "" {
		body["reasoning"] = map[string]any{"effort": reasoningEffort}
	}
	if len(options.Tools) > 0 {
		body["tools"] = []map[string]any{{"type": "web_search"}}
		body["tool_choice"] = "auto"
	}
	return marshalChatUpstreamRequest("/v1/responses", chatProtocolResponses, body)
}

func buildAnthropicChatRequest(model *biz.CatalogModel, modelSlug string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string, optionList ...biz.ChatOptions) (*chatUpstreamRequest, error) {
	options := firstChatOptions(optionList)
	messages := make([]map[string]any, 0, len(history)+1)
	for _, message := range history {
		if message.Role == "user" || message.Role == "assistant" {
			messages = append(messages, map[string]any{"role": message.Role, "content": anthropicContent(message)})
		}
	}
	messages = append(messages, map[string]any{"role": "user", "content": anthropicContent(prompt)})
	maxTokens := 16_384
	if model != nil && model.MaxOutputTokens > 0 {
		maxTokens = model.MaxOutputTokens
	}
	maxTokens = min(maxTokens, chatAnthropicMaxOutputTokens)
	body := map[string]any{
		"model":      modelSlug,
		"messages":   messages,
		"max_tokens": maxTokens,
		"stream":     true,
	}
	if systemPrompt != "" {
		body["system"] = systemPrompt
	}
	if len(options.Tools) > 0 {
		body["tools"] = []map[string]any{{"type": "web_search_20250305", "name": "web_search", "max_uses": 5}}
		body["tool_choice"] = map[string]any{"type": "auto"}
	}
	if reasoningEffort != "" {
		if anthropicUsesImplicitAdaptiveThinking(modelSlug) {
			body["output_config"] = map[string]any{"effort": reasoningEffort}
		} else if anthropicUsesExplicitAdaptiveThinking(modelSlug) {
			body["thinking"] = map[string]any{"type": "adaptive"}
			body["output_config"] = map[string]any{"effort": reasoningEffort}
		} else {
			budget := anthropicThinkingBudget(reasoningEffort)
			if budget >= maxTokens {
				return nil, fmt.Errorf("anthropic thinking budget %d must be lower than model max output %d", budget, maxTokens)
			}
			body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
			if strings.Contains(chatReasoningModelName(modelSlug), "opus-4-5") {
				body["output_config"] = map[string]any{"effort": reasoningEffort}
			}
		}
	}
	return marshalChatUpstreamRequest("/v1/messages", chatProtocolAnthropic, body)
}

func buildGeminiChatRequest(model string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string, optionList ...biz.ChatOptions) (*chatUpstreamRequest, error) {
	options := firstChatOptions(optionList)
	if reasoningEffort != "" {
		if err := validateGeminiReasoningEffort(model, reasoningEffort); err != nil {
			return nil, err
		}
	}
	contents := make([]map[string]any, 0, len(history)+1)
	for _, message := range history {
		role := message.Role
		if role == "assistant" {
			role = "model"
		}
		if role == "user" || role == "model" {
			contents = append(contents, map[string]any{"role": role, "parts": geminiParts(message)})
		}
	}
	contents = append(contents, map[string]any{"role": "user", "parts": geminiParts(prompt)})
	body := map[string]any{"contents": contents}
	if reasoningEffort != "" {
		thinkingConfig := map[string]any{"includeThoughts": true}
		if geminiUsesThinkingLevel(model) {
			thinkingConfig["thinkingLevel"] = reasoningEffort
		} else {
			thinkingConfig["thinkingBudget"] = geminiThinkingBudget(reasoningEffort)
		}
		body["generationConfig"] = map[string]any{"thinkingConfig": thinkingConfig}
	}
	if systemPrompt != "" {
		body["systemInstruction"] = map[string]any{"parts": []map[string]string{{"text": systemPrompt}}}
	}
	if len(options.Tools) > 0 {
		body["tools"] = []map[string]any{{"google_search": map[string]any{}}}
	}
	path := "/v1beta/models/" + url.PathEscape(model) + ":streamGenerateContent?alt=sse"
	return marshalChatUpstreamRequest(path, chatProtocolGemini, body)
}

func firstChatOptions(options []biz.ChatOptions) biz.ChatOptions {
	if len(options) == 0 {
		return biz.ChatOptions{}
	}
	return options[0]
}

func attachmentText(attachment *biz.Attachment) string {
	decoded, _ := base64.StdEncoding.DecodeString(attachment.Data)
	return string(decoded)
}

func openAIChatContent(message *biz.Message) any {
	if len(message.Attachments) == 0 {
		return message.Content
	}
	parts := make([]map[string]any, 0, len(message.Attachments)+1)
	if message.Content != "" {
		parts = append(parts, map[string]any{"type": "text", "text": message.Content})
	}
	for _, attachment := range message.Attachments {
		switch {
		case attachment.Representation == "extracted_text":
			parts = append(parts, map[string]any{"type": "text", "text": attachmentText(attachment)})
		case strings.HasPrefix(attachment.MIMEType, "image/"):
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL(attachment)}})
		default:
			parts = append(parts, map[string]any{"type": "file", "file": map[string]any{"filename": attachment.Filename, "file_data": dataURL(attachment)}})
		}
	}
	return parts
}

func openAIResponsesContent(message *biz.Message) []map[string]any {
	parts := make([]map[string]any, 0, len(message.Attachments)+1)
	textType := "input_text"
	if message.Role == "assistant" {
		textType = "output_text"
	}
	if message.Content != "" {
		parts = append(parts, map[string]any{"type": textType, "text": message.Content})
	}
	for _, attachment := range message.Attachments {
		switch {
		case attachment.Representation == "extracted_text":
			parts = append(parts, map[string]any{"type": textType, "text": attachmentText(attachment)})
		case strings.HasPrefix(attachment.MIMEType, "image/"):
			parts = append(parts, map[string]any{"type": "input_image", "image_url": dataURL(attachment)})
		default:
			parts = append(parts, map[string]any{"type": "input_file", "filename": attachment.Filename, "file_data": dataURL(attachment)})
		}
	}
	return parts
}

func anthropicContent(message *biz.Message) []map[string]any {
	parts := make([]map[string]any, 0, len(message.Attachments)+1)
	if message.Content != "" {
		parts = append(parts, map[string]any{"type": "text", "text": message.Content})
	}
	for _, attachment := range message.Attachments {
		switch {
		case attachment.Representation == "extracted_text":
			parts = append(parts, map[string]any{"type": "text", "text": attachmentText(attachment)})
		case strings.HasPrefix(attachment.MIMEType, "image/"):
			parts = append(parts, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": attachment.MIMEType, "data": attachment.Data}})
		default:
			parts = append(parts, map[string]any{"type": "document", "source": map[string]any{"type": "base64", "media_type": attachment.MIMEType, "data": attachment.Data}, "title": attachment.Filename})
		}
	}
	return parts
}

func geminiParts(message *biz.Message) []map[string]any {
	parts := make([]map[string]any, 0, len(message.Attachments)+1)
	if message.Content != "" {
		parts = append(parts, map[string]any{"text": message.Content})
	}
	for _, attachment := range message.Attachments {
		if attachment.Representation == "extracted_text" {
			parts = append(parts, map[string]any{"text": attachmentText(attachment)})
		} else {
			parts = append(parts, map[string]any{"inline_data": map[string]any{"mime_type": attachment.MIMEType, "data": attachment.Data}})
		}
	}
	return parts
}

func dataURL(attachment *biz.Attachment) string {
	return "data:" + attachment.MIMEType + ";base64," + attachment.Data
}

func chatReasoningModelName(model string) string {
	return strings.ToLower(model[strings.LastIndexByte(model, '/')+1:])
}

func validateGeminiReasoningEffort(model, effort string) error {
	slug := chatReasoningModelName(model)
	if strings.Contains(slug, "3.1-flash-lite-image") && effort != "high" {
		return fmt.Errorf("Gemini %s supports high only in the unified reasoning controls", model)
	}
	if strings.Contains(slug, "3-pro-preview") && effort == "medium" {
		return fmt.Errorf("Gemini %s does not support medium thinking level", model)
	}
	return nil
}

func marshalChatUpstreamRequest(path string, protocol chatWireProtocol, body map[string]any) (*chatUpstreamRequest, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return &chatUpstreamRequest{Path: path, Body: raw, Protocol: protocol}, nil
}

func anthropicThinkingBudget(effort string) int {
	switch effort {
	case "low":
		return 1_024
	case "high":
		return 8_192
	default:
		return 4_096
	}
}

func anthropicUsesImplicitAdaptiveThinking(model string) bool {
	slug := chatReasoningModelName(model)
	return strings.Contains(slug, "fable-5") ||
		strings.Contains(slug, "mythos-5") ||
		strings.Contains(slug, "mythos-preview") ||
		strings.Contains(slug, "sonnet-5")
}

func anthropicUsesExplicitAdaptiveThinking(model string) bool {
	slug := chatReasoningModelName(model)
	return strings.Contains(slug, "opus-4-8") ||
		strings.Contains(slug, "opus-4-7") ||
		strings.Contains(slug, "opus-4-6") ||
		strings.Contains(slug, "sonnet-4-6")
}

func geminiUsesThinkingLevel(model string) bool {
	return strings.HasPrefix(chatReasoningModelName(model), "gemini-3")
}

func geminiThinkingBudget(effort string) int {
	switch effort {
	case "low":
		return 1_024
	case "high":
		return 24_576
	default:
		return 8_192
	}
}

func parseChatStreamFrame(protocol chatWireProtocol, data string) normalizedChatFrame {
	requestID := parseChatUpstreamRequestID([]byte(data))
	var frame normalizedChatFrame
	switch protocol {
	case chatProtocolResponses:
		frame = parseOpenAIResponsesStreamFrame(data)
	case chatProtocolAnthropic:
		frame = parseAnthropicStreamFrame(data)
	case chatProtocolGemini:
		frame = parseGeminiStreamFrame(data)
	default:
		text, reasoning, inTok, outTok, reasoningTok, err := parseOpenAIStreamFrame(data)
		var terminal struct {
			Choices []struct {
				FinishReason *string `json:"finish_reason"`
			} `json:"choices"`
		}
		_ = json.Unmarshal([]byte(data), &terminal)
		var rawFrame any
		_ = json.Unmarshal([]byte(data), &rawFrame)
		done := false
		for _, choice := range terminal.Choices {
			if choice.FinishReason != nil && strings.TrimSpace(*choice.FinishReason) != "" {
				done = true
				break
			}
		}
		citations := collectChatCitations(rawFrame)
		searchStatus := ""
		if len(citations) > 0 {
			searchStatus = "completed"
		}
		frame = normalizedChatFrame{Text: text, Reasoning: reasoning, TokensInput: inTok, TokensOutput: outTok, TokensReasoning: reasoningTok, Done: done, Err: err, SearchStatus: searchStatus, Citations: citations}
	}
	if frame.Err != nil {
		frame.ErrorRequestID = requestID
	}
	return frame
}

func parseOpenAIResponsesStreamFrame(data string) normalizedChatFrame {
	if upstreamErr := parseChatUpstreamError(0, []byte(data)); upstreamErr != nil {
		return normalizedChatFrame{Err: upstreamErr}
	}
	var event struct {
		Type  string `json:"type"`
		Delta string `json:"delta"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
		Response struct {
			Error json.RawMessage `json:"error"`
			Usage struct {
				InputTokens   int `json:"input_tokens"`
				OutputTokens  int `json:"output_tokens"`
				OutputDetails struct {
					ReasoningTokens int `json:"reasoning_tokens"`
				} `json:"output_tokens_details"`
			} `json:"usage"`
		} `json:"response"`
		Annotation any `json:"annotation"`
		Item       any `json:"item"`
	}
	if json.Unmarshal([]byte(data), &event) != nil {
		return normalizedChatFrame{}
	}
	if len(event.Response.Error) > 0 && string(event.Response.Error) != "null" {
		if upstreamErr := parseChatUpstreamError(0, event.Response.Error); upstreamErr != nil {
			return normalizedChatFrame{Err: upstreamErr}
		}
	}
	if event.Error != nil || event.Type == "error" || event.Type == "response.failed" || event.Type == "response.incomplete" {
		return normalizedChatFrame{Err: fmt.Errorf("openai responses stream error")}
	}
	frame := normalizedChatFrame{
		TokensInput: event.Response.Usage.InputTokens, TokensOutput: event.Response.Usage.OutputTokens,
		TokensReasoning: event.Response.Usage.OutputDetails.ReasoningTokens, Done: event.Type == "response.completed",
	}
	switch event.Type {
	case "response.output_text.delta":
		frame.Text = event.Delta
	case "response.reasoning_text.delta", "response.reasoning_summary_text.delta":
		frame.Reasoning = event.Delta
	case "response.web_search_call.in_progress", "response.web_search_call.searching":
		frame.SearchStatus = "searching"
	case "response.web_search_call.completed":
		frame.SearchStatus = "completed"
	case "response.output_text.annotation.added":
		frame.Citations = collectChatCitations(event.Annotation)
	case "response.output_item.done":
		frame.Citations = collectChatCitations(event.Item)
	}
	return frame
}

func parseAnthropicStreamFrame(data string) normalizedChatFrame {
	if upstreamErr := parseChatUpstreamError(0, []byte(data)); upstreamErr != nil {
		return normalizedChatFrame{Err: upstreamErr}
	}
	var frame struct {
		Type  string `json:"type"`
		Error *struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
		Delta struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Thinking string `json:"thinking"`
			Citation any    `json:"citation"`
		} `json:"delta"`
		ContentBlock struct {
			Type    string `json:"type"`
			Name    string `json:"name"`
			Content any    `json:"content"`
		} `json:"content_block"`
		Message struct {
			Usage struct {
				InputTokens   int `json:"input_tokens"`
				OutputTokens  int `json:"output_tokens"`
				OutputDetails struct {
					ThinkingTokens int `json:"thinking_tokens"`
				} `json:"output_tokens_details"`
			} `json:"usage"`
		} `json:"message"`
		Usage struct {
			InputTokens   int `json:"input_tokens"`
			OutputTokens  int `json:"output_tokens"`
			OutputDetails struct {
				ThinkingTokens int `json:"thinking_tokens"`
			} `json:"output_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(data), &frame); err != nil {
		return normalizedChatFrame{}
	}
	if frame.Type == "error" || frame.Error != nil {
		if frame.Error == nil {
			return normalizedChatFrame{Err: fmt.Errorf("anthropic stream error")}
		}
		return normalizedChatFrame{Err: fmt.Errorf("anthropic stream error")}
	}
	out := normalizedChatFrame{
		TokensInput:     max(frame.Message.Usage.InputTokens, frame.Usage.InputTokens),
		TokensOutput:    max(frame.Message.Usage.OutputTokens, frame.Usage.OutputTokens),
		TokensReasoning: max(frame.Message.Usage.OutputDetails.ThinkingTokens, frame.Usage.OutputDetails.ThinkingTokens),
		Done:            frame.Type == "message_stop",
	}
	switch frame.Delta.Type {
	case "text_delta":
		out.Text = frame.Delta.Text
	case "thinking_delta":
		out.Reasoning = frame.Delta.Thinking
	case "citations_delta":
		out.Citations = collectChatCitations(frame.Delta.Citation)
	}
	if frame.Type == "content_block_start" && frame.ContentBlock.Type == "server_tool_use" && frame.ContentBlock.Name == "web_search" {
		out.SearchStatus = "searching"
	}
	if frame.Type == "content_block_start" && frame.ContentBlock.Type == "web_search_tool_result" {
		out.SearchStatus = "completed"
		out.Citations = append(out.Citations, collectChatCitations(frame.ContentBlock.Content)...)
	}
	return out
}

func parseGeminiStreamFrame(data string) normalizedChatFrame {
	if upstreamErr := parseChatUpstreamError(0, []byte(data)); upstreamErr != nil {
		return normalizedChatFrame{Err: upstreamErr}
	}
	var frame struct {
		Error *struct {
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text    string `json:"text"`
					Thought bool   `json:"thought"`
				} `json:"parts"`
			} `json:"content"`
			FinishReason      string `json:"finishReason"`
			GroundingMetadata struct {
				GroundingChunks []struct {
					Web struct {
						URI   string `json:"uri"`
						Title string `json:"title"`
					} `json:"web"`
				} `json:"groundingChunks"`
			} `json:"groundingMetadata"`
		} `json:"candidates"`
		Usage struct {
			PromptTokens    int `json:"promptTokenCount"`
			CandidateTokens int `json:"candidatesTokenCount"`
			ThoughtsTokens  int `json:"thoughtsTokenCount"`
		} `json:"usageMetadata"`
	}
	if err := json.Unmarshal([]byte(data), &frame); err != nil {
		return normalizedChatFrame{}
	}
	if frame.Error != nil {
		return normalizedChatFrame{Err: fmt.Errorf("gemini stream error")}
	}
	out := normalizedChatFrame{
		TokensInput:     frame.Usage.PromptTokens,
		TokensOutput:    frame.Usage.CandidateTokens + frame.Usage.ThoughtsTokens,
		TokensReasoning: frame.Usage.ThoughtsTokens,
	}
	if len(frame.Candidates) > 0 {
		out.Done = frame.Candidates[0].FinishReason != ""
		for _, part := range frame.Candidates[0].Content.Parts {
			if part.Thought {
				out.Reasoning += part.Text
			} else {
				out.Text += part.Text
			}
		}
		for _, chunk := range frame.Candidates[0].GroundingMetadata.GroundingChunks {
			if citation, ok := safeChatCitation(chunk.Web.URI, chunk.Web.Title); ok {
				out.Citations = append(out.Citations, citation)
			}
		}
		if len(out.Citations) > 0 {
			out.SearchStatus = "completed"
		}
	}
	return out
}

func collectChatCitations(value any) []biz.ChatCitation {
	seen := map[string]struct{}{}
	out := make([]biz.ChatCitation, 0)
	var walk func(any)
	walk = func(current any) {
		switch typed := current.(type) {
		case map[string]any:
			rawURL, _ := typed["url"].(string)
			if rawURL == "" {
				rawURL, _ = typed["uri"].(string)
			}
			if rawURL == "" {
				rawURL, _ = typed["link"].(string)
			}
			title, _ := typed["title"].(string)
			if citation, ok := safeChatCitation(rawURL, title); ok {
				if _, exists := seen[citation.URL]; !exists {
					seen[citation.URL] = struct{}{}
					out = append(out, citation)
				}
			}
			for _, child := range typed {
				walk(child)
			}
		case []any:
			for _, child := range typed {
				walk(child)
			}
		}
	}
	walk(value)
	return out
}

func safeChatCitation(rawURL, title string) (biz.ChatCitation, bool) {
	rawURL = strings.TrimSpace(rawURL)
	if len(rawURL) > 2048 {
		return biz.ChatCitation{}, false
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return biz.ChatCitation{}, false
	}
	titleRunes := []rune(strings.TrimSpace(title))
	if len(titleRunes) > 256 {
		titleRunes = titleRunes[:256]
	}
	return biz.ChatCitation{URL: parsed.String(), Title: string(titleRunes)}, true
}

// chatSupplyRequestProtocol maps a relay wire protocol to the supply request
// protocol stored on offers and used by gateway reservations.
func chatSupplyRequestProtocol(protocol chatWireProtocol) string {
	switch protocol {
	case chatProtocolResponses:
		return "openai_responses"
	case chatProtocolAnthropic:
		return "anthropic_messages"
	case chatProtocolGemini:
		return "gemini_generate_content"
	default:
		return "openai_chat_completions"
	}
}

func chatWireProtocolFromSupply(protocol string) chatWireProtocol {
	switch strings.TrimSpace(protocol) {
	case "openai_responses":
		return chatProtocolResponses
	case "anthropic_messages", "anthropic":
		return chatProtocolAnthropic
	case "gemini_generate_content", "gemini":
		return chatProtocolGemini
	default:
		return chatProtocolOpenAI
	}
}

// retargetChatUpstreamRequest rewrites the wire model name to the selected
// offer's upstream model: inside the JSON body for OpenAI and Anthropic
// protocols, and inside the URL path for Gemini.
func retargetChatUpstreamRequest(req *chatUpstreamRequest, upstreamModel string) (*chatUpstreamRequest, error) {
	upstreamModel = strings.TrimSpace(upstreamModel)
	if upstreamModel == "" {
		return nil, errors.New("chat supply target has no upstream model")
	}
	out := *req
	if req.Protocol == chatProtocolGemini {
		const prefix = "/v1beta/models/"
		rest, ok := strings.CutPrefix(req.Path, prefix)
		if !ok {
			return nil, fmt.Errorf("gemini upstream path %q is invalid", req.Path)
		}
		index := strings.Index(rest, ":")
		if index < 0 {
			return nil, fmt.Errorf("gemini upstream path %q is invalid", req.Path)
		}
		out.Path = prefix + url.PathEscape(upstreamModel) + rest[index:]
		return &out, nil
	}
	var body map[string]any
	if err := json.Unmarshal(req.Body, &body); err != nil {
		return nil, fmt.Errorf("chat upstream request body is invalid: %w", err)
	}
	body["model"] = upstreamModel
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("chat upstream request body is invalid: %w", err)
	}
	out.Body = raw
	return &out, nil
}

// joinChatProviderURL targets a provider base URL with a request path,
// mirroring the gateway's base-URL rewrite: the base URL may carry a path
// prefix and the request path keeps its own query string. The escaped request
// path is concatenated verbatim so already-escaped segments (for example a
// Gemini model name) are never double-encoded.
func joinChatProviderURL(baseURL, path string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("provider base url is invalid")
	}
	base := strings.TrimRight(parsed.String(), "/")
	reqPath, reqQuery, _ := strings.Cut(path, "?")
	joined := base + "/" + strings.TrimLeft(reqPath, "/")
	if reqQuery != "" {
		joined += "?" + reqQuery
	}
	return joined, nil
}

// chatProviderAuthHeader returns the provider credential header for the
// protocol family, mirroring the gateway's provider auth rewrite. Gemini
// authenticates with a query parameter instead, so it returns empty strings.
func chatProviderAuthHeader(protocol chatWireProtocol, apiKey string) (string, string) {
	key := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(apiKey), "Bearer "))
	if key == "" {
		return "", ""
	}
	if protocol == chatProtocolAnthropic {
		return "x-api-key", key
	}
	if protocol == chatProtocolGemini {
		return "", ""
	}
	return "Authorization", "Bearer " + key
}

// withGeminiAPIKey appends the key query parameter Gemini providers expect,
// preserving the request's existing query (for example alt=sse).
func withGeminiAPIKey(rawURL, apiKey string) (string, error) {
	key := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(apiKey), "Bearer "))
	if key == "" {
		return "", errors.New("provider api key is empty")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", errors.New("provider request url is invalid")
	}
	query := parsed.Query()
	query.Set("key", key)
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}
