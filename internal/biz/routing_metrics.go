package biz

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type RoutingMetricsWindow struct {
	Key    string
	From   time.Time
	To     time.Time
	Bucket time.Duration
}

type RoutingMetricRawPoint struct {
	Ts   time.Time
	Hits float64
}

type RoutingMetricRaw struct {
	TotalHits float64
	Points    []RoutingMetricRawPoint
}

type RoutingMetricPoint struct {
	Ts   time.Time
	Hits int64
}

type RoutingPolicyMetrics struct {
	PolicyID   int64
	TotalHits  int64
	Points     []RoutingMetricPoint
	Range      string
	From       time.Time
	To         time.Time
	Bucket     time.Duration
	DataStatus string
	SampledAt  time.Time
}

type RoutingMetricsPort interface {
	QueryRoutingPolicy(ctx context.Context, workspaceID, policyID int64, window RoutingMetricsWindow) (*RoutingMetricRaw, error)
}

type RoutingMetricsUsecase struct {
	metrics  RoutingMetricsPort
	policies RoutingPolicyRepo
	ws       *WorkspaceUsecase
	log      *log.Helper
	now      func() time.Time
}

func NewRoutingMetricsUsecase(metrics RoutingMetricsPort, policies RoutingPolicyRepo, ws *WorkspaceUsecase, logger log.Logger) *RoutingMetricsUsecase {
	return &RoutingMetricsUsecase{
		metrics: metrics, policies: policies, ws: ws, log: log.NewHelper(logger),
		now: func() time.Time { return time.Now().UTC() },
	}
}

func (uc *RoutingMetricsUsecase) Get(ctx context.Context, userID, workspaceID, policyID int64, rangeKey, from, to string) (*RoutingPolicyMetrics, error) {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	policy, err := uc.policies.Get(ctx, workspaceID, policyID)
	if err != nil {
		return nil, err
	}
	if policy == nil {
		return nil, apierr.New(apierr.RuleNotFound, "routing policy not found")
	}
	now := uc.now().UTC()
	window, err := resolveRoutingMetricsWindow(rangeKey, from, to, now)
	if err != nil {
		return nil, err
	}
	raw, err := uc.metrics.QueryRoutingPolicy(ctx, workspaceID, policyID, window)
	if err != nil {
		uc.log.Warnw("msg", "query routing policy metrics failed", "workspace_id", workspaceID, "policy_id", policyID, "err", err)
		return nil, apierr.New(apierr.UpstreamError, "routing policy metrics unavailable").WithCause(err)
	}
	if raw == nil {
		return nil, apierr.New(apierr.UpstreamError, "routing policy metrics unavailable")
	}
	result := &RoutingPolicyMetrics{
		PolicyID: policyID, TotalHits: roundedCount(raw.TotalHits),
		Points: make([]RoutingMetricPoint, 0, len(raw.Points)),
		Range:  window.Key, From: window.From, To: window.To, Bucket: window.Bucket,
		DataStatus: "complete", SampledAt: now,
	}
	for _, point := range raw.Points {
		result.Points = append(result.Points, RoutingMetricPoint{Ts: point.Ts, Hits: roundedCount(point.Hits)})
	}
	if result.TotalHits == 0 {
		result.DataStatus = "empty"
	}
	return result, nil
}

func resolveRoutingMetricsWindow(key, fromValue, toValue string, now time.Time) (RoutingMetricsWindow, error) {
	var duration, bucket time.Duration
	switch key {
	case "1h":
		duration, bucket = time.Hour, 5*time.Minute
	case "1d", "":
		key, duration, bucket = "1d", 24*time.Hour, time.Hour
	case "7d":
		duration, bucket = 7*24*time.Hour, 6*time.Hour
	case "custom":
		from, to, err := ResolveRFC3339Range(fromValue, toValue, 7*24*time.Hour)
		if err != nil {
			return RoutingMetricsWindow{}, err
		}
		duration = to.Sub(from)
		switch {
		case duration <= 2*time.Hour:
			bucket = 5 * time.Minute
		case duration <= 12*time.Hour:
			bucket = 15 * time.Minute
		case duration <= 48*time.Hour:
			bucket = time.Hour
		default:
			bucket = 6 * time.Hour
		}
		return RoutingMetricsWindow{Key: key, From: from.UTC(), To: to.UTC(), Bucket: bucket}, nil
	default:
		return RoutingMetricsWindow{}, apierr.New(apierr.ValidationFailed, "invalid routing metrics range")
	}
	return RoutingMetricsWindow{Key: key, From: now.Add(-duration), To: now, Bucket: bucket}, nil
}
