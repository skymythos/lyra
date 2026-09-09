package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequestMetadataFilterUsesIncomingRequestIDAsTraceID(t *testing.T) {
	var gotTraceID string
	handler := RequestMetadataFilter()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotTraceID = TraceIDFromContext(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/api/v1/orgs", nil)
	req.Header.Set("X-Request-Id", "trace-from-request-id")
	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, req)

	if gotTraceID != "trace-from-request-id" {
		t.Fatalf("TraceIDFromContext = %q", gotTraceID)
	}
	if got := recorder.Header().Get("X-Trace-Id"); got != "trace-from-request-id" {
		t.Fatalf("response X-Trace-Id = %q", got)
	}
}

func TestRequestMetadataFilterKeepsRequestIDIndependentFromTraceparent(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.Header.Set("X-Request-ID", "request-123")
	request.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	recorder := httptest.NewRecorder()
	RequestMetadataFilter()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := RequestIDFromContext(r.Context()); got != "request-123" {
			t.Fatalf("request id = %q", got)
		}
		if got := TraceIDFromContext(r.Context()); got != "4bf92f3577b34da6a3ce929d0e0e4736" {
			t.Fatalf("trace id = %q", got)
		}
	})).ServeHTTP(recorder, request)
	if got := recorder.Header().Get("X-Request-Id"); got != "request-123" {
		t.Fatalf("response request id = %q", got)
	}
}

func TestRequestMetadataFilterCapturesStripeRequestID(t *testing.T) {
	var gotStripeReqID string
	handler := RequestMetadataFilter()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotStripeReqID = StripeRequestIDFromContext(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/payment/webhooks/stripe", nil)
	req.Header.Set("Stripe-Signature", "t=123,v1=abc")
	req.Header.Set("Request-Id", "req_stripe_123")
	recorder := httptest.NewRecorder()

	handler.ServeHTTP(recorder, req)

	if gotStripeReqID != "req_stripe_123" {
		t.Fatalf("StripeRequestIDFromContext = %q", gotStripeReqID)
	}
}

func TestRequestMetadataFilterCapturesCanonicalClientIP(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/chat/message/send", nil)
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("X-Real-IP", "203.0.113.18")

	handler := RequestMetadataFilter()(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if got := ClientIPFromContext(r.Context()); got != "203.0.113.18" {
			t.Fatalf("client IP = %q", got)
		}
	}))
	handler.ServeHTTP(httptest.NewRecorder(), req)
}

func TestRequestMetadataFilterStripsTrustedProxyChainFromRight(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/account/login_devices/list", nil)
	req.RemoteAddr = "10.42.0.18:43210"
	req.Header.Set("X-Forwarded-For", "198.51.100.77, 203.0.113.18, 10.0.0.9")

	handler := RequestMetadataFilterWithTrustedProxies("10.42.0.0/16,10.0.0.0/24")(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if got := ClientIPFromContext(r.Context()); got != "203.0.113.18" {
			t.Fatalf("client IP = %q", got)
		}
	}))
	handler.ServeHTTP(httptest.NewRecorder(), req)
}

func TestRequestMetadataFilterIgnoresForwardedHeadersFromUntrustedPeer(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/account/login_devices/list", nil)
	req.RemoteAddr = "203.0.113.50:43210"
	req.Header.Set("X-Forwarded-For", "198.51.100.77")
	req.Header.Set("X-Real-IP", "198.51.100.88")

	handler := RequestMetadataFilterWithTrustedProxies("10.0.0.0/8")(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if got := ClientIPFromContext(r.Context()); got != "203.0.113.50" {
			t.Fatalf("client IP = %q", got)
		}
	}))
	handler.ServeHTTP(httptest.NewRecorder(), req)
}
