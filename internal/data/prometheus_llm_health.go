package data

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"golang.org/x/sync/singleflight"
)

const (
	prometheusResponseLimit = 4 << 20
	trendCacheTTL           = 30 * time.Second
)

type trendCacheEntry struct {
	value     any
	expiresAt time.Time
}

type PrometheusLLMHealthMetrics struct {
	baseURL           string
	runtimeDatabase   string
	workspaceDatabase string
	client            *http.Client
	timeout           time.Duration
	trendTimeout      time.Duration
	trendCacheMu      sync.Mutex
	trendCache        map[string]trendCacheEntry
	trendQueries      singleflight.Group
}

func NewPrometheusLLMHealthMetrics(c *conf.Data) *PrometheusLLMHealthMetrics {
	baseURL := ""
	runtimeDatabase := ""
	workspaceDatabase := ""
	timeout := 3 * time.Second
	trendTimeout := 15 * time.Second
	if c != nil && c.Prometheus != nil {
		baseURL = strings.TrimRight(strings.TrimSpace(c.Prometheus.BaseURL), "/")
		fallbackDatabase := strings.TrimSpace(c.Prometheus.Database)
		runtimeDatabase = strings.TrimSpace(c.Prometheus.RuntimeDatabase)
		workspaceDatabase = strings.TrimSpace(c.Prometheus.WorkspaceDatabase)
		if runtimeDatabase == "" {
			runtimeDatabase = fallbackDatabase
		}
		if workspaceDatabase == "" {
			workspaceDatabase = fallbackDatabase
		}
		if c.Prometheus.TimeoutMS > 0 {
			timeout = time.Duration(c.Prometheus.TimeoutMS) * time.Millisecond
		}
		if c.Prometheus.TrendTimeoutMS > 0 {
			trendTimeout = time.Duration(c.Prometheus.TrendTimeoutMS) * time.Millisecond
		}
	}
	clientTimeout := max(timeout, trendTimeout)
	return &PrometheusLLMHealthMetrics{
		baseURL: baseURL, runtimeDatabase: runtimeDatabase, workspaceDatabase: workspaceDatabase,
		client: &http.Client{Timeout: clientTimeout}, timeout: timeout, trendTimeout: trendTimeout,
		trendCache: make(map[string]trendCacheEntry),
	}
}

