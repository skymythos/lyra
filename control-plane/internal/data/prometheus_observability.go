package data

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

const (
	observabilityRequestMetric       = "tclaw_gateway_user_model_requests_total"
	observabilityDurationMetric      = "tclaw_gateway_user_model_request_duration_seconds"
	observabilityConcurrencyMetric   = "tclaw_gateway_apikey_model_inflight_requests"
	observabilityRequestContract     = "tclaw_gateway_user_model_metrics_info"
	observabilityConcurrencyContract = "tclaw_gateway_apikey_quota_history_metrics_info"
)

func (r *PrometheusLLMHealthMetrics) QueryObservability(
	ctx context.Context,
	window biz.ObservabilityWindow,
) (*biz.ObservabilityRaw, error) {
	if err := r.validateBaseURL(); err != nil {
		return nil, err
	}
	if window.Bucket <= 0 || !window.From.Before(window.To) {
		return nil, fmt.Errorf("invalid observability window")
	}

	selector := observabilitySelector(window)
	windowText := promDuration(window.To.Sub(window.From))
	bucketText := promDuration(window.Bucket)
	tokenSelector := selector + `,token_type=~"input|cached_input|cache_write_5m|cache_write_1h|cache_write|output|reasoning"`
	contract := func(metric string) string {
		return fmt.Sprintf(
			`(count(%s{job="tclaw-gateway",scrape_mode="pod"} == 1) / count(up{job="tclaw-gateway",scrape_mode="pod"})) == 1`,
			metric,
		)
	}
	latencyQuantile := func(quantile float64) string {
		return fmt.Sprintf(
			`histogram_quantile(%g, sum by (le) (increase(%s_bucket{%s}[%s]))) and (sum(increase(%s_count{%s}[%s])) > 0)`,
			quantile,
			observabilityDurationMetric,
			selector,
			bucketText,
			observabilityDurationMetric,
			selector,
			bucketText,
		)
	}

	type queryResult int
	const (
		requestContractResult queryResult = iota
		tokenContractResult
		concurrencyContractResult
		providerRequestsResult
		requestTrendResult
		tokenTotalResult
		tokenTrendResult
		observationTotalResult
		observationTrendResult
		failureTotalResult
		concurrencyTrendResult
		latencyP50Result
		latencyP95Result
		latencyP99Result
		queryResultCount
	)
	type querySpec struct {
		text           string
		runtime        bool
		rangeQuery     bool
		allowNonFinite bool
		result         queryResult
	}
	queries := []querySpec{
		{text: contract(observabilityRequestContract), runtime: true, result: requestContractResult},
		{text: contract(apiKeyTokenContract), runtime: true, result: tokenContractResult},
		{text: contract(observabilityConcurrencyContract), runtime: true, result: concurrencyContractResult},
		{text: groupedUnitCounterIncrease(observabilityRequestMetric, selector, "provider_id,model_id,outcome", windowText), result: providerRequestsResult},
		{text: groupedUnitCounterIncrease(observabilityRequestMetric, selector, "outcome", bucketText), rangeQuery: true, result: requestTrendResult},
		{text: summedCounterIncreaseBy(apiKeyTokenMetric, tokenSelector, "token_type", windowText), result: tokenTotalResult},
		{text: summedCounterIncreaseBy(apiKeyTokenMetric, tokenSelector, "token_type", bucketText), rangeQuery: true, result: tokenTrendResult},
		{text: summedCounterIncrease(apiKeyObservationMetric, selector, windowText), result: observationTotalResult},
		{text: summedCounterIncrease(apiKeyObservationMetric, selector, bucketText), rangeQuery: true, result: observationTrendResult},
		{text: summedCounterIncrease(apiKeyFailureMetric, selector, windowText), result: failureTotalResult},
		{text: observabilityConcurrencyBucketPeak(selector, bucketText), rangeQuery: true, result: concurrencyTrendResult},
		{text: latencyQuantile(0.5), rangeQuery: true, allowNonFinite: true, result: latencyP50Result},
		{text: latencyQuantile(0.95), rangeQuery: true, allowNonFinite: true, result: latencyP95Result},
		{text: latencyQuantile(0.99), rangeQuery: true, allowNonFinite: true, result: latencyP99Result},
	}

	queryCtx, cancel := context.WithTimeout(ctx, r.trendTimeout)
	defer cancel()
	results := make([][]promSeries, queryResultCount)
	errCh := make(chan error, len(queries))
	var wg sync.WaitGroup
	for _, spec := range queries {
		wg.Add(1)
		go func(spec querySpec) {
			defer wg.Done()
			var err error
			switch {
			case spec.runtime:
				results[spec.result], err = r.queryRuntimeWithPolicy(queryCtx, spec.text, window.To, spec.allowNonFinite)
			case spec.rangeQuery:
				results[spec.result], err = r.queryInstanceRangeWithPolicy(queryCtx, spec.text, biz.LLMHealthWindow{
					From: window.From, To: window.To, Bucket: window.Bucket,
				}, spec.allowNonFinite)
			default:
				results[spec.result], err = r.queryInstanceWithPolicy(queryCtx, spec.text, window.To, spec.allowNonFinite)
			}
			errCh <- err
		}(spec)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			return nil, err
		}
	}

	requestReady := observabilityContractReady(results[requestContractResult])
	tokenReady := observabilityContractReady(results[tokenContractResult])
	concurrencyReady := observabilityContractReady(results[concurrencyContractResult])
	out := &biz.ObservabilityRaw{}
	var tokenFailures float64
	if tokenReady {
		for _, series := range results[tokenTotalResult] {
			addTokenTrendBucket(&out.Tokens, series.Metric["token_type"], series.Value)
		}
		for _, series := range results[observationTotalResult] {
			out.TokenObservations += series.Value
		}
		for _, series := range results[failureTotalResult] {
			tokenFailures += series.Value
		}
	}

	points := map[int64]*biz.ObservabilityRawPoint{}
	observed := map[int64]struct{}{}
	pointFor := func(ts int64) *biz.ObservabilityRawPoint {
		if points[ts] == nil {
			points[ts] = &biz.ObservabilityRawPoint{Ts: unixTime(ts)}
		}
		observed[ts] = struct{}{}
		return points[ts]
	}
	var requestSamples, tokenSamples, concurrencySamples bool
	if requestReady {
		for _, series := range results[requestTrendResult] {
			for _, sample := range series.Values {
				point := pointFor(sample.Ts)
				point.Requests += sample.Value
				if series.Metric["outcome"] == "success" {
					point.SuccessfulRequests += sample.Value
				}
				requestSamples = true
			}
		}
	}
	if tokenReady {
		for _, series := range results[tokenTrendResult] {
			for _, sample := range series.Values {
				addTokenTrendBucket(&pointFor(sample.Ts).Tokens, series.Metric["token_type"], sample.Value)
				tokenSamples = true
			}
		}
		for _, series := range results[observationTrendResult] {
			for _, sample := range series.Values {
				pointFor(sample.Ts).TokenObservations += sample.Value
				tokenSamples = true
			}
		}
	}
	if concurrencyReady {
		for _, series := range results[concurrencyTrendResult] {
			for _, sample := range series.Values {
				pointFor(sample.Ts).Concurrency += sample.Value
				concurrencySamples = true
			}
		}
	}
	assignQuantile := func(seriesList []promSeries, set func(*biz.ObservabilityRawPoint, *float64)) {
		for _, series := range seriesList {
			for _, sample := range series.Values {
				set(pointFor(sample.Ts), quantileMilliseconds(sample.Value))
			}
		}
	}
	if requestReady {
		assignQuantile(results[latencyP50Result], func(point *biz.ObservabilityRawPoint, value *float64) { point.P50MS = value })
		assignQuantile(results[latencyP95Result], func(point *biz.ObservabilityRawPoint, value *float64) { point.P95MS = value })
		assignQuantile(results[latencyP99Result], func(point *biz.ObservabilityRawPoint, value *float64) { point.P99MS = value })
	}
	for _, ts := range orderedBucketTimestamps(window.From, window.To, window.Bucket, observed) {
		out.Points = append(out.Points, *pointFor(ts))
	}

	if requestReady {
		out.Providers = aggregateObservabilityProviders(results[providerRequestsResult])
	}
	out.TokenStatus = observabilityTokenStatus(tokenReady, out.Tokens, out.TokenObservations, tokenFailures)
	out.CacheStatus = observabilityCacheStatus(tokenReady, out.Tokens, tokenFailures)
	out.LatencyStatus = observabilityLatencyStatus(requestReady, out.Points)
	out.RuntimeStatus = observabilityRuntimeStatus(
		requestReady, tokenReady, concurrencyReady,
		requestSamples, tokenSamples, concurrencySamples,
		out.TokenStatus,
	)
	return out, nil
}

