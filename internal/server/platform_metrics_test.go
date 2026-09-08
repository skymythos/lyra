package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/observability"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

func TestPlatformMetricsExposeBillingCollectorsThroughInternalPullEndpoint(t *testing.T) {
	metrics := observability.NewPlatformMetrics()
	metrics.SetBillingConsumerEnabled(true)
	metrics.SetBillingConsumerConnected(true)
	metrics.ObserveBillingConnection("success")
	metrics.ObserveBillingDisconnect()
	metrics.ObserveBillingDelivery("success", 25*time.Millisecond)
	metrics.ObserveBillingProcessingResult("settled")
	metrics.ObserveBillingAcknowledgement("ack", "success")

	publicServer := transporthttp.NewServer()
	internalServer := transporthttp.NewServer()
	registerInternalMetricsRoute(internalServer, metrics)
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	internalServer.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", res.Code, res.Body.String())
	}
	if contentType := res.Header().Get("Content-Type"); !strings.Contains(contentType, "text/plain") {
		t.Fatalf("Content-Type=%q", contentType)
	}
	body := res.Body.String()
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_consumer_enabled 1`)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_consumer_connected 1`)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_connection_attempts_total{result="success"} 1`)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_disconnects_total 1`)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_messages_total{outcome="success"} 1`)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_processing_results_total{result="settled"} 1`)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_last_settled_timestamp_seconds `)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_acknowledgements_total{action="ack",result="success"} 1`)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_message_processing_duration_seconds_count{outcome="success"} 1`)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_consumer_last_success_timestamp_seconds `)

	post := httptest.NewRecorder()
	internalServer.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/metrics", nil))
	if post.Code == http.StatusOK {
		t.Fatalf("POST /metrics status=%d, endpoint must be GET-only", post.Code)
	}
	public := httptest.NewRecorder()
	publicServer.ServeHTTP(public, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if public.Code != http.StatusNotFound {
		t.Fatalf("public GET /metrics status=%d, want 404", public.Code)
	}
}

func TestPlatformMetricsRejectUnknownLabelValues(t *testing.T) {
	metrics := observability.NewPlatformMetrics()
	metrics.ObserveBillingConnection("broker.example")
	metrics.ObserveBillingDelivery("request-123", time.Millisecond)
	metrics.ObserveBillingProcessingResult("request-456")
	metrics.ObserveBillingAcknowledgement("password", "event-7")

	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	metrics.Handler().ServeHTTP(res, req)
	body := res.Body.String()
	for _, forbidden := range []string{"broker.example", "request-123", "password", "workspace-7"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("metrics leaked unbounded label %q", forbidden)
		}
	}
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_connection_attempts_total{result="failure"} 1`)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_messages_total{outcome="temporary_failure"} 1`)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_processing_results_total{result="temporary_failure"} 1`)
	assertMetricLine(t, body, `gateway_control_plane_billing_finalized_acknowledgements_total{action="nack_requeue",result="failure"} 1`)
}

func TestPlatformMetricsExposeBackgroundWorkerCollectors(t *testing.T) {
	metrics := observability.NewPlatformMetrics()
	metrics.SetWorkerMembership(2, false)
	metrics.ObserveWorkerMembershipRefresh("success")
	metrics.ObserveWorkerMembershipRefresh("failure")
	metrics.ObserveWorkerMembershipChange()
	metrics.ObserveWorkspaceWorkerRun(biz.WorkspaceWorkerRun{
		Worker: "usage_aggregator", Trigger: "membership_change", Outcome: "success",
		Scanned: 4, Owned: 2, Skipped: 2, Processed: 2, Produced: 3, Noop: 1, Duration: 25 * time.Millisecond,
	})

	res := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := res.Body.String()
	for _, want := range []string{
		`gateway_control_plane_background_workers_active_members 2`,
		`gateway_control_plane_background_workers_membership_fail_open 0`,
		`gateway_control_plane_background_workers_membership_refresh_total{result="success"} 1`,
		`gateway_control_plane_background_workers_membership_refresh_total{result="failure"} 1`,
		`gateway_control_plane_background_workers_membership_changes_total 1`,
		`gateway_control_plane_background_workers_runs_total{outcome="success",trigger="membership_change",worker="usage_aggregator"} 1`,
		`gateway_control_plane_background_workers_items_total{result="scanned",worker="usage_aggregator"} 4`,
		`gateway_control_plane_background_workers_items_total{result="owned",worker="usage_aggregator"} 2`,
		`gateway_control_plane_background_workers_items_total{result="skipped",worker="usage_aggregator"} 2`,
		`gateway_control_plane_background_workers_items_total{result="processed",worker="usage_aggregator"} 2`,
		`gateway_control_plane_background_workers_items_total{result="produced",worker="usage_aggregator"} 3`,
		`gateway_control_plane_background_workers_items_total{result="noop",worker="usage_aggregator"} 1`,
		`gateway_control_plane_background_workers_run_duration_seconds_count{worker="usage_aggregator"} 1`,
		`gateway_control_plane_background_workers_last_success_timestamp_seconds{worker="usage_aggregator"} `,
	} {
		assertMetricLine(t, body, want)
	}
}

func TestPlatformMetricsBoundBackgroundWorkerLabels(t *testing.T) {
	metrics := observability.NewPlatformMetrics()
	metrics.ObserveWorkerMembershipRefresh("redis.example")
	metrics.ObserveWorkspaceWorkerRun(biz.WorkspaceWorkerRun{
		Worker: "workspace-123", Trigger: "request-456", Outcome: "customer-789", Failed: 1,
	})

	res := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := res.Body.String()
	for _, forbidden := range []string{"redis.example", "workspace-123", "request-456", "customer-789"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("metrics leaked unbounded label %q", forbidden)
		}
	}
	assertMetricLine(t, body, `gateway_control_plane_background_workers_membership_refresh_total{result="failure"} 1`)
	assertMetricLine(t, body, `gateway_control_plane_background_workers_runs_total{outcome="failure",trigger="manual",worker="unknown"} 1`)
}

func TestPlatformMetricsInitializeNoopWorkerSeries(t *testing.T) {
	metrics := observability.NewPlatformMetrics()
	res := httptest.NewRecorder()
	metrics.Handler().ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/metrics", nil))

	assertMetricLine(t, res.Body.String(), `gateway_control_plane_background_workers_items_total{result="noop",worker="stripe_customer_backfill"} 0`)
}

func assertMetricLine(t *testing.T, body, want string) {
	t.Helper()
	if !strings.Contains(body, want) {
		t.Fatalf("metrics body missing %q:\n%s", want, body)
	}
}