func (r *PrometheusLLMHealthMetrics) queryTrend(
	ctx context.Context,
	key string,
	clone func(any) any,
	run func(context.Context) (any, error),
) (any, error) {
	if value, ok := r.cachedTrend(key); ok {
		return clone(value), nil
	}
	result := r.trendQueries.DoChan(key, func() (any, error) {
		if value, ok := r.cachedTrend(key); ok {
			return value, nil
		}
		value, err := run(context.WithoutCancel(ctx))
		if err == nil && value != nil {
			now := time.Now()
			r.trendCacheMu.Lock()
			for cachedKey, entry := range r.trendCache {
				if !now.Before(entry.expiresAt) {
					delete(r.trendCache, cachedKey)
				}
			}
			r.trendCache[key] = trendCacheEntry{value: clone(value), expiresAt: now.Add(trendCacheTTL)}
			r.trendCacheMu.Unlock()
		}
		return value, err
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case shared := <-result:
		if shared.Err != nil || shared.Val == nil {
			return shared.Val, shared.Err
		}
		return clone(shared.Val), nil
	}
}

func (r *PrometheusLLMHealthMetrics) cachedTrend(key string) (any, bool) {
	now := time.Now()
	r.trendCacheMu.Lock()
	defer r.trendCacheMu.Unlock()
	entry, ok := r.trendCache[key]
	if !ok {
		return nil, false
	}
	if !now.Before(entry.expiresAt) {
		delete(r.trendCache, key)
		return nil, false
	}
	return entry.value, true
}

func (r *PrometheusLLMHealthMetrics) Query(ctx context.Context, workspaceID int64, window biz.LLMHealthWindow) (*biz.LLMHealthRaw, error) {
	if err := r.validateBaseURL(); err != nil {
		return nil, err
	}
	selector := workspaceMetricSelector(workspaceID)
	requestSelector := selector
	requestMetricName := "tclaw_gateway_workspace_model_requests_total"
	healthMetricName := "tclaw_gateway_workspace_model_metrics_info"
	modelID := strings.TrimSpace(window.ModelID)
	if modelID != "" {
		requestSelector += `,model_id=` + strconv.Quote(modelID)
	}
	windowText := promDuration(window.To.Sub(window.From))
	bucketText := promDuration(window.Bucket)
	requestMetric := groupedUnitCounterIncrease(requestMetricName, requestSelector, "outcome", windowText)
	requestTrend := groupedUnitCounterIncrease(requestMetricName, requestSelector, "outcome", bucketText)
	healthMetric := fmt.Sprintf(`(count(%s{job="tclaw-gateway"} == 1) / count(up{job="tclaw-gateway"})) == 1`, healthMetricName)
	queryCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	var health, requests, requestSeries []promSeries
	queries := []func() error{
		func() (err error) { health, err = r.query(queryCtx, healthMetric, window.To); return err },
		func() (err error) { requests, err = r.queryWorkspace(queryCtx, requestMetric, window.To); return err },
		func() (err error) {
			requestSeries, err = r.queryWorkspaceRange(queryCtx, requestTrend, window)
			return err
		},
	}
	errCh := make(chan error, len(queries))
	var wg sync.WaitGroup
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
	if len(health) != 1 || health[0].Value != 1 {
		return nil, fmt.Errorf("gateway LLM metrics are unavailable")
	}

	out := &biz.LLMHealthRaw{}
	for _, series := range requests {
		out.Requests += series.Value
		if series.Metric["outcome"] == "success" {
			out.SuccessfulRequests += series.Value
		}
	}
	points := map[int64]*biz.LLMHealthRawPoint{}
	for _, series := range requestSeries {
		for _, sample := range series.Values {
			point := healthPoint(points, sample.Ts)
			point.Requests += sample.Value
			if series.Metric["outcome"] == "success" {
				point.SuccessfulRequests += sample.Value
			}
		}
	}
	timestamps := make([]int64, 0, len(points))
	for ts := range points {
		timestamps = append(timestamps, ts)
	}
	sort.Slice(timestamps, func(i, j int) bool { return timestamps[i] < timestamps[j] })
	for _, ts := range timestamps {
		out.Points = append(out.Points, *points[ts])
	}
	cacheSelector := selector + `,scrape_mode="pod"`
	if modelID != "" {
		cacheSelector += `,model_id=` + strconv.Quote(modelID)
	}
	cache, cacheErr := r.queryModelTokenMetrics(
		ctx,
		"tclaw_gateway_workspace_model_tokens_total",
		"tclaw_gateway_workspace_token_metrics_info",
		"tclaw_gateway_workspace_model_cache_hit_fraction_sum_total",
		"tclaw_gateway_workspace_model_cache_hit_fraction_count_total",
		"tclaw_gateway_workspace_cache_hit_metrics_info",
		"",
		"",
		cacheSelector,
		window.From,
		window.To,
		window.Bucket,
		true,
	)
	if cacheErr != nil {
		out.Cache = biz.ModelTokenRaw{DataStatus: "unavailable"}
	} else {
		out.Cache = cache
	}
	return out, nil
}

// groupedUnitCounterIncrease preserves the first event of a lazily created
// CounterVec series whose observations always use Inc(). Plain increase()
// cannot infer the implicit zero before a series' first scraped sample, so a
// one-off request otherwise appears as zero until the same label set increments
// again. Existing series continue to use increase(); each series absent at the
// matching window offset contributes exactly one initial event.
func groupedUnitCounterIncrease(metricName, selector, groupBy, window string) string {
	series := fmt.Sprintf(`%s{%s}`, metricName, selector)
	delta := fmt.Sprintf(`sum by (%s) (increase(%s[%s]))`, groupBy, series, window)
	initial := fmt.Sprintf(
		`sum by (%s) ((last_over_time(%s[%s]) unless %s offset %s) * 0 + 1)`,
		groupBy,
		series,
		window,
		series,
		window,
	)
	return fmt.Sprintf(`((%s) + (%s)) or (%s) or (%s)`, delta, initial, initial, delta)
}

func (r *PrometheusLLMHealthMetrics) QueryWorkspaceModels(ctx context.Context, workspaceID int64, window biz.ModelHealthWindow) ([]biz.ModelHealthRaw, error) {
	return r.queryModelHealth(ctx, workspaceMetricSelector(workspaceID), "", window, true, false, true, false)
}

func (r *PrometheusLLMHealthMetrics) QueryPublicModel(ctx context.Context, modelID string, window biz.ModelHealthWindow) (*biz.ModelHealthRaw, error) {
	modelID = strings.TrimSpace(modelID)
	selector := `model_id=` + strconv.Quote(modelID)
	rows, err := r.queryModelHealth(ctx, selector, modelID, window, false, true, true, true)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	bucket := window.Bucket
	if bucket <= 0 {
		bucket = 6 * time.Hour
	}
	tokens, tokenErr := r.queryModelTokenMetrics(
		ctx,
		"tclaw_gateway_llm_tokens_total",
		"tclaw_gateway_token_observation_metrics_info",
		"",
		"",
		"",
		"tclaw_gateway_llm_token_observations_total",
		"tclaw_gateway_llm_token_observation_failures_total",
		selector,
		window.From,
		window.To,
		bucket,
		false,
	)
	if tokenErr != nil {
		rows[0].Tokens = biz.ModelTokenRaw{DataStatus: "unavailable"}
	} else {
		rows[0].Tokens = tokens
	}
	return &rows[0], nil
}

func (r *PrometheusLLMHealthMetrics) QueryPublicModelSummary(ctx context.Context, modelID string, window biz.ModelHealthWindow) (*biz.ModelHealthRaw, error) {
	modelID = strings.TrimSpace(modelID)
	rows, err := r.queryModelHealth(ctx, `model_id=`+strconv.Quote(modelID), modelID, window, false, true, true, false)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

func (r *PrometheusLLMHealthMetrics) QueryPublicModelTrends(ctx context.Context, modelID string, window biz.ModelHealthWindow) (*biz.ModelHealthRaw, error) {
	modelID = strings.TrimSpace(modelID)
	rows, err := r.queryModelHealth(ctx, `model_id=`+strconv.Quote(modelID), modelID, window, false, true, false, true)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

func (r *PrometheusLLMHealthMetrics) QueryPublicModelTokens(ctx context.Context, modelID string, window biz.ModelHealthWindow) (biz.ModelTokenRaw, error) {
	modelID = strings.TrimSpace(modelID)
	bucket := window.Bucket
	if bucket <= 0 {
		bucket = 24 * time.Hour
	}
	return r.queryModelTokenMetrics(
		ctx,
		"tclaw_gateway_llm_tokens_total",
		"tclaw_gateway_token_observation_metrics_info",
		"", "", "",
		"tclaw_gateway_llm_token_observations_total",
		"tclaw_gateway_llm_token_observation_failures_total",
		`model_id=`+strconv.Quote(modelID),
		window.From, window.To, bucket, false,
	)
}

func (r *PrometheusLLMHealthMetrics) queryModelTokenMetrics(
	ctx context.Context,
	tokenMetric string,
	contractMetric string,
	cacheFractionSumMetric string,
	cacheFractionCountMetric string,
	cacheContractMetric string,
	observationMetric string,
	failureMetric string,
	selector string,
	from time.Time,
	to time.Time,
	bucket time.Duration,
	workspaceMetrics bool,
) (biz.ModelTokenRaw, error) {
	if bucket <= 0 {
		return biz.ModelTokenRaw{}, fmt.Errorf("model token bucket must be positive")
	}
	windowText := promDuration(to.Sub(from))
	bucketText := promDuration(bucket)
	summaryTokenSelector := selector
	if summaryTokenSelector != "" {
		summaryTokenSelector += ","
	}
	summaryTokenSelector += `token_type=~"input|cached_input|cache_write_5m|cache_write_1h|output|reasoning"`
	trendTokenSelector := selector
	if trendTokenSelector != "" {
		trendTokenSelector += ","
	}
	trendTokenSelector += `token_type=~"input|cached_input|cache_write_5m|cache_write_1h|output|reasoning"`
	summaryQuery := fmt.Sprintf(
		`sum by (token_type) (increase(%s{%s}[%s]))`,
		tokenMetric,
		summaryTokenSelector,
		windowText,
	)
	trendQuery := fmt.Sprintf(
		`sum by (token_type) (increase(%s{%s}[%s]))`,
		tokenMetric,
		trendTokenSelector,
		bucketText,
	)
	contractQuery := fmt.Sprintf(
		`(count(%s{job="tclaw-gateway"} == 1) / count(up{job="tclaw-gateway"})) == 1`,
		contractMetric,
	)
	incompleteQuery := fmt.Sprintf(
		`sum(increase(tclaw_gateway_token_metric_jobs_total{result=~"dropped|oversized|parse_error|missing|unsupported_schema"}[%s]))`,
		windowText,
	)
	if failureMetric != "" {
		incompleteQuery = fmt.Sprintf(
			`sum(increase(%s{%s,result=~"dropped|oversized|parse_error|missing|unsupported_schema"}[%s]))`,
			failureMetric,
			selector,
			windowText,
		)
	}
	observationSummaryQuery := ""
	observationTrendQuery := ""
	if observationMetric != "" {
		observationSummaryQuery = fmt.Sprintf(
			`sum(increase(%s{%s}[%s]))`,
			observationMetric,
			selector,
			windowText,
		)
		observationTrendQuery = fmt.Sprintf(
			`sum(increase(%s{%s}[%s]))`,
			observationMetric,
			selector,
			bucketText,
		)
	}
	cacheContractQuery := ""
	cacheFractionSumQuery := ""
	cacheFractionCountQuery := ""
	cacheFractionSumTrendQuery := ""
	cacheFractionCountTrendQuery := ""
	if cacheFractionSumMetric != "" && cacheFractionCountMetric != "" && cacheContractMetric != "" {
		cacheContractQuery = fmt.Sprintf(
			`(count(%s{job="tclaw-gateway",scrape_mode="pod"} == 1) / count(up{job="tclaw-gateway",scrape_mode="pod"})) == 1`,
			cacheContractMetric,
		)
		cacheFractionSumQuery = summedCounterIncrease(cacheFractionSumMetric, selector, windowText)
		cacheFractionCountQuery = summedCounterIncrease(cacheFractionCountMetric, selector, windowText)
		cacheFractionSumTrendQuery = summedCounterIncrease(cacheFractionSumMetric, selector, bucketText)
		cacheFractionCountTrendQuery = summedCounterIncrease(cacheFractionCountMetric, selector, bucketText)
	}
	queryCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	const (
		tokenContractResult = iota
		tokenSummaryResult
		tokenTrendResult
		incompleteResult
		observationSummaryResult
		observationTrendResult
		cacheContractResult
		cacheFractionSumResult
		cacheFractionCountResult
		cacheFractionSumTrendResult
		cacheFractionCountTrendResult
		modelTokenResultCount
	)
	results := make([][]promSeries, modelTokenResultCount)
	queryMetric := r.query
	queryMetricRange := r.queryRange
	if workspaceMetrics {
		queryMetric = r.queryWorkspace
		queryMetricRange = r.queryWorkspaceRange
	}
	queryIncomplete := queryMetric
	if failureMetric == "" {
		queryIncomplete = r.query
	}
	queries := []func() error{
		func() (err error) {
			results[tokenContractResult], err = r.query(queryCtx, contractQuery, to)
			return err
		},
		func() (err error) {
			results[tokenSummaryResult], err = queryMetric(queryCtx, summaryQuery, to)
			return err
		},
		func() (err error) {
			results[tokenTrendResult], err = queryMetricRange(queryCtx, trendQuery, biz.LLMHealthWindow{
				From: from, To: to, Bucket: bucket,
			})
			return err
		},
		func() (err error) {
			results[incompleteResult], err = queryIncomplete(queryCtx, incompleteQuery, to)
			return err
		},
	}
	if observationMetric != "" {
		queries = append(queries,
			func() (err error) {
				results[observationSummaryResult], err = queryMetric(queryCtx, observationSummaryQuery, to)
				return err
			},
			func() (err error) {
				results[observationTrendResult], err = queryMetricRange(queryCtx, observationTrendQuery, biz.LLMHealthWindow{
					From: from, To: to, Bucket: bucket,
				})
				return err
			},
		)
	}
	if cacheContractQuery != "" {
		queries = append(queries,
			func() (err error) {
				results[cacheContractResult], err = r.query(queryCtx, cacheContractQuery, to)
				return err
			},
			func() (err error) {
				results[cacheFractionSumResult], err = queryMetric(queryCtx, cacheFractionSumQuery, to)
				return err
			},
			func() (err error) {
				results[cacheFractionCountResult], err = queryMetric(queryCtx, cacheFractionCountQuery, to)
				return err
			},
			func() (err error) {
				results[cacheFractionSumTrendResult], err = queryMetricRange(queryCtx, cacheFractionSumTrendQuery, biz.LLMHealthWindow{From: from, To: to, Bucket: bucket})
				return err
			},
			func() (err error) {
				results[cacheFractionCountTrendResult], err = queryMetricRange(queryCtx, cacheFractionCountTrendQuery, biz.LLMHealthWindow{From: from, To: to, Bucket: bucket})
				return err
			},
		)
	}
	errCh := make(chan error, len(queries))
	var wg sync.WaitGroup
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
			return biz.ModelTokenRaw{}, queryErr
		}
	}
	if len(results[tokenContractResult]) != 1 || results[tokenContractResult][0].Value != 1 {
		return biz.ModelTokenRaw{DataStatus: "unavailable"}, nil
	}
	if cacheContractQuery != "" && (len(results[cacheContractResult]) != 1 || results[cacheContractResult][0].Value != 1) {
		return biz.ModelTokenRaw{DataStatus: "unavailable"}, nil
	}

	out := biz.ModelTokenRaw{}
	for _, series := range results[tokenSummaryResult] {
		addModelTokenBucket(
			&out.CachedInputTokens,
			&out.PromptTokens,
			&out.OutputTokens,
			series.Metric["token_type"],
			series.Value,
		)
	}
	for _, series := range results[observationSummaryResult] {
		out.ObservationCount += series.Value
	}
	for _, series := range results[cacheFractionSumResult] {
		out.CacheHitFractionSum += series.Value
	}
	for _, series := range results[cacheFractionCountResult] {
		out.SampledRequests += series.Value
	}
	points := map[int64]*biz.ModelTokenRawPoint{}
	pointTimestamps := map[int64]struct{}{}
	for _, series := range results[tokenTrendResult] {
		for _, sample := range series.Values {
			point := points[sample.Ts]
			if point == nil {
				point = &biz.ModelTokenRawPoint{Ts: time.Unix(sample.Ts, 0).UTC()}
				points[sample.Ts] = point
			}
			addModelTokenBucket(
				&point.CachedInputTokens,
				&point.PromptTokens,
				&point.OutputTokens,
				series.Metric["token_type"],
				sample.Value,
			)
			pointTimestamps[sample.Ts] = struct{}{}
		}
	}
	for _, series := range results[observationTrendResult] {
		for _, sample := range series.Values {
			point := points[sample.Ts]
			if point == nil {
				point = &biz.ModelTokenRawPoint{Ts: time.Unix(sample.Ts, 0).UTC()}
				points[sample.Ts] = point
			}
			point.ObservationCount += sample.Value
			pointTimestamps[sample.Ts] = struct{}{}
		}
	}
	for _, series := range results[cacheFractionSumTrendResult] {
		for _, sample := range series.Values {
			point := healthPointForModelToken(points, sample.Ts)
			point.CacheHitFractionSum += sample.Value
			pointTimestamps[sample.Ts] = struct{}{}
		}
	}
	for _, series := range results[cacheFractionCountTrendResult] {
		for _, sample := range series.Values {
			point := healthPointForModelToken(points, sample.Ts)
			point.SampledRequests += sample.Value
			pointTimestamps[sample.Ts] = struct{}{}
		}
	}
	timestamps := orderedBucketTimestamps(from, to, bucket, pointTimestamps)
	for _, ts := range timestamps {
		if points[ts] == nil {
			points[ts] = &biz.ModelTokenRawPoint{Ts: time.Unix(ts, 0).UTC()}
		}
	}
	for _, ts := range timestamps {
		out.Points = append(out.Points, *points[ts])
	}
	incomplete := 0.0
	for _, series := range results[incompleteResult] {
		incomplete += series.Value
	}
	switch {
	case incomplete > 0:
		out.DataStatus = "partial"
	case cacheContractQuery != "" && out.SampledRequests > 0:
		out.DataStatus = "complete"
	case cacheContractQuery != "":
		out.DataStatus = "empty"
	case out.PromptTokens > 0 || out.OutputTokens > 0:
		out.DataStatus = "complete"
	default:
		out.DataStatus = "empty"
	}
	return out, nil
}

func summedCounterIncrease(metricName, selector, window string) string {
	series := fmt.Sprintf(`%s{%s}`, metricName, selector)
	// A first-visible non-zero sample is ambiguous: it can be a lazily created
	// Counter or an existing exporter rediscovered after a collection/database
	// gap. Adding that sample invents a full-process delta in the latter case.
	// Prefer a possible one-event undercount to a false cumulative spike.
	return fmt.Sprintf(`sum(increase(%s[%s]))`, series, window)
}

func addModelTokenBucket(cachedInput, prompt, output *float64, tokenType string, value float64) {
	if value <= 0 {
		return
	}
	switch tokenType {
	case "cached_input":
		*cachedInput += value
		*prompt += value
	case "input", "cache_write_5m", "cache_write_1h":
		*prompt += value
	case "output", "reasoning":
		if output != nil {
			*output += value
		}
	}
}

func healthPointForModelToken(points map[int64]*biz.ModelTokenRawPoint, ts int64) *biz.ModelTokenRawPoint {
	point := points[ts]
	if point == nil {
		point = &biz.ModelTokenRawPoint{Ts: time.Unix(ts, 0).UTC()}
		points[ts] = point
	}
	return point
}

func (r *PrometheusLLMHealthMetrics) queryModelHealth(
	ctx context.Context,
	selector string,
	fixedModel string,
	window biz.ModelHealthWindow,
	groupByModel bool,
	finalModel bool,
	includeSummary bool,
	includeTrend bool,
) ([]biz.ModelHealthRaw, error) {
	if err := r.validateBaseURL(); err != nil {
		return nil, err
	}
	trendBucket := window.Bucket
	if trendBucket <= 0 {
		trendBucket = 6 * time.Hour
	}
	windowText := promDuration(window.To.Sub(window.From))
	group := "outcome"
	fallbackGroup := ""
	histogramGroup := "le"
	requestMetricName := "tclaw_gateway_workspace_model_requests_total"
	fallbackMetricName := "tclaw_gateway_workspace_model_fallback_total"
	durationMetricName := "tclaw_gateway_workspace_model_request_duration_seconds"
	firstOutputMetricName := "tclaw_gateway_workspace_model_first_output_seconds"
	contractMetricName := "tclaw_gateway_workspace_model_metrics_info"
	if groupByModel {
		group = "model_id, outcome"
		fallbackGroup = " by (model_id)"
		histogramGroup = "le, model_id"
	}
	if finalModel {
		requestMetricName = "tclaw_gateway_final_model_requests_total"
		durationMetricName = "tclaw_gateway_final_model_request_duration_seconds"
		firstOutputMetricName = "tclaw_gateway_final_model_first_output_seconds"
		contractMetricName = "tclaw_gateway_llm_metrics_info"
	}
	requestsQuery := fmt.Sprintf(`sum by (%s) (increase(%s{%s}[%s]))`, group, requestMetricName, selector, windowText)
	fallbackQuery := fmt.Sprintf(`sum%s (increase(%s{%s}[%s]))`, fallbackGroup, fallbackMetricName, selector, windowText)
	if finalModel {
		fallbackQuery = fmt.Sprintf(
			`sum(increase(%s{%s,fallback="true"}[%s]))`,
			requestMetricName,
			selector,
			windowText,
		)
	}
	quantileQuery := func(metric string, quantile float64) string {
		return fmt.Sprintf(`histogram_quantile(%g, sum by (%s) (increase(%s_bucket{%s}[%s])))`, quantile, histogramGroup, metric, selector, windowText)
	}
	contractQuery := fmt.Sprintf(
		`(count(%s{job="tclaw-gateway"} == 1) / count(up{job="tclaw-gateway"})) == 1`,
		contractMetricName,
	)
	type modelHealthResult int
	type modelHealthQuery struct {
		text           string
		isRange        bool
		allowNonFinite bool
		result         modelHealthResult
	}
	const (
		contractResult modelHealthResult = iota
		requestsResult
		fallbackResult
		fullP50Result
		fullP95Result
		firstOutputP50Result
		firstOutputP95Result
		publicFullP99Result
		publicFirstOutputP99Result
		trendOutcomesResult
		trendFullP50Result
		trendFullP95Result
		trendFullP99Result
		trendFirstOutputP50Result
		trendFirstOutputP95Result
		trendFirstOutputP99Result
	)
	queries := []modelHealthQuery{{text: contractQuery, result: contractResult}}
	if includeSummary {
		queries = append(queries,
			modelHealthQuery{text: requestsQuery, result: requestsResult},
			modelHealthQuery{text: fallbackQuery, result: fallbackResult},
			modelHealthQuery{text: quantileQuery(durationMetricName, 0.5), allowNonFinite: true, result: fullP50Result},
			modelHealthQuery{text: quantileQuery(durationMetricName, 0.95), allowNonFinite: true, result: fullP95Result},
			modelHealthQuery{text: quantileQuery(firstOutputMetricName, 0.5), allowNonFinite: true, result: firstOutputP50Result},
			modelHealthQuery{text: quantileQuery(firstOutputMetricName, 0.95), allowNonFinite: true, result: firstOutputP95Result},
		)
		if !groupByModel {
			queries = append(queries,
				modelHealthQuery{text: quantileQuery(durationMetricName, 0.99), allowNonFinite: true, result: publicFullP99Result},
				modelHealthQuery{text: quantileQuery(firstOutputMetricName, 0.99), allowNonFinite: true, result: publicFirstOutputP99Result},
			)
		}
	}
	if !groupByModel && includeTrend {
		bucketText := promDuration(trendBucket)
		trendQuantileQuery := func(metric string, quantile float64) string {
			return fmt.Sprintf(
				`histogram_quantile(%g, sum by (le) (increase(%s_bucket{%s}[%s]))) and (sum(increase(%s_count{%s}[%s])) > 0)`,
				quantile,
				metric,
				selector,
				bucketText,
				metric,
				selector,
				bucketText,
			)
		}
		queries = append(queries,
			modelHealthQuery{
				text:    fmt.Sprintf(`sum by (outcome) (increase(%s{%s}[%s]))`, requestMetricName, selector, bucketText),
				isRange: true,
				result:  trendOutcomesResult,
			},
			modelHealthQuery{
				text:           trendQuantileQuery(durationMetricName, 0.5),
				isRange:        true,
				allowNonFinite: true,
				result:         trendFullP50Result,
			},
			modelHealthQuery{
				text:           trendQuantileQuery(durationMetricName, 0.95),
				isRange:        true,
				allowNonFinite: true,
				result:         trendFullP95Result,
			},
			modelHealthQuery{
				text:           trendQuantileQuery(durationMetricName, 0.99),
				isRange:        true,
				allowNonFinite: true,
				result:         trendFullP99Result,
			},
			modelHealthQuery{
				text:           trendQuantileQuery(firstOutputMetricName, 0.5),
				isRange:        true,
				allowNonFinite: true,
				result:         trendFirstOutputP50Result,
			},
			modelHealthQuery{
				text:           trendQuantileQuery(firstOutputMetricName, 0.95),
				isRange:        true,
				allowNonFinite: true,
				result:         trendFirstOutputP95Result,
			},
			modelHealthQuery{
				text:           trendQuantileQuery(firstOutputMetricName, 0.99),
				isRange:        true,
				allowNonFinite: true,
				result:         trendFirstOutputP99Result,
			},
		)
	}
	queryCtx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	results := make([][]promSeries, trendFirstOutputP99Result+1)
	errCh := make(chan error, len(queries))
	var wg sync.WaitGroup
	for _, querySpec := range queries {
		wg.Add(1)
		go func(spec modelHealthQuery) {
			defer wg.Done()
			var err error
			if spec.isRange {
				queryRange := r.queryWorkspaceRangeWithPolicy
				if finalModel {
					queryRange = r.queryRuntimeRangeWithPolicy
				}
				results[spec.result], err = queryRange(queryCtx, spec.text, biz.LLMHealthWindow{
					From: window.From, To: window.To, Bucket: trendBucket,
				}, spec.allowNonFinite)
			} else if spec.result == contractResult {
				results[spec.result], err = r.queryRuntimeWithPolicy(queryCtx, spec.text, window.To, spec.allowNonFinite)
			} else if finalModel {
				results[spec.result], err = r.queryRuntimeWithPolicy(queryCtx, spec.text, window.To, spec.allowNonFinite)
			} else {
				results[spec.result], err = r.queryWorkspaceWithPolicy(queryCtx, spec.text, window.To, spec.allowNonFinite)
			}
			errCh <- err
		}(querySpec)
	}
	wg.Wait()
	close(errCh)
	for queryErr := range errCh {
		if queryErr != nil {
			return nil, queryErr
		}
	}
	if len(results[contractResult]) != 1 || results[contractResult][0].Value != 1 {
		return nil, fmt.Errorf("gateway workspace model metrics are unavailable")
	}
	rows := map[string]*biz.ModelHealthRaw{}
	rowFor := func(series promSeries) *biz.ModelHealthRaw {
		modelID := fixedModel
		if groupByModel {
			modelID = strings.TrimSpace(series.Metric["model_id"])
		}
		if modelID == "" {
			return nil
		}
		if rows[modelID] == nil {
			rows[modelID] = &biz.ModelHealthRaw{Model: modelID, Outcomes: map[string]float64{}}
		}
		return rows[modelID]
	}
	for _, series := range results[requestsResult] {
		if row := rowFor(series); row != nil {
			row.Outcomes[series.Metric["outcome"]] += series.Value
		}
	}
	for _, series := range results[fallbackResult] {
		if row := rowFor(series); row != nil {
			row.FallbackRequests += series.Value
		}
	}
	assignQuantile := func(seriesList []promSeries, set func(*biz.ModelHealthRaw, *float64)) {
		for _, series := range seriesList {
			if row := rowFor(series); row != nil {
				if value := quantileMilliseconds(series.Value); value != nil {
					set(row, value)
				}
			}
		}
	}
	assignQuantile(results[fullP50Result], func(row *biz.ModelHealthRaw, value *float64) { row.FullMsP50 = value })
	assignQuantile(results[fullP95Result], func(row *biz.ModelHealthRaw, value *float64) { row.FullMsP95 = value })
	assignQuantile(results[firstOutputP50Result], func(row *biz.ModelHealthRaw, value *float64) { row.FirstOutputMsP50 = value })
	assignQuantile(results[firstOutputP95Result], func(row *biz.ModelHealthRaw, value *float64) { row.FirstOutputMsP95 = value })
	if !groupByModel && includeTrend {
		assignQuantile(results[publicFullP99Result], func(row *biz.ModelHealthRaw, value *float64) { row.FullMsP99 = value })
		assignQuantile(results[publicFirstOutputP99Result], func(row *biz.ModelHealthRaw, value *float64) { row.FirstOutputMsP99 = value })
		hasTrendSamples := false
		for _, result := range results[trendOutcomesResult:] {
			hasTrendSamples = hasTrendSamples || len(result) > 0
		}
		if rows[fixedModel] == nil && hasTrendSamples {
			rows[fixedModel] = &biz.ModelHealthRaw{Model: fixedModel, Outcomes: map[string]float64{}}
		}
		if rows[fixedModel] == nil {
			return []biz.ModelHealthRaw{}, nil
		}
		trendPoints := map[int64]*biz.ModelHealthRawPoint{}
		trendTimestamps := map[int64]struct{}{}
		pointFor := func(ts int64) *biz.ModelHealthRawPoint {
			if trendPoints[ts] == nil {
				trendPoints[ts] = &biz.ModelHealthRawPoint{
					Ts: time.Unix(ts, 0).UTC(), Outcomes: map[string]float64{},
				}
			}
			trendTimestamps[ts] = struct{}{}
			return trendPoints[ts]
		}
		for _, series := range results[trendOutcomesResult] {
			for _, sample := range series.Values {
				pointFor(sample.Ts).Outcomes[series.Metric["outcome"]] += sample.Value
			}
		}
		assignPointQuantile := func(seriesList []promSeries, set func(*biz.ModelHealthRawPoint, *float64)) {
			for _, series := range seriesList {
				for _, sample := range series.Values {
					if value := quantileMilliseconds(sample.Value); value != nil {
						set(pointFor(sample.Ts), value)
					}
				}
			}
		}
		assignPointQuantile(results[trendFullP50Result], func(point *biz.ModelHealthRawPoint, value *float64) {
			point.FullMsP50 = value
		})
		assignPointQuantile(results[trendFullP95Result], func(point *biz.ModelHealthRawPoint, value *float64) {
			point.FullMsP95 = value
		})
		assignPointQuantile(results[trendFullP99Result], func(point *biz.ModelHealthRawPoint, value *float64) {
			point.FullMsP99 = value
		})
		assignPointQuantile(results[trendFirstOutputP50Result], func(point *biz.ModelHealthRawPoint, value *float64) {
			point.FirstOutputMsP50 = value
		})
		assignPointQuantile(results[trendFirstOutputP95Result], func(point *biz.ModelHealthRawPoint, value *float64) {
			point.FirstOutputMsP95 = value
		})
		assignPointQuantile(results[trendFirstOutputP99Result], func(point *biz.ModelHealthRawPoint, value *float64) {
			point.FirstOutputMsP99 = value
		})
		timestamps := orderedBucketTimestamps(window.From, window.To, trendBucket, trendTimestamps)
		for _, ts := range timestamps {
			pointFor(ts)
		}
		for _, ts := range timestamps {
			rows[fixedModel].Points = append(rows[fixedModel].Points, *trendPoints[ts])
		}
	}
	modelIDs := make([]string, 0, len(rows))
	for modelID := range rows {
		modelIDs = append(modelIDs, modelID)
	}
	sort.Strings(modelIDs)
	out := make([]biz.ModelHealthRaw, 0, len(modelIDs))
	for _, modelID := range modelIDs {
		out = append(out, *rows[modelID])
	}
	return out, nil
}

func quantileMilliseconds(seconds float64) *float64 {
	value := seconds * 1000
	if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
		return nil
	}
	return &value
}

