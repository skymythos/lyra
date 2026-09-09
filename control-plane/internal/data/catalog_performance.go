package data

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

type catalogPerformanceRepo struct {
	metrics biz.CatalogPerformanceMetricsPort
}

// NewCatalogPerformanceRepo builds the anonymized model-performance reader.
func NewCatalogPerformanceRepo(metrics biz.CatalogPerformanceMetricsPort) biz.CatalogPerformanceRepo {
	return &catalogPerformanceRepo{metrics: metrics}
}

func (r *catalogPerformanceRepo) ForModel(ctx context.Context, slug string, from, to time.Time) (*biz.CatalogPerformance, error) {
	var summary *biz.CatalogPerformanceSummary
	var tokens *biz.CatalogPerformanceTokens
	var trends *biz.CatalogPerformanceTrends
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		summary, _ = r.Summary(ctx, slug, from, to)
	}()
	go func() {
		defer wg.Done()
		tokens, _ = r.Tokens(ctx, slug, from, to)
	}()
	go func() {
		defer wg.Done()
		trends, _ = r.Trends(ctx, slug, from, to)
	}()
	wg.Wait()
	performance := &biz.CatalogPerformance{
		DataStatus: summary.DataStatus, SampleSize: summary.SampleSize,
		ObservedRequests: summary.ObservedRequests, EligibleRequests: summary.EligibleRequests,
		SuccessfulRequests: summary.SuccessfulRequests, FallbackRequests: summary.FallbackRequests,
		SuccessRatePercent: summary.SuccessRatePercent,
		FirstOutputMsP50:   summary.FirstOutputMsP50, FirstOutputMsP95: summary.FirstOutputMsP95, FirstOutputMsP99: summary.FirstOutputMsP99,
		FullP50Ms: summary.FullP50Ms, FullP95Ms: summary.FullP95Ms, FullP99Ms: summary.FullP99Ms,
		TokenDataStatus: tokens.DataStatus, EstimatedInputTokens: tokens.EstimatedInputTokens,
		EstimatedOutputTokens: tokens.EstimatedOutputTokens, EstimatedTotalTokens: tokens.EstimatedTotalTokens,
		Points: make([]biz.CatalogPerformancePoint, 0, len(trends.Points)), Cache: tokens.Cache,
	}
	for _, point := range trends.Points {
		performance.Points = append(performance.Points, biz.CatalogPerformancePoint{
			Ts: point.Ts, ObservedRequests: point.ObservedRequests, SuccessfulRequests: point.SuccessfulRequests,
			SuccessRatePercent: point.SuccessRatePercent,
			FirstOutputMsP50:   point.FirstOutputMsP50, FirstOutputMsP95: point.FirstOutputMsP95, FirstOutputMsP99: point.FirstOutputMsP99,
			FullP50Ms: point.FullP50Ms, FullP95Ms: point.FullP95Ms, FullP99Ms: point.FullP99Ms,
		})
	}
	tokenPoints := make(map[int64]biz.CatalogTokenPoint, len(tokens.Points))
	for _, point := range tokens.Points {
		tokenPoints[point.Ts.Unix()] = point
	}
	for index := range performance.Points {
		if point, ok := tokenPoints[performance.Points[index].Ts.Unix()]; ok {
			performance.Points[index].EstimatedInputTokens = point.EstimatedInputTokens
			performance.Points[index].EstimatedOutputTokens = point.EstimatedOutputTokens
			performance.Points[index].EstimatedTotalTokens = point.EstimatedTotalTokens
		}
	}
	return performance, nil
}

func (r *catalogPerformanceRepo) Summary(ctx context.Context, slug string, from, to time.Time) (*biz.CatalogPerformanceSummary, error) {
	if r.metrics == nil {
		return unavailablePerformanceSummary(), nil
	}
	raw, err := r.metrics.QueryPublicModelSummary(ctx, slug, performanceWindow(from, to))
	if err != nil {
		return unavailablePerformanceSummary(), nil
	}
	if raw == nil {
		return &biz.CatalogPerformanceSummary{DataStatus: "empty"}, nil
	}
	observed, eligible, successful, successRate := raw.Counts()
	return &biz.CatalogPerformanceSummary{
		DataStatus: "complete", SampleSize: int64(observed + 0.5), ObservedRequests: int64(observed + 0.5),
		EligibleRequests: int64(eligible + 0.5), SuccessfulRequests: int64(successful + 0.5),
		FallbackRequests: int64(raw.FallbackRequests + 0.5), SuccessRatePercent: successRate,
		FirstOutputMsP50: raw.FirstOutputMsP50, FirstOutputMsP95: raw.FirstOutputMsP95, FirstOutputMsP99: raw.FirstOutputMsP99,
		FullP50Ms: raw.FullMsP50, FullP95Ms: raw.FullMsP95, FullP99Ms: raw.FullMsP99,
	}, nil
}

