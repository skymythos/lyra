package data

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// chatRelay implements biz.ChatRelay by calling the configured supply provider
// directly (OpenAI/Anthropic/Gemini streaming endpoints) with the provider's
// own upstream credential. Console chat is an unmetered playground: no member
// API key, budget reservation, or usage settlement is involved, and the
// gateway base URL is not consulted. When no eligible provider offer exists
// the stream fails with ModelNotAvailable; infrastructure failures surface as
// a generic UpstreamError. Provider HTTP errors return a sanitized copy of the
// upstream error message so the playground can show what the supplier returned.
type chatRelay struct {
	catalog                 biz.CatalogRepo
	supply                  biz.ChatSupplySelector
	lyra                    biz.LyraRepo
	runtime                 *live.Live
	http                    *http.Client
	streamFirstEventTimeout time.Duration
	streamIdleTimeout       time.Duration
	maxStreamDuration       time.Duration
	log                     *log.Helper
}

type ChatGatewayConfig struct {
	Lyra    biz.LyraRepo
	Runtime *live.Live
}

type chatGatewayTarget struct {
	baseURL string
	secret  string
}

const chatUpstreamMaxAttempts = 3

const (
	maxChatUpstreamErrorCodeBytes    = 64
	maxChatUpstreamErrorBodyBytes    = 4 << 10
	maxChatUpstreamErrorMessageBytes = 512
)

var chatUpstreamSecretPattern = regexp.MustCompile(
	`(?i)(authorization\s*:|bearer\s+\S+|x-api-key\s*[:=]|(?:api[\s_-]*key|access[\s_-]*token|secret|token|password|credential)["']?\s*[:=]\s*["']?\S+|[?&](?:key|api_key|access_token)=|\bAIza[a-z0-9_-]{16,}|\bsk-[a-z0-9_-]{8,}|\beyj[a-z0-9_-]{16,})`,
)

var chatUpstreamInternalDetailPattern = regexp.MustCompile(
	`(?i)(postgres(?:ql)?://|redis://|mysql://|mongodb(?:\+srv)?://|amqps?://|/users/|/home/|/var/|[a-z]:\\|panic:|goroutine\s+\d+|\bselect\s+.+\s+from\b|\binsert\s+into\b|\bupdate\s+.+\s+set\b|\b(?:127\.0\.0\.1|10\.\d+\.\d+\.\d+|192\.168\.\d+\.\d+|172\.(?:1[6-9]|2\d|3[01])\.\d+\.\d+)\b)`,
)

const (
	defaultChatResponseHeaderTimeout   = 60 * time.Second
	defaultChatStreamFirstEventTimeout = 60 * time.Second
	defaultChatStreamIdleTimeout       = 10 * time.Minute
	defaultChatMaxStreamDuration       = 15 * time.Minute
)

var (
	errChatStreamFirstEventTimeout = errors.New("chat stream first event timeout")
	errChatStreamIdleTimeout       = errors.New("chat stream idle timeout")
	errChatMaxDuration             = errors.New("chat stream maximum duration exceeded")
	errChatEmptyResponse           = errors.New("chat stream completed without final content")
)