func orderedBucketTimestamps(
	from time.Time,
	to time.Time,
	bucket time.Duration,
	observed map[int64]struct{},
) []int64 {
	for ts := from.Add(bucket).Unix(); ts <= to.Unix(); ts += int64(bucket.Seconds()) {
		observed[ts] = struct{}{}
	}
	timestamps := make([]int64, 0, len(observed))
	for ts := range observed {
		timestamps = append(timestamps, ts)
	}
	sort.Slice(timestamps, func(i, j int) bool { return timestamps[i] < timestamps[j] })
	return timestamps
}

func (r *PrometheusLLMHealthMetrics) validateBaseURL() error {
	if r.baseURL == "" {
		return fmt.Errorf("prometheus base URL is not configured")
	}
	u, err := url.Parse(r.baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("invalid prometheus base URL")
	}
	return nil
}

type promSeries struct {
	Metric map[string]string
	Value  float64
	Values []promSample
}

type promSample struct {
	Ts    int64
	Value float64
}

type promResponse struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		Result []struct {
			Metric map[string]string   `json:"metric"`
			Value  []json.RawMessage   `json:"value"`
			Values [][]json.RawMessage `json:"values"`
		} `json:"result"`
	} `json:"data"`
}

func (r *PrometheusLLMHealthMetrics) query(ctx context.Context, query string, at time.Time) ([]promSeries, error) {
	return r.queryRuntimeWithPolicy(ctx, query, at, false)
}

