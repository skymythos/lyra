package biz

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type llmHealthMetricsStub struct {
	called bool
	model  string
	raw    *LLMHealthRaw
	err    error
}

func (s *llmHealthMetricsStub) Query(_ context.Context, workspaceID int64, window LLMHealthWindow) (*LLMHealthRaw, error) {
	s.called = true
	if workspaceID != 9 || window.Key != "24h" || window.Bucket != 10*time.Minute {
		return nil, apierr.New(apierr.InternalError, "unexpected query scope")
	}
	s.model = window.ModelID
	return s.raw, s.err
}

func TestLLMHealthRejectsMemberAndInvalidRange(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.roles[[2]int64{7, 9}] = RoleMember
	metrics := &llmHealthMetricsStub{}
	uc := NewLLMHealthUsecase(metrics, ws, log.NewStdLogger(io.Discard))
	if _, err := uc.Get(context.Background(), 7, 9, "24h", "", ""); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("member error=%v", err)
	}
	if metrics.called {
		t.Fatal("member query reached Prometheus")
	}
	wsRepo.roles[[2]int64{7, 9}] = RoleManager
	if _, err := uc.Get(context.Background(), 7, 9, "custom", "", ""); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("invalid range error=%v", err)
	}
}

func TestLLMHealthReportsMetricsConfigurationWithoutZeroMetrics(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.roles[[2]int64{7, 9}] = RoleManager
	metrics := &llmHealthMetricsStub{err: ErrMetricsNotConfigured}
	uc := NewLLMHealthUsecase(metrics, ws, log.NewStdLogger(io.Discard))

	_, err := uc.Get(context.Background(), 7, 9, "24h", "", "")
	if !errors.Is(err, ErrMetricsNotConfigured) {
		t.Fatalf("error = %v, want ErrMetricsNotConfigured cause", err)
	}
	appErr := apierr.From(err)
	if appErr.Code != apierr.UpstreamError || appErr.Details["reason"] != "metrics_not_configured" {
		t.Fatalf("app error = %#v", appErr)
	}
}

func TestResolveLLMHealthCustomWindowKeepsAdaptiveBuckets(t *testing.T) {
	tests := []struct {
		name   string
		from   string
		to     string
		bucket time.Duration
	}{
		{
			name:   "one hour",
			from:   "2026-07-25T01:48:24+08:00",
			to:     "2026-07-25T02:48:24+08:00",
			bucket: 5 * time.Minute,
		},
		{
			name:   "one day",
			from:   "2026-07-24T02:48:24+08:00",
			to:     "2026-07-25T02:48:24+08:00",
			bucket: time.Hour,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			window, err := resolveLLMHealthWindow(
				"custom",
				tt.from,
				tt.to,
				time.Date(2026, 7, 25, 0, 0, 0, 0, time.UTC),
			)
			if err != nil {
				t.Fatalf("resolveLLMHealthWindow() error = %v", err)
			}
			if window.Key != "custom" || window.Bucket != tt.bucket {
				t.Fatalf("window = %#v, want custom %s bucket", window, tt.bucket)
			}
		})
	}
}

func TestResolveLLMHealthFixedWindowsUseDashboardSamplingBuckets(t *testing.T) {
	now := time.Date(2026, 7, 29, 2, 0, 0, 0, time.UTC)
	tests := []struct {
		key    string
		bucket time.Duration
	}{
		{key: "1h", bucket: 10 * time.Second},
		{key: "6h", bucket: 15 * time.Minute},
		{key: "24h", bucket: 10 * time.Minute},
		{key: "7d", bucket: 6 * time.Hour},
	}

	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			window, err := resolveLLMHealthWindow(tt.key, "", "", now)
			if err != nil {
				t.Fatalf("resolveLLMHealthWindow() error = %v", err)
			}
			if window.Bucket != tt.bucket {
				t.Fatalf("Bucket = %s, want %s", window.Bucket, tt.bucket)
			}
			if window.To != now {
				t.Fatalf("To = %s, want %s", window.To, now)
			}
		})
	}
}

func TestResolveLLMHealthFixedWindowKeepsExplicitRollingBoundaries(t *testing.T) {
	now := time.Date(2026, 7, 29, 3, 0, 0, 0, time.UTC)
	window, err := resolveLLMHealthWindow(
		"1h",
		"2026-07-29T09:00:00+08:00",
		"2026-07-29T10:00:00+08:00",
		now,
	)
	if err != nil {
		t.Fatalf("resolveLLMHealthWindow() error = %v", err)
	}
	if got, want := window.From.Format(time.RFC3339), "2026-07-29T01:00:00Z"; got != want {
		t.Fatalf("From = %s, want %s", got, want)
	}
	if got, want := window.To.Format(time.RFC3339), "2026-07-29T02:00:00Z"; got != want {
		t.Fatalf("To = %s, want %s", got, want)
	}
}

func TestResolveLLMHealthFixedWindowRejectsPartialOrMismatchedBoundaries(t *testing.T) {
	now := time.Date(2026, 7, 29, 3, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		from string
		to   string
	}{
		{name: "missing to", from: "2026-07-29T01:00:00Z"},
		{name: "missing from", to: "2026-07-29T02:00:00Z"},
		{name: "wrong duration", from: "2026-07-29T01:00:00Z", to: "2026-07-29T01:30:00Z"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := resolveLLMHealthWindow("1h", tt.from, tt.to, now); apierr.From(err).Code != apierr.ValidationFailed {
				t.Fatalf("error = %v, want validation failure", err)
			}
		})
	}
}