// NewChatRelay builds the chat relay adapter. The GatewayInternal timeout keys
// double as the upstream HTTP tunables for provider-direct calls.
func NewChatRelay(dataConf *conf.Data, catalog biz.CatalogRepo, supply biz.ChatSupplySelector, logger log.Logger, gateway ...ChatGatewayConfig) biz.ChatRelay {
	responseHeaderTimeout := defaultChatResponseHeaderTimeout
	streamFirstEventTimeout := defaultChatStreamFirstEventTimeout
	streamIdleTimeout := defaultChatStreamIdleTimeout
	maxStreamDuration := defaultChatMaxStreamDuration
	if dataConf != nil && dataConf.GatewayInternal != nil {
		responseHeaderTimeout = parseChatDuration(dataConf.GatewayInternal.ResponseHeaderTimeout, responseHeaderTimeout)
		streamFirstEventTimeout = parseChatDuration(dataConf.GatewayInternal.StreamFirstEventTimeout, streamFirstEventTimeout)
		streamIdleTimeout = parseChatDuration(dataConf.GatewayInternal.StreamIdleTimeout, streamIdleTimeout)
		maxStreamDuration = parseChatDuration(dataConf.GatewayInternal.MaxStreamDuration, maxStreamDuration)
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.ResponseHeaderTimeout = responseHeaderTimeout
	relay := &chatRelay{
		catalog:                 catalog,
		supply:                  supply,
		http:                    &http.Client{Transport: otelhttp.NewTransport(transport)},
		streamFirstEventTimeout: streamFirstEventTimeout,
		streamIdleTimeout:       streamIdleTimeout,
		maxStreamDuration:       maxStreamDuration,
		log:                     log.NewHelper(logger),
	}
	if len(gateway) > 0 {
		relay.lyra, relay.runtime = gateway[0].Lyra, gateway[0].Runtime
	}
	return relay
}

func parseChatDuration(raw string, fallback time.Duration) time.Duration {
	value, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil || value < 0 {
		return fallback
	}
	return value
}

func (r *chatRelay) Stream(ctx context.Context, model string, history []*biz.Message, prompt, systemPrompt, reasoningEffort string, observer biz.ChatStreamObserver) (*biz.RelayResult, error) {
	return r.StreamMessage(ctx, model, history, &biz.Message{Role: "user", Content: prompt}, systemPrompt, reasoningEffort, observer)
}

func (r *chatRelay) StreamMessage(ctx context.Context, model string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string, observer biz.ChatStreamObserver) (*biz.RelayResult, error) {
	return r.StreamMessageWithOptions(ctx, model, history, prompt, systemPrompt, reasoningEffort, biz.ChatOptions{}, observer)
}

func (r *chatRelay) StreamMessageWithOptions(ctx context.Context, model string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string, options biz.ChatOptions, observer biz.ChatStreamObserver) (*biz.RelayResult, error) {
	// Chat requires the supply selector that resolves the provider target. A
	// missing selector means the service is misconfigured — log the specific
	// reason for operators and return a generic UpstreamError so no internal
	// detail leaks to the client.
	if r.supply == nil {
		r.log.Errorw("msg", "chat_relay_unavailable", "reason", "chat supply selector is not configured")
		return nil, apierr.New(apierr.UpstreamError, "chat service is temporarily unavailable").
			WithCause(errors.New("chat supply selector is not configured"))
	}
	if options.ProviderID > 0 {
		// Playground pin: skip the platform catalog and forward to this supplier.
		return r.streamUpstreamMessageWithOptions(ctx, nil, model, history, prompt, systemPrompt, reasoningEffort, options, observer)
	}
	var catalogModel *biz.CatalogModel
	if r.catalog != nil {
		var err error
		catalogModel, err = r.catalog.Get(ctx, model)
		if err != nil {
			return nil, apierr.New(apierr.UpstreamError, "chat service is temporarily unavailable").WithCause(err)
		}
		if catalogModel != nil &&
			(!strings.EqualFold(strings.TrimSpace(catalogModel.Status), "live") ||
				!biz.IsChatCapableModel(catalogModel)) {
			return nil, apierr.New(apierr.ValidationFailed, "model is not available")
		}
	}
	return r.streamUpstreamMessageWithOptions(ctx, catalogModel, model, history, prompt, systemPrompt, reasoningEffort, options, observer)
}

func (r *chatRelay) StreamGatewayMessageWithOptions(ctx context.Context, model string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string, options biz.ChatOptions, secret string, observer biz.ChatStreamObserver) (*biz.RelayResult, error) {
	if r.lyra == nil || r.runtime == nil {
		return nil, apierr.New(apierr.InternalError, "Lyra chat gateway is not configured")
	}
	definition, err := r.lyra.GetLyraModel(ctx, model)
	if err != nil {
		return nil, err
	}
	if definition == nil || !definition.Enabled || len(definition.APIProtocols) == 0 {
		return nil, apierr.New(apierr.ModelNotAvailable, "Lyra model is not available")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(r.runtime.Snapshot().GatewayInternalBaseURL), "/")
	if baseURL == "" {
		return nil, apierr.New(apierr.InternalError, "Lyra chat gateway URL is not configured")
	}
	modelInfo := &biz.CatalogModel{Slug: model, APIProtocols: definition.APIProtocols}
	return r.streamChatMessage(ctx, modelInfo, model, history, prompt, systemPrompt, reasoningEffort, options, observer, &chatGatewayTarget{baseURL: baseURL, secret: secret})
}

func (r *chatRelay) streamUpstream(ctx context.Context, catalogModel *biz.CatalogModel, model string, history []*biz.Message, prompt, systemPrompt, reasoningEffort string, observer biz.ChatStreamObserver) (*biz.RelayResult, error) {
	return r.streamUpstreamMessage(ctx, catalogModel, model, history, &biz.Message{Role: "user", Content: prompt}, systemPrompt, reasoningEffort, observer)
}

func (r *chatRelay) streamUpstreamMessage(ctx context.Context, catalogModel *biz.CatalogModel, model string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string, observer biz.ChatStreamObserver) (*biz.RelayResult, error) {
	return r.streamUpstreamMessageWithOptions(ctx, catalogModel, model, history, prompt, systemPrompt, reasoningEffort, biz.ChatOptions{}, observer)
}

func (r *chatRelay) streamUpstreamMessageWithOptions(ctx context.Context, catalogModel *biz.CatalogModel, model string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string, options biz.ChatOptions, observer biz.ChatStreamObserver) (*biz.RelayResult, error) {
	return r.streamChatMessage(ctx, catalogModel, model, history, prompt, systemPrompt, reasoningEffort, options, observer, nil)
}

func (r *chatRelay) streamChatMessage(ctx context.Context, catalogModel *biz.CatalogModel, model string, history []*biz.Message, prompt *biz.Message, systemPrompt, reasoningEffort string, options biz.ChatOptions, observer biz.ChatStreamObserver, gateway *chatGatewayTarget) (*biz.RelayResult, error) {
	correlationRequestID := middleware.RequestIDFromContext(ctx)
	if correlationRequestID == "" {
		correlationRequestID = uuid.NewString()
	}
	ctx, span := otel.Tracer("platform/chat").Start(ctx, "platform.chat.relay",
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(attribute.String("request.id", correlationRequestID), attribute.String("gen_ai.request.model", model)),
	)
	defer span.End()
	markTraceError := func(errorType string) {
		span.SetStatus(codes.Error, "")
		span.SetAttributes(attribute.String("error.type", errorType))
	}
	streamCtx := ctx
	cancelMaxDuration := func() {}
	if r.maxStreamDuration > 0 {
		streamCtx, cancelMaxDuration = context.WithTimeoutCause(ctx, r.maxStreamDuration, errChatMaxDuration)
	}
	defer cancelMaxDuration()
	requestCtx, cancelStream := context.WithCancelCause(streamCtx)
	defer cancelStream(nil)

	var upstreamRequests []*chatUpstreamRequest
	var pinnedTarget *biz.ChatSupplyTarget
	if options.ProviderID > 0 && gateway == nil {
		target, err := r.selectChatSupply(ctx, model, "", options.ProviderID)
		if err != nil {
			if apierr.From(err).Code != apierr.ModelNotAvailable {
				r.log.Errorw("msg", "chat_relay_supply_resolution_failed", "model", model, "provider_id", options.ProviderID, "err", err)
				markTraceError("supply_resolution_failed")
				return nil, apierr.New(apierr.UpstreamError, "chat service is temporarily unavailable").WithCause(err)
			}
			markTraceError("supply_resolution_failed")
			return nil, err
		}
		pinnedTarget = target
		req, err := buildChatUpstreamRequestForWire(
			chatWireProtocolFromSupply(target.Protocol),
			catalogModel, model, history, prompt, systemPrompt, reasoningEffort, options,
		)
		if err != nil {
			if errors.Is(err, errChatWebSearchNeedsOrchestration) {
				return nil, apierr.New(apierr.ValidationFailed, "web search is not available for this model provider").WithCause(err)
			}
			return nil, apierr.New(apierr.ValidationFailed, "model reasoning configuration is invalid").WithCause(err)
		}
		upstreamRequests = []*chatUpstreamRequest{req}
	} else {
		var err error
		upstreamRequests, err = buildChatUpstreamMessageRequestsWithOptions(catalogModel, model, history, prompt, systemPrompt, reasoningEffort, options)
		if err != nil {
			if errors.Is(err, errChatWebSearchNeedsOrchestration) {
				return nil, apierr.New(apierr.ValidationFailed, "web search is not available for this model provider").WithCause(err)
			}
			return nil, apierr.New(apierr.ValidationFailed, "model reasoning configuration is invalid").WithCause(err)
		}
	}
	var resp *http.Response
	var upstreamRequest *chatUpstreamRequest
	var supplyErr error
	var err error
	httpClient := r.http
	for requestIndex, candidate := range upstreamRequests {
		upstreamRequest = candidate
		target := pinnedTarget
		if target == nil && gateway == nil {
			resolved, err := r.chatSupplyTarget(ctx, model, candidate.Protocol, options.ProviderID)
			if err != nil {
				if apierr.From(err).Code == apierr.ModelNotAvailable && requestIndex+1 < len(upstreamRequests) {
					r.log.Warnw(
						"msg", "chat_relay_supply_protocol_unavailable",
						"model", model,
						"protocol", candidate.Protocol,
						"fallback_protocol", upstreamRequests[requestIndex+1].Protocol,
					)
					supplyErr = err
					resp = nil
					continue
				}
				markTraceError("supply_resolution_failed")
				return nil, err
			}
			target = resolved
		}
		var upstreamURL, authHeader, authValue string
		if gateway != nil {
			upstreamURL, err = joinChatProviderURL(gateway.baseURL, candidate.Path)
			authHeader, authValue = "Authorization", "Bearer "+gateway.secret
		} else {
			upstreamRequest, err = retargetChatUpstreamRequest(candidate, target.UpstreamModel)
			if err == nil {
				upstreamURL, authHeader, authValue, err = chatProviderEndpoint(target, upstreamRequest)
			}
		}
		if err != nil {
			markTraceError("request_build_failed")
			r.log.Errorw("msg", "chat_relay_request_build_failed", "request_id", correlationRequestID, "err", err)
			return nil, apierr.New(apierr.UpstreamError, "chat service is temporarily unavailable").WithCause(err)
		}
		for attempt := 1; attempt <= chatUpstreamMaxAttempts; attempt++ {
			req, err := http.NewRequestWithContext(requestCtx, http.MethodPost, upstreamURL, bytes.NewReader(upstreamRequest.Body))
			if err != nil {
				markTraceError("request_build_failed")
				r.log.Errorw("msg", "chat_relay_request_build_failed", "request_id", correlationRequestID, "err", err)
				return nil, apierr.New(apierr.UpstreamError, "chat service is temporarily unavailable").WithCause(err)
			}
			req.Header.Set("Content-Type", "application/json")
			if authHeader != "" {
				req.Header.Set(authHeader, authValue)
			}
			req.Header.Set("X-Request-ID", correlationRequestID)
			if upstreamRequest.Protocol == chatProtocolAnthropic {
				req.Header.Set("Anthropic-Version", chatAnthropicVersion)
			}
			resp, err = httpClient.Do(req)
			if err != nil {
				markTraceError("upstream_transport_error")
				r.log.Errorw(
					"msg", "chat_relay_upstream_request_failed",
					"request_id", correlationRequestID,
					"error_kind", chatTransportErrorKind(err),
					"model", model,
					"protocol", upstreamRequest.Protocol,
					"path", upstreamRequest.Path,
					"attempt", attempt,
					"max_attempts", chatUpstreamMaxAttempts,
					"err", err,
				)
				return nil, apierr.New(apierr.UpstreamError, "chat service is temporarily unavailable").WithCause(err)
			}
			if resp.StatusCode < http.StatusBadRequest {
				break
			}

			upstreamRequestID := chatRequestID(resp.Header)
			errorBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxChatUpstreamErrorBodyBytes+1))
			_ = resp.Body.Close()
			publicError := parseChatUpstreamError(resp.StatusCode, errorBody)
			if upstreamRequestID == "" {
				upstreamRequestID = parseChatUpstreamRequestID(errorBody)
			}
			requestID := upstreamRequestID
			if requestID == "" {
				requestID = correlationRequestID
			}
			markTraceError("upstream_http_error")
			logArgs := []any{
				"msg", "chat_relay_upstream_status",
				"error_kind", "upstream_http_error",
				"status_code", resp.StatusCode,
				"model", model,
				"protocol", upstreamRequest.Protocol,
				"path", upstreamRequest.Path,
				"attempt", attempt,
				"max_attempts", chatUpstreamMaxAttempts,
				"response_body_bytes", len(errorBody),
			}
			if len(errorBody) > maxChatUpstreamErrorBodyBytes {
				logArgs = append(logArgs, "response_body_truncated", true)
			}
			logArgs = append(logArgs, "request_id", requestID)
			if requestID != correlationRequestID {
				logArgs = append(logArgs, "correlation_request_id", correlationRequestID)
			}
			logDetails := parseChatUpstreamLogDetails(errorBody)
			if upstreamCode := chatUpstreamCode(publicError); upstreamCode != "" {
				logArgs = append(logArgs, "upstream_error_code", upstreamCode)
			} else if logDetails.Code != "" {
				logArgs = append(logArgs, "upstream_error_code", logDetails.Code)
			}
			if logDetails.Type != "" {
				logArgs = append(logArgs, "upstream_error_type", logDetails.Type)
			}
			if logDetails.Message != "" {
				logArgs = append(logArgs, "upstream_error_message", logDetails.Message)
			}
			r.log.Errorw(logArgs...)
			// A Gateway failure can follow an executed and billed invocation. Never
			// replay it without an idempotency contract.
			retryable := gateway == nil && isRetryableChatResponse(resp)
			if retryable && attempt == chatUpstreamMaxAttempts && requestIndex+1 < len(upstreamRequests) {
				r.log.Warnw(
					"msg", "chat_relay_protocol_fallback",
					"model", model,
					"status_code", resp.StatusCode,
					"from_protocol", upstreamRequest.Protocol,
					"to_protocol", upstreamRequests[requestIndex+1].Protocol,
				)
				resp = nil
				break
			}
			if !retryable || attempt == chatUpstreamMaxAttempts {
				cause := fmt.Errorf("upstream status %d", resp.StatusCode)
				if publicError != nil {
					return &biz.RelayResult{RequestID: requestID}, attachChatUpstreamStatus(publicError, resp.StatusCode).WithCause(cause)
				}
				return &biz.RelayResult{RequestID: requestID},
					playgroundChatUpstreamFallback(resp.StatusCode).WithCause(cause)
			}
			if err := waitForChatRetry(ctx, attempt); err != nil {
				return &biz.RelayResult{RequestID: requestID}, apierr.New(apierr.UpstreamError, "chat service is temporarily unavailable").WithCause(err)
			}
		}
		if resp != nil && resp.StatusCode < http.StatusBadRequest {
			break
		}
	}
	if resp == nil || upstreamRequest == nil {
		if supplyErr != nil {
			return nil, supplyErr
		}
		return nil, apierr.New(apierr.UpstreamError, "chat service is temporarily unavailable")
	}
	defer resp.Body.Close()
	requestID := chatRequestID(resp.Header)
	if requestID == "" {
		requestID = correlationRequestID
	} else if requestID != correlationRequestID {
		r.log.Warnw("msg", "chat_relay_request_id_mismatch", "request_id", requestID, "correlation_request_id", correlationRequestID)
	}
	if observer.OnMetadata != nil {
		observer.OnMetadata(biz.ChatStreamMetadata{RequestID: requestID, Model: model})
	}

	var full strings.Builder
	var reasoning strings.Builder
	var inTok, outTok, reasoningTok int
	completed := false
	idleWatchdog := newChatStreamIdleWatchdog(r.streamFirstEventTimeout, r.streamIdleTimeout, func(cause error) {
		cancelStream(cause)
	})
	defer idleWatchdog.Stop()
	reader := bufio.NewReader(resp.Body)
	for {
		line, err := reader.ReadString('\n')
		if line != "" {
			trimmed := strings.TrimSpace(line)
			switch {
			case trimmed == "":
			case strings.HasPrefix(trimmed, "event:"):
			case strings.HasPrefix(trimmed, "data:"):
				data := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
				idleWatchdog.Touch()
				if data == "[DONE]" && upstreamRequest.Protocol == chatProtocolOpenAI {
					completed = true
				} else {
					frame := parseChatStreamFrame(upstreamRequest.Protocol, data)
					if frame.Err != nil {
						if frame.ErrorRequestID != "" && (requestID == "" || requestID == correlationRequestID) {
							requestID = frame.ErrorRequestID
						}
						logArgs := []any{
							"msg", "chat_relay_upstream_stream_error",
							"error_kind", "upstream_stream_error",
							"request_id", requestID,
							"model", model,
							"protocol", upstreamRequest.Protocol,
							"path", upstreamRequest.Path,
							"err", frame.Err,
						}
						if upstreamCode := chatUpstreamCode(apierr.From(frame.Err)); upstreamCode != "" {
							logArgs = append(logArgs, "upstream_error_code", upstreamCode)
						}
						r.log.Errorw(logArgs...)
						result := interruptedChatRelayResult(&full, &reasoning, inTok, outTok, reasoningTok, requestID)
						switch apierr.From(frame.Err).Code {
						case apierr.ValidationFailed, apierr.RateLimited, apierr.LimitExceedsBudget, apierr.UpstreamError:
							return result, frame.Err
						}
						return result, apierr.New(apierr.UpstreamError, "chat service is temporarily unavailable").WithCause(frame.Err)
					}
					if frame.Text != "" {
						full.WriteString(frame.Text)
						if observer.OnDelta != nil {
							observer.OnDelta(frame.Text)
						}
					}
					if frame.Reasoning != "" {
						reasoning.WriteString(frame.Reasoning)
						if observer.OnReasoningDelta != nil {
							observer.OnReasoningDelta(frame.Reasoning)
						}
					}
					if frame.SearchStatus != "" && observer.OnSearchStatus != nil {
						observer.OnSearchStatus(frame.SearchStatus)
					}
					if observer.OnCitation != nil {
						for _, citation := range frame.Citations {
							observer.OnCitation(citation)
						}
					}
					if frame.TokensInput > 0 {
						inTok = frame.TokensInput
					}
					if frame.TokensOutput > 0 {
						outTok = frame.TokensOutput
					}
					if frame.TokensReasoning > 0 {
						reasoningTok = frame.TokensReasoning
					}
					completed = frame.Done
				}
			}
		}
		if completed {
			break
		}
		if err != nil {
			cause := err
			if contextCause := context.Cause(requestCtx); contextCause != nil {
				cause = contextCause
			} else if errors.Is(err, io.EOF) {
				cause = io.ErrUnexpectedEOF
			}
			r.log.Errorw(
				"msg", "chat_relay_stream_terminated",
				"error_kind", chatStreamErrorKind(cause),
				"request_id", requestID,
				"model", model,
				"protocol", upstreamRequest.Protocol,
				"path", upstreamRequest.Path,
				"err", cause,
			)
			markTraceError(chatStreamErrorKind(cause))
			return interruptedChatRelayResult(&full, &reasoning, inTok, outTok, reasoningTok, requestID),
				apierr.New(apierr.UpstreamError, "chat service is temporarily unavailable").WithCause(cause)
		}
	}
	if strings.TrimSpace(full.String()) == "" {
		r.log.Errorw(
			"msg", "chat_relay_empty_response",
			"error_kind", "empty_model_response",
			"request_id", requestID,
			"model", model,
			"protocol", upstreamRequest.Protocol,
			"path", upstreamRequest.Path,
			"reasoning_present", reasoning.Len() > 0,
			"err", errChatEmptyResponse,
		)
		markTraceError("empty_model_response")
		return interruptedChatRelayResult(&full, &reasoning, inTok, outTok, reasoningTok, requestID),
			apierr.New(apierr.UpstreamError, "chat service is temporarily unavailable").WithCause(errChatEmptyResponse)
	}
	r.log.Infow("msg", "chat_relay_completed", "request_id", requestID, "model", model, "protocol", upstreamRequest.Protocol)
	return &biz.RelayResult{
		Content: full.String(), ReasoningContent: reasoning.String(),
		TokensInput: inTok, TokensOutput: outTok, TokensReasoning: reasoningTok,
		RequestID: requestID,
	}, nil
}