func (r *PrometheusLLMHealthMetrics) queryWithPolicy(
	ctx context.Context,
	query string,
	at time.Time,
	allowNonFinite bool,
) ([]promSeries, error) {
	return r.queryRuntimeWithPolicy(ctx, query, at, allowNonFinite)
}

func (r *PrometheusLLMHealthMetrics) queryRuntimeWithPolicy(
	ctx context.Context,
	query string,
	at time.Time,
	allowNonFinite bool,
) ([]promSeries, error) {
	values := url.Values{"query": {query}, "time": {strconv.FormatInt(at.Unix(), 10)}}
	return r.do(ctx, "/api/v1/query", values, allowNonFinite, r.runtimeDatabase)
}

func (r *PrometheusLLMHealthMetrics) queryWorkspace(ctx context.Context, query string, at time.Time) ([]promSeries, error) {
	return r.queryWorkspaceWithPolicy(ctx, query, at, false)
}

func (r *PrometheusLLMHealthMetrics) queryWorkspaceWithPolicy(
	ctx context.Context,
	query string,
	at time.Time,
	allowNonFinite bool,
) ([]promSeries, error) {
	values := url.Values{"query": {query}, "time": {strconv.FormatInt(at.Unix(), 10)}}
	return r.do(ctx, "/api/v1/query", values, allowNonFinite, r.workspaceDatabase)
}

