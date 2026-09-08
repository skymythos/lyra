package data

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

const (
	apiKeyTokenMetric       = "tclaw_gateway_apikey_model_tokens_total"
	apiKeyObservationMetric = "tclaw_gateway_apikey_token_observations_total"
	apiKeyFailureMetric     = "tclaw_gateway_apikey_token_observation_failures_total"
	apiKeyTokenContract     = "tclaw_gateway_apikey_token_observation_metrics_info"
)

func (r *PrometheusLLMHealthMetrics) QueryTokenTrend(
	ctx context.Context,
	workspaceID int64,
	window biz.TokenTrendWindow,
) (*biz.TokenTrendRaw, error) {
	if err := r.validateBaseURL(); err != nil {
		return nil, err
	}
	if window.Bucket <= 0 || !window.From.Before(window.To) {
		return nil, fmt.Errorf("invalid token trend window")
	}
	key := tokenTrendCacheKey(workspaceID, window)
	value, err := r.queryTrend(ctx, key, cloneTokenTrendValue, func(queryCtx context.Context) (any, error) {
		return r.queryTokenTrend(queryCtx, workspaceID, window)
	})
	if err != nil {
		return nil, err
	}
	return value.(*biz.TokenTrendRaw), nil
}

func (r *PrometheusLLMHealthMetrics) queryTokenTrend(
	ctx context.Context,
	workspaceID int64,
	window biz.TokenTrendWindow,
) (*biz.TokenTrendRaw, error) {

	selector := tokenTrendSelector(workspaceID, window)
	windowText := promDuration(window.To.Sub(window.From))
	bucketText := promDuration(window.Bucket)
	tokenSelector := selector + `,token_type=~"input|cached_input|cache_write_5m|cache_write_1h|output|reasoning"`
	queries := []struct {
		text    string
		isRange bool
	}{
		{text: fmt.Sprintf(`(count(%s{job="tclaw-gateway",scrape_mode="pod"} == 1) / count(up{job="tclaw-gateway",scrape_mode="pod"})) == 1`, apiKeyTokenContract)},
		{text: summedCounterIncreaseBy(apiKeyTokenMetric, tokenSelector, "token_type", windowText)},
		{text: summedCounterIncreaseBy(apiKeyTokenMetric, tokenSelector, "token_type", bucketText), isRange: true},
		{text: summedCounterIncrease(apiKeyObservationMetric, selector, windowText)},
		{text: summedCounterIncrease(apiKeyObservationMetric, selector, bucketText), isRange: true},
		{text: summedCounterIncrease(apiKeyFailureMetric, selector, windowText)},
		{text: summedCounterIncrease(apiKeyFailureMetric, selector, bucketText), isRange: true},
	}

	queryCtx, cancel := context.WithTimeout(ctx, r.trendTimeout)
	defer cancel()
	results := make([][]promSeries, len(queries))
	errCh := make(chan error, len(queries))
	var wg sync.WaitGroup
	for i, spec := range queries {
		wg.Add(1)
		go func(index int, queryText string, isRange bool) {
			defer wg.Done()
			var err error
			if index == 0 {
				results[index], err = r.query(queryCtx, queryText, window.To)
			} else if isRange {
				results[index], err = r.queryWorkspaceRange(queryCtx, queryText, biz.LLMHealthWindow{
					From: window.From, To: window.To, Bucket: window.Bucket,
				})
			} else {
				results[index], err = r.queryWorkspace(queryCtx, queryText, window.To)
			}
			errCh <- err
		}(i, spec.text, spec.isRange)
	}
	wg.Wait()
	close(errCh)
	for queryErr := range errCh {
		if queryErr != nil {
			return nil, queryErr
		}
	}

	if len(results[0]) != 1 || results[0][0].Value != 1 {
		return &biz.TokenTrendRaw{DataStatus: biz.TokenTrendDataUnavailable}, nil
	}

	out := &biz.TokenTrendRaw{}
	for _, series := range results[1] {
		addTokenTrendBucket(&out.Tokens, series.Metric["token_type"], series.Value)
	}
	for _, series := range results[3] {
		out.Observations += series.Value
	}
	for _, series := range results[5] {
		out.Failures += series.Value
	}

	points := map[int64]*biz.TokenTrendRawPoint{}
	observed := map[int64]struct{}{}
	pointFor := func(ts int64) *biz.TokenTrendRawPoint {
		if points[ts] == nil {
			points[ts] = &biz.TokenTrendRawPoint{Ts: time.Unix(ts, 0).UTC()}
		}
		observed[ts] = struct{}{}
		return points[ts]
	}
	for _, series := range results[2] {
		for _, sample := range series.Values {
			addTokenTrendBucket(&pointFor(sample.Ts).Tokens, series.Metric["token_type"], sample.Value)
		}
	}
	for _, series := range results[4] {
		for _, sample := range series.Values {
			pointFor(sample.Ts).Observations += sample.Value
		}
	}
	for _, series := range results[6] {
		for _, sample := range series.Values {
			pointFor(sample.Ts).Failures += sample.Value
		}
	}
	for _, ts := range orderedBucketTimestamps(window.From, window.To, window.Bucket, observed) {
		out.Points = append(out.Points, *pointFor(ts))
	}

	switch {
	case out.Failures > 0:
		out.DataStatus = biz.TokenTrendDataPartial
	case out.Observations > 0:
		out.DataStatus = biz.TokenTrendDataComplete
	case hasTokenTrendValue(out.Tokens):
		out.DataStatus = biz.TokenTrendDataPartial
	default:
		out.DataStatus = biz.TokenTrendDataEmpty
	}
	return out, nil
}