// chatSupplyTarget resolves the direct provider target for one candidate
// protocol. ModelNotAvailable passes through unchanged so the caller can fall
// back to the next candidate protocol or surface the actionable error; any
// other failure is logged in detail and collapsed to a generic UpstreamError.
func (r *chatRelay) chatSupplyTarget(ctx context.Context, model string, protocol chatWireProtocol, providerID int64) (*biz.ChatSupplyTarget, error) {
	target, err := r.selectChatSupply(ctx, model, chatSupplyRequestProtocol(protocol), providerID)
	if err != nil {
		if apierr.From(err).Code == apierr.ModelNotAvailable {
			return nil, err
		}
		r.log.Errorw("msg", "chat_relay_supply_resolution_failed", "model", model, "protocol", protocol, "err", err)
		return nil, apierr.New(apierr.UpstreamError, "chat service is temporarily unavailable").WithCause(err)
	}
	return target, nil
}

func (r *chatRelay) selectChatSupply(ctx context.Context, model, protocol string, providerID int64) (*biz.ChatSupplyTarget, error) {
	if providerID > 0 {
		if pin, ok := r.supply.(biz.ChatSupplyPinSelector); ok {
			return pin.SelectChatSupplyForProvider(ctx, model, protocol, providerID)
		}
	}
	return r.supply.SelectChatSupply(ctx, model, protocol)
}

