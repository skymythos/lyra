package biz

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type routingMetricsFake struct {
	raw       *RoutingMetricRaw
	err       error
	workspace int64
	policy    int64
	window    RoutingMetricsWindow
}

func (f *routingMetricsFake) QueryRoutingPolicy(_ context.Context, workspaceID, policyID int64, window RoutingMetricsWindow) (*RoutingMetricRaw, error) {
	f.workspace, f.policy, f.window = workspaceID, policyID, window
	return f.raw, f.err
}

func TestRoutingMetricsUsesPolicyScopeAndAdaptiveBuckets(t *testing.T) {
	routingUC, repo, _ := newRoutingUC(t)
	repo.policies[9] = &RoutingPolicy{ID: 9, WorkspaceID: rtWS}
	metrics := &routingMetricsFake{raw: &RoutingMetricRaw{
		TotalHits: 3,
		Points:    []RoutingMetricRawPoint{{Ts: time.Unix(100, 0), Hits: 3}},
	}}
	uc := NewRoutingMetricsUsecase(metrics, repo, routingUC.ws, routingTestLogger())
	now := time.Date(2026, 7, 26, 12, 0, 0, 0, time.UTC)
	uc.now = func() time.Time { return now }

	got, err := uc.Get(context.Background(), rtUser, rtWS, 9, "1h", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.TotalHits != 3 || got.DataStatus != "complete" || metrics.window.Bucket != 5*time.Minute {
		t.Fatalf("metrics=%+v window=%+v", got, metrics.window)
	}
	if metrics.workspace != rtWS || metrics.policy != 9 {
		t.Fatalf("scope workspace=%d policy=%d", metrics.workspace, metrics.policy)
	}
}

func TestRoutingMetricsRejectsCrossWorkspaceAndUnavailableMetrics(t *testing.T) {
	routingUC, repo, _ := newRoutingUC(t)
	repo.policies[9] = &RoutingPolicy{ID: 9, WorkspaceID: rtWS}
	metrics := &routingMetricsFake{err: errors.New("prometheus down")}
	uc := NewRoutingMetricsUsecase(metrics, repo, routingUC.ws, routingTestLogger())

	if _, err := uc.Get(context.Background(), rtUser, rtWS, 10, "1d", "", ""); apierr.From(err).Code != apierr.RuleNotFound {
		t.Fatalf("missing policy error=%v", err)
	}
	if _, err := uc.Get(context.Background(), rtUser, rtWS, 9, "1d", "", ""); apierr.From(err).Code != apierr.UpstreamError {
		t.Fatalf("metrics error=%v", err)
	}
}

func TestRoutingMetricsWindowSupportsProductRangesAndSevenDayCustomLimit(t *testing.T) {
	now := time.Date(2026, 7, 26, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		key      string
		duration time.Duration
		bucket   time.Duration
	}{
		{"1h", time.Hour, 5 * time.Minute},
		{"1d", 24 * time.Hour, time.Hour},
		{"7d", 7 * 24 * time.Hour, 6 * time.Hour},
	}
	for _, tc := range tests {
		window, err := resolveRoutingMetricsWindow(tc.key, "", "", now)
		if err != nil {
			t.Fatalf("%s: %v", tc.key, err)
		}
		if window.To.Sub(window.From) != tc.duration || window.Bucket != tc.bucket {
			t.Fatalf("%s window=%+v", tc.key, window)
		}
	}
	if _, err := resolveRoutingMetricsWindow("custom", "2026-07-01T00:00:00Z", "2026-07-09T00:00:00Z", now); err == nil {
		t.Fatal("custom range over seven days was accepted")
	}
}
