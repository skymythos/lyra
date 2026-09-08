package data

import (
	"context"
	"fmt"
	"sync"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

// PrometheusRoutingMetrics owns the fixed routing-policy PromQL contract while
// reusing the hardened Prometheus transport and response parser.
type PrometheusRoutingMetrics struct {
	prometheus *PrometheusLLMHealthMetrics
}

func NewPrometheusRoutingMetrics(prometheus *PrometheusLLMHealthMetrics) *PrometheusRoutingMetrics {
	return &PrometheusRoutingMetrics{prometheus: prometheus}
}

func (r *PrometheusRoutingMetrics) QueryRoutingPolicy(
	ctx context.Context,
	workspaceID, policyID int64,
	window biz.RoutingMetricsWindow,
) (*biz.RoutingMetricRaw, error) {
	if r == nil || r.prometheus == nil || window.Bucket <= 0 || !window.From.Before(window.To) {
		return nil, fmt.Errorf("invalid routing metrics query")
	}
	if err := r.prometheus.validateBaseURL(); err != nil {
		return nil, err
	}

	selector := fmt.Sprintf(`workspace_id="%d",policy_id="%d"`, workspaceID, policyID)
	metric := fmt.Sprintf(`tclaw_gateway_routing_policy_matches_total{%s}`, selector)
	totalQuery := fmt.Sprintf(`sum(increase(%s[%s]))`, metric, promDuration(window.To.Sub(window.From)))
	trendQuery := fmt.Sprintf(`sum(increase(%s[%s]))`, metric, promDuration(window.Bucket))
	contractQuery := `(sum((up{job="tclaw-gateway"} == 1) * on(instance) (tclaw_gateway_routing_policy_metrics_info{job="tclaw-gateway"} == 1)) == bool count(up{job="tclaw-gateway"} == 1)) and (count(up{job="tclaw-gateway"} == 1) > 0)`
	tailDuration := window.To.Sub(window.From) % window.Bucket

	queryCtx, cancel := context.WithTimeout(ctx, r.prometheus.timeout)
	defer cancel()
	results := make([][]promSeries, 3)
	var wg sync.WaitGroup
	queries := []func() error{
		func() (err error) {
			results[0], err = r.prometheus.query(queryCtx, contractQuery, window.To)
			return err
		},
		func() (err error) {
			results[1], err = r.prometheus.query(queryCtx, totalQuery, window.To)
			return err
		},
		func() (err error) {
			results[2], err = r.prometheus.queryRange(queryCtx, trendQuery, biz.LLMHealthWindow{
				From: window.From, To: window.To, Bucket: window.Bucket,
			})
			return err
		},
	}
	errCh := make(chan error, len(queries))
	for _, query := range queries {
		wg.Add(1)
		go func(run func() error) {
			defer wg.Done()
			errCh <- run()
		}(query)
	}
	wg.Wait()
	close(errCh)
	for queryErr := range errCh {
		if queryErr != nil {
			return nil, queryErr
		}
	}
	if len(results[0]) != 1 || results[0][0].Value != 1 {
		return nil, fmt.Errorf("gateway routing policy metrics are unavailable")
	}

	out := &biz.RoutingMetricRaw{}
	for _, series := range results[1] {
		out.TotalHits += series.Value
	}
	counts := make(map[int64]float64)
	for _, series := range results[2] {
		for _, sample := range series.Values {
			counts[sample.Ts] += sample.Value
		}
	}
	for end := window.From.Add(window.Bucket); !end.After(window.To); end = end.Add(window.Bucket) {
		out.Points = append(out.Points, biz.RoutingMetricRawPoint{
			Ts: end.UTC(), Hits: counts[end.Unix()],
		})
	}
	if tailDuration > 0 {
		tailHits := out.TotalHits
		for _, point := range out.Points {
			tailHits -= point.Hits
		}
		if tailHits < 0 {
			tailHits = 0
		}
		out.Points = append(out.Points, biz.RoutingMetricRawPoint{
			Ts: window.To.UTC(), Hits: tailHits,
		})
	}
	return out, nil
}