// chatProviderEndpoint builds the provider request URL and the credential
// header for the protocol family. Gemini authenticates with a key query
// parameter instead of a header.
func chatProviderEndpoint(target *biz.ChatSupplyTarget, req *chatUpstreamRequest) (string, string, string, error) {
	upstreamURL, err := joinChatProviderURL(target.BaseURL, req.Path)
	if err != nil {
		return "", "", "", err
	}
	if req.Protocol == chatProtocolGemini {
		upstreamURL, err = withGeminiAPIKey(upstreamURL, target.APIKey)
		if err != nil {
			return "", "", "", err
		}
		return upstreamURL, "", "", nil
	}
	header, value := chatProviderAuthHeader(req.Protocol, target.APIKey)
	if header == "" {
		return "", "", "", errors.New("provider api key is empty")
	}
	return upstreamURL, header, value, nil
}

type chatUpstreamLogDetails struct {
	Code    string
	Type    string
	Message string
}

func parseChatUpstreamLogDetails(body []byte) chatUpstreamLogDetails {
	if len(body) == 0 || len(body) > maxChatUpstreamErrorBodyBytes || !json.Valid(body) {
		return chatUpstreamLogDetails{}
	}
	var envelope chatUpstreamErrorEnvelope
	if json.Unmarshal(body, &envelope) != nil {
		return chatUpstreamLogDetails{}
	}
	fields := chatUpstreamErrorFields{
		Code: envelope.Code, Message: envelope.Message, Status: envelope.Status, Type: envelope.Type,
	}
	if len(envelope.Error) > 0 {
		var nested chatUpstreamErrorFields
		if json.Unmarshal(envelope.Error, &nested) == nil {
			fields = nested
		}
	}
	code, codePresent := chatUpstreamErrorCodeValue(fields.Code, fields.Type, fields.Status)
	if codePresent && code == "" {
		return chatUpstreamLogDetails{}
	}
	typ := sanitizeChatUpstreamCode(fields.Type)
	if typ == "" {
		typ = sanitizeChatUpstreamCode(fields.Status)
	}
	message := ""
	if safe := newChatUpstreamError(apierr.UpstreamError, code, fields.Message); safe != nil {
		message = safe.Message
	}
	return chatUpstreamLogDetails{Code: code, Type: typ, Message: message}
}

