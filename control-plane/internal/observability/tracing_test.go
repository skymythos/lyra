package observability

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/baggage"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// These tests remain sequential because Init changes process-wide OTel state.
func preserveTracingGlobals(t *testing.T) {
	t.Helper()
	provider := otel.GetTracerProvider()
	propagator := otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(provider)
		otel.SetTextMapPropagator(propagator)
	})
}

func TestInitWithoutEndpointPreservesProviderAndPropagatesContext(t *testing.T) {
	preserveTracingGlobals(t)
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	provider := sdktrace.NewTracerProvider()
	defer provider.Shutdown(context.Background())
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())

	shutdown, err := Init(context.Background(), "test-disabled")
	if err != nil {
		t.Fatal(err)
	}
	if got := otel.GetTracerProvider(); got != provider {
		t.Fatal("disabled exporter replaced the existing tracer provider")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("disabled exporter shutdown: %v", err)
	}

	input := propagation.MapCarrier{
		"traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"baggage":     "tenant=test-workspace",
	}
	ctx := otel.GetTextMapPropagator().Extract(context.Background(), input)
	span := trace.SpanContextFromContext(ctx)
	if !span.IsValid() || !span.IsRemote() || !span.IsSampled() {
		t.Fatalf("extracted span context = %v", span)
	}
	if got := baggage.FromContext(ctx).Member("tenant").Value(); got != "test-workspace" {
		t.Fatalf("extracted baggage = %q", got)
	}
	output := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, output)
	for key, expected := range input {
		if got := output.Get(key); got != expected {
			t.Fatalf("propagated %s = %q, want %q", key, got, expected)
		}
	}
}

func TestInitExportsSpanOverHTTPAndFlushesOnShutdown(t *testing.T) {
	for _, tc := range []struct {
		name         string
		endpointPath string
		requestPath  string
	}{
		{"default_path", "", "/v1/traces"},
		{"explicit_default", "/v1/traces", "/v1/traces"},
		{"custom_path", "/collector/traces", "/collector/traces"},
		{"explicit_root", "/", "/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testTraceHTTPExport(t, tc.endpointPath, tc.requestPath)
		})
	}
}

func testTraceHTTPExport(t *testing.T, endpointPath, requestPath string) {
	t.Helper()
	preserveTracingGlobals(t)
	type exportRequest struct {
		method      string
		path        string
		contentType string
		body        []byte
		err         error
	}
	requests := make(chan exportRequest, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		select {
		case requests <- exportRequest{r.Method, r.URL.Path, r.Header.Get("Content-Type"), body, err}:
		default:
			t.Error("collector received an unexpected duplicate export")
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", server.URL+endpointPath)
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_COMPRESSION", "none")
	t.Setenv("OTEL_EXPORTER_OTLP_COMPRESSION", "none")

	shutdown, err := Init(context.Background(), "test-control-plane")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := shutdown(ctx); err != nil {
			t.Errorf("cleanup exporter shutdown: %v", err)
		}
	})
	_, span := otel.Tracer("test-tracer").Start(context.Background(), "test-exported-span")
	span.End()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := shutdown(ctx); err != nil {
		t.Fatalf("exporter shutdown: %v", err)
	}

	select {
	case request := <-requests:
		if request.err != nil {
			t.Fatal(request.err)
		}
		if request.method != http.MethodPost || request.path != requestPath || request.contentType != "application/x-protobuf" {
			t.Fatalf("export request = %#v", request)
		}
		for _, value := range []string{"test-control-plane", "test-exported-span", "test-tracer"} {
			if !bytes.Contains(request.body, []byte(value)) {
				t.Fatalf("OTLP body does not contain %q", value)
			}
		}
	default:
		t.Fatal("shutdown returned before the local collector received the span")
	}
}