func tokenTrendCacheKey(workspaceID int64, window biz.TokenTrendWindow) string {
	ids := append([]int64(nil), window.APIKeyIDs...)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return fmt.Sprintf("token:%d:%d:%d:%d:%s:%v", workspaceID, window.From.UnixNano(), window.To.UnixNano(), window.Bucket, window.ModelID, ids)
}

func cloneTokenTrendValue(value any) any {
	raw := value.(*biz.TokenTrendRaw)
	clone := *raw
	clone.Points = append([]biz.TokenTrendRawPoint(nil), raw.Points...)
	return &clone
}

func tokenTrendSelector(workspaceID int64, window biz.TokenTrendWindow) string {
	matchers := append(workspaceMetricMatchers(workspaceID), `scrape_mode="pod"`)
	if len(window.APIKeyIDs) == 1 {
		matchers = append(matchers, `apikey_id=`+strconv.Quote(encodeObservabilityID(idcodec.PrefixAPIKey, window.APIKeyIDs[0])))
	} else if len(window.APIKeyIDs) > 1 {
		ids := append([]int64(nil), window.APIKeyIDs...)
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		parts := make([]string, 0, len(ids))
		for _, id := range ids {
			parts = append(parts, encodeObservabilityID(idcodec.PrefixAPIKey, id))
		}
		matchers = append(matchers, `apikey_id=~`+strconv.Quote(`^(`+strings.Join(parts, `|`)+`)$`))
	}
	if window.ModelID != "" {
		matchers = append(matchers, `model_id=`+strconv.Quote(window.ModelID))
	}
	return strings.Join(matchers, ",")
}

func summedCounterIncreaseBy(metricName, selector, groupBy, window string) string {
	series := fmt.Sprintf(`%s{%s}`, metricName, selector)
	return fmt.Sprintf(`sum by (%s) (increase(%s[%s]))`, groupBy, series, window)
}

func addTokenTrendBucket(tokens *biz.TokenTrendRawTokens, tokenType string, value float64) {
	if value <= 0 {
		return
	}
	switch tokenType {
	case "input":
		tokens.InputTokens += value
	case "cached_input":
		tokens.CachedInputTokens += value
	case "cache_write_5m":
		tokens.CacheWrite5mTokens += value
	case "cache_write_1h":
		tokens.CacheWrite1hTokens += value
	case "output":
		tokens.OutputTokens += value
	case "reasoning":
		tokens.ReasoningTokens += value
	}
}

func hasTokenTrendValue(tokens biz.TokenTrendRawTokens) bool {
	return tokens.InputTokens > 0 || tokens.CachedInputTokens > 0 ||
		tokens.CacheWrite5mTokens > 0 || tokens.CacheWrite1hTokens > 0 ||
		tokens.OutputTokens > 0 || tokens.ReasoningTokens > 0
}