func chatTransportErrorKind(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "client_cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "upstream_timeout"
	default:
		return "transport_error"
	}
}

func chatStreamErrorKind(err error) string {
	switch {
	case errors.Is(err, errChatStreamFirstEventTimeout):
		return "first_event_timeout"
	case errors.Is(err, errChatStreamIdleTimeout):
		return "idle_timeout"
	case errors.Is(err, errChatMaxDuration):
		return "max_duration_exceeded"
	case errors.Is(err, context.Canceled):
		return "client_cancelled"
	case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return "unexpected_eof"
	default:
		return "stream_read_error"
	}
}

func interruptedChatRelayResult(full, reasoning *strings.Builder, inTok, outTok, reasoningTok int, requestID string) *biz.RelayResult {
	return &biz.RelayResult{
		Content: full.String(), ReasoningContent: reasoning.String(),
		TokensInput: inTok, TokensOutput: outTok, TokensReasoning: reasoningTok,
		RequestID: requestID,
	}
}

type chatStreamIdleWatchdog struct {
	touch chan struct{}
	stop  chan struct{}
	done  chan struct{}
}

func newChatStreamIdleWatchdog(firstEventTimeout, idleTimeout time.Duration, onTimeout func(error)) *chatStreamIdleWatchdog {
	watchdog := &chatStreamIdleWatchdog{
		touch: make(chan struct{}, 1),
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
	}
	if firstEventTimeout <= 0 && idleTimeout <= 0 {
		close(watchdog.done)
		return watchdog
	}
	if firstEventTimeout <= 0 {
		firstEventTimeout = idleTimeout
	}
	if idleTimeout <= 0 {
		idleTimeout = firstEventTimeout
	}
	go func() {
		defer close(watchdog.done)
		timer := time.NewTimer(firstEventTimeout)
		defer timer.Stop()
		firstEventSeen := false
		for {
			select {
			case <-timer.C:
				if firstEventSeen {
					onTimeout(errChatStreamIdleTimeout)
				} else {
					onTimeout(errChatStreamFirstEventTimeout)
				}
				return
			case <-watchdog.touch:
				firstEventSeen = true
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(idleTimeout)
			case <-watchdog.stop:
				return
			}
		}
	}()
	return watchdog
}

