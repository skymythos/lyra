package biz

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

type modelMetricsUsageRepo struct {
	items []ModelMetric
	scope UserScope
}

func (*modelMetricsUsageRepo) Summary(context.Context, UserScope, UsageRange) (*UsageSummary, error) {
	return nil, nil
}
func (*modelMetricsUsageRepo) Trend(context.Context, UserScope, UsageRange, string, string) ([]TrendPoint, error) {
	return nil, nil
}
func (*modelMetricsUsageRepo) Split(context.Context, UserScope, UsageRange, string, string, int, int) ([]SplitRow, float64, string, int64, error) {
	return nil, 0, "0", 0, nil
}
func (r *modelMetricsUsageRepo) ModelMetrics(_ context.Context, scope UserScope, _ UsageRange) ([]ModelMetric, error) {
	r.scope = scope
	return r.items, nil
}

type modelHealthMetricsStub struct {
	items  []ModelHealthRaw
	err    error
	called bool
}

func (s *modelHealthMetricsStub) QueryModels(context.Context, ModelHealthWindow) ([]ModelHealthRaw, error) {
	s.called = true
	return s.items, s.err
}
func (*modelHealthMetricsStub) QueryPublicModel(context.Context, string, ModelHealthWindow) (*ModelHealthRaw, error) {
	return nil, nil
}

func TestModelMetricsCombinesExactUsageWithObservedHealth(t *testing.T) {
	usageRepo := &modelMetricsUsageRepo{items: []ModelMetric{{
		Model: "gpt-5.5", Requests: 12, InputTokens: 1000, CachedTokens: 250,
		CacheWrite5mTokens: 30, CacheWrite1hTokens: 20, CostUSD: 0.12,
	}}}
	health := &modelHealthMetricsStub{items: []ModelHealthRaw{{Model: "gpt-5.5", Outcomes: map[string]float64{"success": 10, "upstream_error": 1, "limited": 1}, FallbackRequests: 2}}}
	uc := NewUsageUsecase(usageRepo, NewIdentityUsecase(routingIdentityRepo{RoleAdmin}), health, log.NewStdLogger(io.Discard))
	result, err := uc.ModelMetrics(context.Background(), 7, UsageRange{From: time.Now().Add(-time.Hour), To: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if result.DataStatus != "complete" || result.HealthDataStatus != "complete" || result.HealthScope != "platform" {
		t.Fatalf("status=%+v", result)
	}
	if len(result.Items) != 1 || result.Items[0].Health == nil {
		t.Fatalf("items=%+v", result.Items)
	}
	got := result.Items[0]
	if got.Requests != 12 || got.Health.ObservedRequests != 12 || got.Health.EligibleRequests != 11 || got.Health.SuccessfulRequests != 10 || got.Health.FallbackRequests != 2 {
		t.Fatalf("combined model metric=%+v", got)
	}
	if got.Health.SuccessRatePercent == nil || *got.Health.SuccessRatePercent != 90.91 {
		t.Fatalf("success rate=%v", got.Health.SuccessRatePercent)
	}
	if got.CachedTokens != 250 || got.CacheWrite5mTokens != 30 || got.CacheWrite1hTokens != 20 {
		t.Fatalf("cache metric=%+v", got)
	}
}

func TestModelMetricsKeepsExactUsageWhenPrometheusFails(t *testing.T) {
	usageRepo := &modelMetricsUsageRepo{items: []ModelMetric{{Model: "gpt-5.5", Requests: 3}}}
	health := &modelHealthMetricsStub{err: errors.New("prometheus unavailable")}
	uc := NewUsageUsecase(usageRepo, NewIdentityUsecase(routingIdentityRepo{RoleAdmin}), health, log.NewStdLogger(io.Discard))
	result, err := uc.ModelMetrics(context.Background(), 7, UsageRange{From: time.Now().Add(-time.Hour), To: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if result.DataStatus != "partial" || result.HealthDataStatus != "unavailable" || len(result.Items) != 1 || result.Items[0].Requests != 3 || result.Items[0].Health != nil {
		t.Fatalf("degraded response=%+v", result)
	}
}

func TestModelMetricsMemberNeverQueriesPlatformHealth(t *testing.T) {
	usageRepo := &modelMetricsUsageRepo{items: []ModelMetric{{Model: "gpt-5.5", Requests: 1}}}
	health := &modelHealthMetricsStub{}
	uc := NewUsageUsecase(usageRepo, NewIdentityUsecase(routingIdentityRepo{RoleMember}), health, log.NewStdLogger(io.Discard))
	result, err := uc.ModelMetrics(context.Background(), 7, UsageRange{From: time.Now().Add(-time.Hour), To: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if health.called || result.HealthScope != "none" || result.DataStatus != "complete" || usageRepo.scope.AllUsers || usageRepo.scope.ActorUserID != 1 {
		t.Fatalf("member result=%+v called=%v scope=%+v", result, health.called, usageRepo.scope)
	}
}

func TestModelMetricsPromOnlyRowsAreNotReportedAsEmpty(t *testing.T) {
	health := &modelHealthMetricsStub{items: []ModelHealthRaw{{Model: "gpt-5.5", Outcomes: map[string]float64{"success": 1}}}}
	result, err := NewUsageUsecase(&modelMetricsUsageRepo{}, NewIdentityUsecase(routingIdentityRepo{RoleAdmin}), health, log.NewStdLogger(io.Discard)).ModelMetrics(
		context.Background(), 7, UsageRange{From: time.Now().Add(-time.Hour), To: time.Now()},
	)
	if err != nil {
		t.Fatal(err)
	}
	if result.DataStatus != "complete" || result.UsageDataStatus != "empty" || len(result.Items) != 1 || result.Items[0].Health == nil {
		t.Fatalf("prom-only response=%+v", result)
	}
}
