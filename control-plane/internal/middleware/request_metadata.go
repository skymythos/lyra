package middleware

import (
	"context"
	"net/http"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/pkg/stripe"
	"github.com/google/uuid"
)

const (
	CtxTraceID         contextKey = "trace_id"
	CtxRequestID       contextKey = "request_id"
	CtxStripeRequestID contextKey = "stripe_request_id"
	CtxClientIP        contextKey = "client_ip"
)

func TraceIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(CtxTraceID).(string)
	return v
}

// RequestIDFromContext returns the business request correlation key. It is
// deliberately independent from the OpenTelemetry trace ID.
func RequestIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(CtxRequestID).(string)
	return v
}

func StripeRequestIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(CtxStripeRequestID).(string)
	return v
}

// ClientIPFromContext returns the canonical caller IP captured at the public
// HTTP boundary. The network deployment must ensure Platform is reachable only
// through the managed load balancer / Gateway before trusting XFF.
func ClientIPFromContext(ctx context.Context) string {
	v, _ := ctx.Value(CtxClientIP).(string)
	return v
}

func RequestMetadataFilter() func(http.Handler) http.Handler {
	return RequestMetadataFilterWithTrustedProxies("127.0.0.1/32,::1/128")
}

// RequestMetadataFilterWithTrustedProxies accepts forwarded client addresses
// only when the direct peer is an explicitly trusted proxy. Invalid CIDRs are
// ignored, which fails closed by trusting fewer peers.
func RequestMetadataFilterWithTrustedProxies(trustedProxyCIDRs string) func(http.Handler) http.Handler {
	trustedProxies := parseTrustedProxyCIDRs(trustedProxyCIDRs)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requestID := resolveRequestID(r)
			traceID := resolveTraceID(r)
			ctx := context.WithValue(r.Context(), CtxRequestID, requestID)
			ctx = context.WithValue(ctx, CtxTraceID, traceID)
			if ip := remoteIP(r, trustedProxies); ip != "" {
				ctx = context.WithValue(ctx, CtxClientIP, ip)
			}
			w.Header().Set("X-Trace-Id", traceID)
			w.Header().Set("X-Request-Id", requestID)

			if stripeReqID := resolveStripeRequestID(r); stripeReqID != "" {
				ctx = context.WithValue(ctx, CtxStripeRequestID, stripeReqID)
			}

			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func resolveRequestID(r *http.Request) string {
	for _, key := range []string{"X-Request-Id", "X-Request-ID"} {
		if value := strings.TrimSpace(r.Header.Get(key)); value != "" {
			return value
		}
	}
	return uuid.NewString()
}

func resolveTraceID(r *http.Request) string {
	for _, key := range []string{"X-Trace-Id", "X-Trace-ID"} {
		if value := strings.TrimSpace(r.Header.Get(key)); value != "" {
			return value
		}
	}
	if traceParent := strings.TrimSpace(r.Header.Get("traceparent")); traceParent != "" {
		if traceID := traceIDFromTraceParent(traceParent); traceID != "" {
			return traceID
		}
	}
	// Retain the legacy request-id fallback only when no real trace context was
	// supplied. New code must not infer an OTel trace ID from this value.
	for _, key := range []string{"X-Request-Id", "X-Request-ID"} {
		if value := strings.TrimSpace(r.Header.Get(key)); value != "" {
			return value
		}
	}
	return uuid.NewString()
}

func resolveStripeRequestID(r *http.Request) string {
	if !isStripeRequest(r) {
		return ""
	}
	for _, key := range []string{"Request-Id", "Request-ID", "Stripe-Request-Id", "Stripe-Request-ID"} {
		if value := strings.TrimSpace(r.Header.Get(key)); value != "" {
			return value
		}
	}
	return ""
}

func isStripeRequest(r *http.Request) bool {
	if strings.TrimSpace(r.Header.Get(stripe.HeaderWebhookSignature)) != "" {
		return true
	}
	return strings.Contains(r.URL.Path, "/webhooks/stripe")
}

func traceIDFromTraceParent(value string) string {
	parts := strings.Split(strings.TrimSpace(value), "-")
	if len(parts) != 4 {
		return ""
	}
	traceID := strings.TrimSpace(parts[1])
	if len(traceID) != 32 {
		return ""
	}
	return traceID
}