func (w *chatStreamIdleWatchdog) Touch() {
	if w == nil {
		return
	}
	select {
	case w.touch <- struct{}{}:
	default:
	}
}

func (w *chatStreamIdleWatchdog) Stop() {
	if w == nil {
		return
	}
	select {
	case <-w.done:
		return
	default:
	}
	close(w.stop)
	<-w.done
}

func chatRequestID(header http.Header) string {
	for _, name := range []string{"X-Request-Id", "Request-Id", "X-Goog-Request-Id"} {
		if value := sanitizeChatUpstreamRequestID(header.Get(name)); value != "" {
			return value
		}
	}
	return ""
}

type chatUpstreamErrorFields struct {
	Code    json.RawMessage `json:"code"`
	Message string          `json:"message"`
	Status  string          `json:"status"`
	Type    string          `json:"type"`
}

type chatUpstreamErrorEnvelope struct {
	Error   json.RawMessage `json:"error"`
	Code    json.RawMessage `json:"code"`
	Message string          `json:"message"`
	Status  string          `json:"status"`
	Type    string          `json:"type"`
}

func parseChatUpstreamError(status int, body []byte) *apierr.AppError {
	if (status != 0 && status < http.StatusBadRequest) ||
		len(body) > maxChatUpstreamErrorBodyBytes {
		return nil
	}
	var envelope chatUpstreamErrorEnvelope
	if len(body) == 0 || !json.Valid(body) || json.Unmarshal(body, &envelope) != nil {
		return nil
	}
	fields := chatUpstreamErrorFields{
		Code: envelope.Code, Message: envelope.Message, Status: envelope.Status, Type: envelope.Type,
	}
	knownEnvelope := len(envelope.Code) > 0 ||
		strings.TrimSpace(envelope.Type) != "" ||
		strings.TrimSpace(envelope.Status) != "" ||
		strings.TrimSpace(envelope.Message) != ""
	if len(envelope.Error) > 0 {
		var nested chatUpstreamErrorFields
		if json.Unmarshal(envelope.Error, &nested) == nil {
			fields = nested
			knownEnvelope = true
		}
	}
	if !knownEnvelope {
		return nil
	}
	code, codePresent := chatUpstreamErrorCodeValue(fields.Code, fields.Type, fields.Status)
	if codePresent && code == "" {
		return nil
	}
	platformCode, allowed := classifyPublicChatUpstreamError(status, code, fields.Message)
	if !allowed {
		return nil
	}
	appErr := newChatUpstreamError(platformCode, code, fields.Message)
	if appErr == nil {
		return nil
	}
	return appErr
}