func (r *PrometheusLLMHealthMetrics) queryRange(ctx context.Context, query string, window biz.LLMHealthWindow) ([]promSeries, error) {
	return r.queryRuntimeRangeWithPolicy(ctx, query, window, false)
}

func (r *PrometheusLLMHealthMetrics) queryRangeWithPolicy(
	ctx context.Context,
	query string,
	window biz.LLMHealthWindow,
	allowNonFinite bool,
) ([]promSeries, error) {
	return r.queryRuntimeRangeWithPolicy(ctx, query, window, allowNonFinite)
}

func (r *PrometheusLLMHealthMetrics) queryRuntimeRangeWithPolicy(
	ctx context.Context,
	query string,
	window biz.LLMHealthWindow,
	allowNonFinite bool,
) ([]promSeries, error) {
	values := url.Values{
		"query": {query}, "start": {strconv.FormatInt(window.From.Add(window.Bucket).Unix(), 10)},
		"end": {strconv.FormatInt(window.To.Unix(), 10)}, "step": {strconv.FormatInt(int64(window.Bucket.Seconds()), 10)},
	}
	return r.do(ctx, "/api/v1/query_range", values, allowNonFinite, r.runtimeDatabase)
}

func (r *PrometheusLLMHealthMetrics) queryWorkspaceRange(ctx context.Context, query string, window biz.LLMHealthWindow) ([]promSeries, error) {
	return r.queryWorkspaceRangeWithPolicy(ctx, query, window, false)
}