func (r *catalogPerformanceRepo) Tokens(ctx context.Context, slug string, from, to time.Time) (*biz.CatalogPerformanceTokens, error) {
	if r.metrics == nil {
		return unavailablePerformanceTokens(), nil
	}
	raw, err := r.metrics.QueryPublicModelTokens(ctx, slug, performanceWindow(from, to))
	if err != nil {
		return unavailablePerformanceTokens(), nil
	}
	status := raw.DataStatus
	if status == "" {
		status = "empty"
	}
	cache := biz.CacheTokenMetricsFromRaw(raw)
	inputTokens := roundedTokenEstimate(raw.PromptTokens)
	outputTokens := roundedTokenEstimate(raw.OutputTokens)
	totalTokens := saturatingTokenTotal(inputTokens, outputTokens)
	if raw.ObservationCount < 20 && totalTokens > 0 && (cache.DataStatus == "complete" || cache.DataStatus == "partial") {
		cache = biz.CacheTokenMetrics{DataStatus: "insufficient", Points: []biz.CacheTokenPoint{}}
		status = "insufficient"
		inputTokens, outputTokens, totalTokens = 0, 0, 0
	}
	out := &biz.CatalogPerformanceTokens{DataStatus: status, Points: []biz.CatalogTokenPoint{}, Cache: cache}
	if (status == "complete" || status == "partial") && totalTokens > 0 {
		out.EstimatedInputTokens = &inputTokens
		out.EstimatedOutputTokens = &outputTokens
		out.EstimatedTotalTokens = &totalTokens
	}
	for _, point := range raw.Points {
		converted := biz.CatalogTokenPoint{Ts: point.Ts}
		if status == "complete" && point.ObservationCount >= 20 {
			pointInput := roundedTokenEstimate(point.PromptTokens)
			pointOutput := roundedTokenEstimate(point.OutputTokens)
			pointTotal := saturatingTokenTotal(pointInput, pointOutput)
			converted.EstimatedInputTokens = &pointInput
			converted.EstimatedOutputTokens = &pointOutput
			converted.EstimatedTotalTokens = &pointTotal
		}
		out.Points = append(out.Points, converted)
	}
	return out, nil
}

func (r *catalogPerformanceRepo) Trends(ctx context.Context, slug string, from, to time.Time) (*biz.CatalogPerformanceTrends, error) {
	out := &biz.CatalogPerformanceTrends{BucketSeconds: 86400, Points: []biz.CatalogPerformanceTrendPoint{}}
	if r.metrics == nil {
		out.DataStatus = "unavailable"
		return out, nil
	}
	raw, err := r.metrics.QueryPublicModelTrends(ctx, slug, performanceWindow(from, to))
	if err != nil {
		out.DataStatus = "unavailable"
		return out, nil
	}
	if raw == nil {
		out.DataStatus = "empty"
		return out, nil
	}
	out.DataStatus = "complete"
	for _, point := range raw.Points {
		observed, _, successful, successRate := point.Counts()
		out.Points = append(out.Points, biz.CatalogPerformanceTrendPoint{
			Ts: point.Ts, ObservedRequests: int64(observed + 0.5), SuccessfulRequests: int64(successful + 0.5),
			SuccessRatePercent: successRate,
			FirstOutputMsP50:   point.FirstOutputMsP50, FirstOutputMsP95: point.FirstOutputMsP95, FirstOutputMsP99: point.FirstOutputMsP99,
			FullP50Ms: point.FullMsP50, FullP95Ms: point.FullMsP95, FullP99Ms: point.FullMsP99,
		})
	}
	return out, nil
}

func performanceWindow(from, to time.Time) biz.ModelHealthWindow {
	return biz.ModelHealthWindow{From: from.UTC(), To: to.UTC(), Bucket: 24 * time.Hour}
}

func unavailablePerformanceSummary() *biz.CatalogPerformanceSummary {
	return &biz.CatalogPerformanceSummary{DataStatus: "unavailable"}
}

func unavailablePerformanceTokens() *biz.CatalogPerformanceTokens {
	return &biz.CatalogPerformanceTokens{DataStatus: "unavailable", Points: []biz.CatalogTokenPoint{}, Cache: biz.CacheTokenMetrics{DataStatus: "unavailable", Points: []biz.CacheTokenPoint{}}}
}

func roundedTokenEstimate(value float64) int64 {
	if value <= 0 || math.IsNaN(value) {
		return 0
	}
	if value >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(value + 0.5)
}

func saturatingTokenTotal(inputTokens, outputTokens int64) int64 {
	if inputTokens > math.MaxInt64-outputTokens {
		return math.MaxInt64
	}
	return inputTokens + outputTokens
}