func observabilityConcurrencyBucketPeak(selector, bucket string) string {
	return fmt.Sprintf(`max_over_time((sum(%s{%s}))[%s:5s])`, observabilityConcurrencyMetric, selector, bucket)
}

func observabilitySelector(window biz.ObservabilityWindow) string {
	matchers := []string{`scrape_mode="pod"`}
	if len(window.APIKeyIDs) == 1 {
		matchers = append(matchers, `apikey_id=`+strconv.Quote(idcodec.Encode(idcodec.PrefixAPIKey, window.APIKeyIDs[0])))
	} else if len(window.APIKeyIDs) > 1 {
		ids := append([]int64(nil), window.APIKeyIDs...)
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		parts := make([]string, 0, len(ids))
		for _, id := range ids {
			parts = append(parts, regexp.QuoteMeta(idcodec.Encode(idcodec.PrefixAPIKey, id)))
		}
		matchers = append(matchers, `apikey_id=~`+strconv.Quote(`^(`+strings.Join(parts, `|`)+`)$`))
	}
	models := uniqueSortedStrings(window.ModelIDs)
	if len(models) == 1 {
		matchers = append(matchers, `model_id=`+strconv.Quote(models[0]))
	} else if len(models) > 1 {
		parts := make([]string, 0, len(models))
		for _, modelID := range models {
			parts = append(parts, regexp.QuoteMeta(modelID))
		}
		matchers = append(matchers, `model_id=~`+strconv.Quote(`^(`+strings.Join(parts, `|`)+`)$`))
	}
	providerIDs := observabilityProviderIDs(window.Providers)
	if len(providerIDs) == 1 {
		matchers = append(matchers, `provider_id=`+strconv.Quote(strconv.FormatInt(providerIDs[0], 10)))
	} else if len(providerIDs) > 1 {
		parts := make([]string, 0, len(providerIDs))
		for _, providerID := range providerIDs {
			parts = append(parts, strconv.FormatInt(providerID, 10))
		}
		matchers = append(matchers, `provider_id=~`+strconv.Quote(`^(`+strings.Join(parts, `|`)+`)$`))
	}
	return strings.Join(matchers, ",")
}