func (r *PrometheusLLMHealthMetrics) queryWorkspaceRangeWithPolicy(
	ctx context.Context,
	query string,
	window biz.LLMHealthWindow,
	allowNonFinite bool,
) ([]promSeries, error) {
	values := url.Values{
		"query": {query}, "start": {strconv.FormatInt(window.From.Add(window.Bucket).Unix(), 10)},
		"end": {strconv.FormatInt(window.To.Unix(), 10)}, "step": {strconv.FormatInt(int64(window.Bucket.Seconds()), 10)},
	}
	return r.do(ctx, "/api/v1/query_range", values, allowNonFinite, r.workspaceDatabase)
}

func (r *PrometheusLLMHealthMetrics) do(
	ctx context.Context,
	path string,
	values url.Values,
	allowNonFinite bool,
	database string,
) ([]promSeries, error) {
	if database != "" {
		values.Set("db", database)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.baseURL+path+"?"+values.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("prometheus returned HTTP %d", resp.StatusCode)
	}
	var payload promResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, prometheusResponseLimit)).Decode(&payload); err != nil {
		return nil, fmt.Errorf("decode prometheus response: %w", err)
	}
	if payload.Status != "success" {
		return nil, fmt.Errorf("prometheus query failed")
	}
	out := make([]promSeries, 0, len(payload.Data.Result))
	for _, item := range payload.Data.Result {
		series := promSeries{Metric: item.Metric}
		if len(item.Value) == 2 {
			_, series.Value, err = parsePromSampleWithPolicy(item.Value, allowNonFinite)
			if err != nil {
				return nil, err
			}
		}
		for _, value := range item.Values {
			ts, number, parseErr := parsePromSampleWithPolicy(value, allowNonFinite)
			if parseErr != nil {
				return nil, parseErr
			}
			series.Values = append(series.Values, promSample{Ts: ts, Value: number})
		}
		out = append(out, series)
	}
	return out, nil
}

