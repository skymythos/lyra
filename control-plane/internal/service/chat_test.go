package service

import (
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

func TestChatStreamTimingCapturesFirstTokenAndCompletion(t *testing.T) {
	startedAt := time.Date(2026, time.August, 7, 8, 0, 0, 0, time.UTC)
	timing := newChatStreamTiming(startedAt)

	firstTokenAt := startedAt.Add(1250 * time.Millisecond)
	first, recorded := timing.markFirstToken(firstTokenAt)
	if !recorded {
		t.Fatal("first token was not recorded")
	}
	if first.FirstTokenAt != "2026-08-07T08:00:01.25Z" ||
		first.FirstTokenLatencyMs == nil || *first.FirstTokenLatencyMs != 1250 {
		t.Fatalf("first token timing = %#v", first)
	}

	if duplicate, recorded := timing.markFirstToken(startedAt.Add(2 * time.Second)); recorded {
		t.Fatalf("duplicate first token was recorded: %#v", duplicate)
	}

	completed := timing.complete(startedAt.Add(4500 * time.Millisecond))
	if completed.FirstTokenAt != first.FirstTokenAt ||
		completed.FirstTokenLatencyMs == nil || *completed.FirstTokenLatencyMs != 1250 ||
		completed.CompletedAt != "2026-08-07T08:00:04.5Z" ||
		completed.TotalLatencyMs == nil || *completed.TotalLatencyMs != 4500 {
		t.Fatalf("completed timing = %#v", completed)
	}
}

func TestChatStreamTimingCompletesWithoutFirstToken(t *testing.T) {
	startedAt := time.Date(2026, time.August, 7, 8, 0, 0, 0, time.UTC)
	completed := newChatStreamTiming(startedAt).complete(startedAt.Add(-time.Second))

	if completed.FirstTokenAt != "" || completed.FirstTokenLatencyMs != nil {
		t.Fatalf("unexpected first token timing: %#v", completed)
	}
	if completed.CompletedAt != "2026-08-07T07:59:59Z" ||
		completed.TotalLatencyMs == nil || *completed.TotalLatencyMs != 0 {
		t.Fatalf("completed timing = %#v", completed)
	}
}

func TestChatErrorEventIncludesRequestID(t *testing.T) {
	payload := chatErrorEventPayload(
		apierr.New(apierr.UpstreamError, "upstream stream failed"),
		&biz.SendUsage{RequestID: "req-interrupted-123"},
	)
	if payload["request_id"] != "req-interrupted-123" {
		t.Fatalf("request_id = %v, want req-interrupted-123", payload["request_id"])
	}
}

func TestChatErrorEventUsesSafeUpstreamCodeAndMessage(t *testing.T) {
	payload := chatErrorEventPayload(
		apierr.New(apierr.ValidationFailed, "model not allowed for this api key: gpt-5.5").
			WithDetails(map[string]any{"upstream_code": "model_not_allowed"}),
		&biz.SendUsage{RequestID: "req-model-not-allowed"},
	)
	if payload["code"] != "VALIDATION_FAILED" {
		t.Fatalf("code = %v, want VALIDATION_FAILED", payload["code"])
	}
	if payload["reason_code"] != "model_not_allowed" {
		t.Fatalf("reason_code = %v, want model_not_allowed", payload["reason_code"])
	}
	if payload["message"] != "model not allowed for this api key: gpt-5.5" {
		t.Fatalf("message = %v", payload["message"])
	}
	if payload["request_id"] != "req-model-not-allowed" {
		t.Fatalf("request_id = %v", payload["request_id"])
	}
	if _, ok := payload["dimension"]; ok {
		t.Fatalf("validation payload must not include dimension: %#v", payload)
	}
}

func TestChatErrorEventIncludesUpstreamStatus(t *testing.T) {
	payload := chatErrorEventPayload(
		apierr.New(apierr.UpstreamError, "invalid api key").
			WithDetails(map[string]any{"upstream_code": "invalid_api_key", "upstream_status": 401}),
		&biz.SendUsage{RequestID: "req-401"},
	)
	if payload["code"] != "UPSTREAM_ERROR" ||
		payload["message"] != "invalid api key" ||
		payload["reason_code"] != "invalid_api_key" ||
		payload["upstream_status"] != 401 ||
		payload["request_id"] != "req-401" {
		t.Fatalf("payload = %#v", payload)
	}
}

func TestChatErrorEventUsesStableProviderRateLimitCode(t *testing.T) {
	payload := chatErrorEventPayload(
		apierr.New(apierr.RateLimited, "rate limit exceeded").
			WithDetails(map[string]any{
				"upstream_code": "rate_limit_exceeded",
			}),
		&biz.SendUsage{RequestID: "req-rate-limit"},
	)
	if payload["code"] != "RATE_LIMITED" ||
		payload["reason_code"] != "rate_limit_exceeded" {
		t.Fatalf("payload = %#v", payload)
	}
}

func TestChatErrorEventUsesStableInsufficientBalanceCode(t *testing.T) {
	payload := chatErrorEventPayload(
		apierr.New(apierr.InsufficientBalance, "insufficient balance").
			WithDetails(map[string]any{"upstream_code": "insufficient_balance"}),
		&biz.SendUsage{RequestID: "req-insufficient-balance"},
	)
	if payload["code"] != "INSUFFICIENT_BALANCE" ||
		payload["reason_code"] != "insufficient_balance" ||
		payload["request_id"] != "req-insufficient-balance" {
		t.Fatalf("payload = %#v", payload)
	}
}

func TestDecodeChatProviderID(t *testing.T) {
	if got, err := decodeChatProviderID(""); err != nil || got != 0 {
		t.Fatalf("decodeChatProviderID(\"\") = %d, %v; want 0, nil", got, err)
	}
	if got, err := decodeChatProviderID("91"); err != nil || got != 91 {
		t.Fatalf("decodeChatProviderID(\"91\") = %d, %v; want 91, nil", got, err)
	}
	if _, err := decodeChatProviderID("usr_1"); err == nil || apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("decodeChatProviderID(\"usr_1\") error = %v, want validation_failed", err)
	}
}

func TestDecodeChatAPIKeySelector(t *testing.T) {
	for _, value := range []string{"", " ", "default"} {
		selected, err := decodeChatAPIKeySelector(value)
		if err != nil || selected != nil {
			t.Fatalf("decodeChatAPIKeySelector(%q) = %v, %v; want nil, nil", value, selected, err)
		}
	}

	const keyID int64 = 42
	selected, err := decodeChatAPIKeySelector(idcodec.Encode(idcodec.PrefixAPIKey, keyID))
	if err != nil || selected == nil || *selected != keyID {
		t.Fatalf("explicit selector = %v, %v; want %d, nil", selected, err, keyID)
	}

	for _, value := range []string{"42", "sk-apg-secret"} {
		if _, err := decodeChatAPIKeySelector(value); err == nil || apierr.From(err).Code != apierr.ValidationFailed {
			t.Fatalf("decodeChatAPIKeySelector(%q) error = %v, want validation_failed", value, err)
		}
	}
}