func chatUpstreamErrorCodeValue(raw json.RawMessage, typ, status string) (string, bool) {
	numericCode := ""
	if len(raw) > 0 && string(raw) != "null" {
		var value string
		if json.Unmarshal(raw, &value) == nil {
			return sanitizeChatUpstreamCode(value), true
		}
		var number json.Number
		if json.Unmarshal(raw, &number) == nil {
			numericCode = sanitizeChatUpstreamCode(number.String())
		} else {
			return "", true
		}
	}
	for _, value := range []string{typ, status} {
		if strings.TrimSpace(value) != "" {
			return sanitizeChatUpstreamCode(value), true
		}
	}
	if numericCode != "" {
		return numericCode, true
	}
	return "", false
}

func sanitizeChatUpstreamCode(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > maxChatUpstreamErrorCodeBytes {
		return ""
	}
	for _, char := range value {
		if (char >= 'a' && char <= 'z') ||
			(char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') ||
			char == '_' || char == '-' || char == '.' || char == ':' {
			continue
		}
		return ""
	}
	return value
}

func newChatUpstreamError(platformCode apierr.Code, code, message string) *apierr.AppError {
	if strings.TrimSpace(code) != "" {
		code = sanitizeChatUpstreamCode(code)
		if code == "" {
			return nil
		}
	}
	message = strings.Join(strings.Fields(message), " ")
	if message == "" ||
		len(message) > maxChatUpstreamErrorMessageBytes ||
		!utf8.ValidString(message) ||
		strings.ContainsAny(message, "<>") ||
		chatUpstreamInternalDetailPattern.MatchString(message) ||
		(!isKnownSafeGatewayChatError(code, message) && chatUpstreamSecretPattern.MatchString(message)) {
		return nil
	}
	appErr := apierr.New(platformCode, message)
	if code != "" {
		appErr.WithDetails(map[string]any{"upstream_code": code})
	}
	return appErr
}

func classifyPublicChatUpstreamError(status int, code, message string) (apierr.Code, bool) {
	if isKnownSafeGatewayChatError(code, message) {
		switch code {
		case "model_not_allowed", "max_output_tokens_exceeded":
			if status == 0 || status == http.StatusBadRequest {
				return apierr.ValidationFailed, true
			}
		case "quota_exceeded", "day_limit_reached", "d7_limit_reached", "d30_limit_reached",
			"member_spend_limit_reached", "apikey_spend_limit_reached":
			if status == 0 || status == http.StatusPaymentRequired {
				return apierr.LimitExceedsBudget, true
			}
		case "insufficient_balance":
			if status == 0 || status == http.StatusPaymentRequired {
				return apierr.InsufficientBalance, true
			}
		}
	}
	switch code {
	case "invalid_request_error", "model_not_found", "context_length_exceeded", "INVALID_ARGUMENT":
		if status == 0 ||
			status == http.StatusBadRequest ||
			status == http.StatusNotFound ||
			status == http.StatusUnprocessableEntity {
			return apierr.ValidationFailed, true
		}
	case "RESOURCE_EXHAUSTED", "rate_limit_error", "rate_limit_exceeded":
		if status == 0 || status == http.StatusTooManyRequests {
			return apierr.RateLimited, true
		}
	}
	return apierr.UpstreamError, true
}

func isKnownSafeGatewayChatError(code, message string) bool {
	switch code {
	case "model_not_allowed":
		const prefix = "model not allowed for this api key: "
		model := strings.TrimPrefix(message, prefix)
		return model != message && model != "" && len(model) <= 255 && sanitizeChatUpstreamCode(model) == model
	case "max_output_tokens_exceeded":
		return message == "max_output_tokens exceeds policy limit"
	case "quota_exceeded":
		return message == "apikey quota exceeded" ||
			message == "API key quota is exhausted; review or increase the API key quota before retrying"
	case "day_limit_reached":
		return message == "daily spend limit reached" ||
			message == "API key daily spend limit reached; increase the limit or retry after it resets"
	case "d7_limit_reached":
		return message == "7-day spend limit reached" ||
			message == "API key rolling 7-day spend limit reached; increase the limit or retry after usage falls below it"
	case "d30_limit_reached":
		return message == "30-day spend limit reached" ||
			message == "API key rolling 30-day spend limit reached; increase the limit or retry after usage falls below it"
	case "insufficient_balance":
		return message == "insufficient balance" ||
			message == "Account balance is insufficient; add funds before retrying"
	case "member_spend_limit_reached":
		return message == "The member USD spending limit has been reached; ask an administrator or wait for the fixed period to reset"
	case "apikey_spend_limit_reached":
		return message == "The API key USD spending limit has been reached; ask an administrator or wait for the fixed period to reset"
	default:
		return false
	}
}

func chatUpstreamCode(err *apierr.AppError) string {
	if err == nil || err.Details == nil {
		return ""
	}
	code, _ := err.Details["upstream_code"].(string)
	return code
}

func attachChatUpstreamStatus(err *apierr.AppError, status int) *apierr.AppError {
	if err == nil || status <= 0 {
		return err
	}
	details := make(map[string]any, len(err.Details)+1)
	for key, value := range err.Details {
		details[key] = value
	}
	details["upstream_status"] = status
	return err.WithDetails(details)
}

func playgroundChatUpstreamFallback(status int) *apierr.AppError {
	return apierr.New(apierr.UpstreamError, fmt.Sprintf("upstream returned HTTP %d", status)).
		WithDetails(map[string]any{"upstream_status": status})
}

func parseChatUpstreamRequestID(body []byte) string {
	if len(body) == 0 || len(body) > maxChatUpstreamErrorBodyBytes || !json.Valid(body) {
		return ""
	}
	var envelope struct {
		RequestID string `json:"request_id"`
	}
	if json.Unmarshal(body, &envelope) != nil {
		return ""
	}
	return sanitizeChatUpstreamRequestID(envelope.RequestID)
}

func sanitizeChatUpstreamRequestID(value string) string {
	value = strings.TrimSpace(value)
	if value == "" ||
		len(value) > 200 ||
		chatUpstreamSecretPattern.MatchString(value) ||
		chatUpstreamInternalDetailPattern.MatchString(value) {
		return ""
	}
	for _, char := range value {
		if (char >= 'a' && char <= 'z') ||
			(char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') ||
			char == '_' || char == '-' || char == '.' || char == ':' {
			continue
		}
		return ""
	}
	return value
}

func isRetryableChatResponse(resp *http.Response) bool {
	if resp == nil {
		return false
	}
	if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout {
		return true
	}
	return false
}

func waitForChatRetry(ctx context.Context, attempt int) error {
	timer := time.NewTimer(time.Duration(attempt) * 200 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// parseOpenAIStreamFrame extracts the delta text and (optional) usage from an
// OpenAI SSE data frame.
func parseOpenAIStreamFrame(data string) (delta, reasoningDelta string, inTok, outTok, reasoningTok int, frameErr error) {
	if upstreamErr := parseChatUpstreamError(0, []byte(data)); upstreamErr != nil {
		return "", "", 0, 0, 0, upstreamErr
	}
	var errorEnvelope struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal([]byte(data), &errorEnvelope) == nil && len(errorEnvelope.Error) > 0 && string(errorEnvelope.Error) != "null" {
		return "", "", 0, 0, 0, fmt.Errorf("upstream stream error")
	}
	var frame struct {
		Choices []struct {
			Delta struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				Reasoning        string `json:"reasoning"`
				Thinking         string `json:"thinking"`
			} `json:"delta"`
		} `json:"choices"`
		Usage *struct {
			PromptTokens            int `json:"prompt_tokens"`
			CompletionTokens        int `json:"completion_tokens"`
			CompletionTokensDetails struct {
				ReasoningTokens int `json:"reasoning_tokens"`
			} `json:"completion_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal([]byte(data), &frame); err != nil {
		return "", "", 0, 0, 0, nil
	}
	if len(frame.Choices) > 0 {
		delta = frame.Choices[0].Delta.Content
		reasoningDelta = frame.Choices[0].Delta.ReasoningContent
		if reasoningDelta == "" {
			reasoningDelta = frame.Choices[0].Delta.Reasoning
		}
		if reasoningDelta == "" {
			reasoningDelta = frame.Choices[0].Delta.Thinking
		}
	}
	if frame.Usage != nil {
		inTok = frame.Usage.PromptTokens
		outTok = frame.Usage.CompletionTokens
		reasoningTok = frame.Usage.CompletionTokensDetails.ReasoningTokens
	}
	return delta, reasoningDelta, inTok, outTok, reasoningTok, nil
}