func parsePromSampleWithPolicy(
	raw []json.RawMessage,
	allowNonFinite bool,
) (int64, float64, error) {
	if len(raw) != 2 {
		return 0, 0, fmt.Errorf("invalid prometheus sample")
	}
	var ts float64
	var value string
	if err := json.Unmarshal(raw[0], &ts); err != nil {
		return 0, 0, fmt.Errorf("invalid prometheus timestamp")
	}
	if err := json.Unmarshal(raw[1], &value); err != nil {
		return 0, 0, fmt.Errorf("invalid prometheus value")
	}
	number, err := strconv.ParseFloat(value, 64)
	if err != nil || (!allowNonFinite && (math.IsNaN(number) || math.IsInf(number, 0))) {
		return 0, 0, fmt.Errorf("invalid prometheus number")
	}
	return int64(ts), number, nil
}

func healthPoint(points map[int64]*biz.LLMHealthRawPoint, ts int64) *biz.LLMHealthRawPoint {
	if points[ts] == nil {
		points[ts] = &biz.LLMHealthRawPoint{Ts: time.Unix(ts, 0).UTC()}
	}
	return points[ts]
}

func promDuration(value time.Duration) string {
	seconds := int64(value.Seconds())
	if seconds%(24*60*60) == 0 {
		return fmt.Sprintf("%dd", seconds/(24*60*60))
	}
	if seconds%(60*60) == 0 {
		return fmt.Sprintf("%dh", seconds/(60*60))
	}
	if seconds%60 == 0 {
		return fmt.Sprintf("%dm", seconds/60)
	}
	return fmt.Sprintf("%ds", seconds)
}