func observabilityProviderIDs(providers []biz.ObservabilityProviderModels) []int64 {
	set := map[int64]struct{}{}
	for _, provider := range providers {
		if provider.ProviderID > 0 {
			set[provider.ProviderID] = struct{}{}
		}
	}
	out := make([]int64, 0, len(set))
	for providerID := range set {
		out = append(out, providerID)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func uniqueSortedStrings(values []string) []string {
	set := map[string]struct{}{}
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			set[value] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for value := range set {
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func observabilityContractReady(series []promSeries) bool {
	return len(series) == 1 && series[0].Value == 1
}

func observabilityTokenStatus(
	ready bool,
	tokens biz.TokenTrendRawTokens,
	observations, failures float64,
) string {
	switch {
	case !ready:
		return biz.TokenTrendDataUnavailable
	case failures > 0:
		return biz.TokenTrendDataPartial
	case observations > 0:
		return biz.TokenTrendDataComplete
	case hasTokenTrendValue(tokens):
		return biz.TokenTrendDataPartial
	default:
		return biz.TokenTrendDataEmpty
	}
}

func observabilityCacheStatus(ready bool, tokens biz.TokenTrendRawTokens, failures float64) string {
	prompt := tokens.InputTokens + tokens.CachedInputTokens + tokens.CacheWrite5mTokens + tokens.CacheWrite1hTokens + tokens.CacheWriteTokens
	switch {
	case !ready:
		return biz.TokenTrendDataUnavailable
	case failures > 0:
		return biz.TokenTrendDataPartial
	case prompt > 0:
		return biz.TokenTrendDataComplete
	default:
		return biz.TokenTrendDataEmpty
	}
}

func observabilityLatencyStatus(ready bool, points []biz.ObservabilityRawPoint) string {
	if !ready {
		return biz.TokenTrendDataUnavailable
	}
	for _, point := range points {
		if point.P50MS != nil || point.P95MS != nil || point.P99MS != nil {
			return biz.TokenTrendDataComplete
		}
	}
	return biz.TokenTrendDataEmpty
}

func observabilityRuntimeStatus(
	requestReady, tokenReady, concurrencyReady bool,
	requestSamples, tokenSamples, concurrencySamples bool,
	tokenStatus string,
) string {
	readyCount := 0
	for _, ready := range []bool{requestReady, tokenReady, concurrencyReady} {
		if ready {
			readyCount++
		}
	}
	if readyCount == 0 {
		return biz.TokenTrendDataUnavailable
	}
	if readyCount < 3 || tokenStatus == biz.TokenTrendDataPartial {
		return biz.TokenTrendDataPartial
	}
	if requestSamples || tokenSamples || concurrencySamples {
		return biz.TokenTrendDataComplete
	}
	return biz.TokenTrendDataEmpty
}

func aggregateObservabilityProviders(series []promSeries) []biz.ObservabilityRawProvider {
	byProvider := map[int64]*biz.ObservabilityRawProvider{}
	for _, item := range series {
		providerID, err := strconv.ParseInt(item.Metric["provider_id"], 10, 64)
		if err != nil || providerID <= 0 {
			continue
		}
		row := byProvider[providerID]
		if row == nil {
			row = &biz.ObservabilityRawProvider{ProviderID: providerID}
			byProvider[providerID] = row
		}
		row.Requests += item.Value
		if item.Metric["outcome"] == "success" {
			row.SuccessfulRequests += item.Value
		}
	}
	providerIDs := make([]int64, 0, len(byProvider))
	for providerID := range byProvider {
		providerIDs = append(providerIDs, providerID)
	}
	sort.Slice(providerIDs, func(i, j int) bool { return providerIDs[i] < providerIDs[j] })
	out := make([]biz.ObservabilityRawProvider, 0, len(providerIDs))
	for _, providerID := range providerIDs {
		out = append(out, *byProvider[providerID])
	}
	return out
}

func unixTime(seconds int64) time.Time {
	return time.Unix(seconds, 0).UTC()
}
