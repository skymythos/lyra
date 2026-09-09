package biz

import (
	"context"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// UsageRange is a resolved time window for a usage query.
type UsageRange struct {
	From  time.Time
	To    time.Time
	Scope AnalyticsScopeInput
}

// UsageSummary is the aggregate KPI block (§7.1).
type UsageSummary struct {
	Requests             int64
	InputTokens          int64
	OutputTokens         int64
	CostUsdCents         int64
	CostUSD              float64
	CostUSDExact         string
	FallbackRequestCount int64
	From                 time.Time
	To                   time.Time
}

// TrendPoint is a single bucket in the trend series (§7.2).
type TrendPoint struct {
	Ts    time.Time
	Value float64
	// ValueExact is populated for monetary series. Value remains a
	// compatibility projection for existing chart clients.
	ValueExact string
}

// SplitRow is one grouped row of the cost/request split (§7.3).
type SplitRow struct {
	ID                 string
	Label              string
	Subtitle           string
	InputTokens        int64
	OutputTokens       int64
	CachedTokens       int64
	CacheWrite5mTokens int64
	CacheWrite1hTokens int64
	CostUsdCents       int64
	CostUSD            float64
	CostUSDExact       string
	Requests           int64
}

// ModelMetric is a per-model performance row (§7.4).
type ModelMetric struct {
	Model              string
	Requests           int64
	FirstTokenMsP50    float64
	FirstTokenMsP95    float64
	FullP50Ms          float64
	FullP95Ms          float64
	SuccessRatePercent float64
	InputTokens        int64
	OutputTokens       int64
	CachedTokens       int64
	CacheWrite5mTokens int64
	CacheWrite1hTokens int64
	CostUsdCents       int64
	CostUSD            float64
	CostUSDExact       string
	Health             *ModelHealth
}

type ModelHealthWindow struct {
	From   time.Time
	To     time.Time
	Bucket time.Duration
}

type ModelHealthRaw struct {
	Model            string
	Outcomes         map[string]float64
	FallbackRequests float64
	FirstOutputMsP50 *float64
	FirstOutputMsP95 *float64
	FirstOutputMsP99 *float64
	FullMsP50        *float64
	FullMsP95        *float64
	FullMsP99        *float64
	Points           []ModelHealthRawPoint
	Tokens           ModelTokenRaw
}

type ModelHealthRawPoint struct {
	Ts               time.Time
	Outcomes         map[string]float64
	FirstOutputMsP50 *float64
	FirstOutputMsP95 *float64
	FirstOutputMsP99 *float64
	FullMsP50        *float64
	FullMsP95        *float64
	FullMsP99        *float64
}

// Counts applies the single availability denominator shared by Workspace and
// public model scenes. Product limits and client cancellations are observable
// requests, but they do not measure model availability.
func (r ModelHealthRaw) Counts() (observed, eligible, successful float64, successRate *float64) {
	return countModelOutcomes(r.Outcomes)
}

func (r ModelHealthRawPoint) Counts() (observed, eligible, successful float64, successRate *float64) {
	return countModelOutcomes(r.Outcomes)
}

func countModelOutcomes(outcomes map[string]float64) (observed, eligible, successful float64, successRate *float64) {
	for outcome, count := range outcomes {
		observed += count
		if outcome != "limited" && outcome != "cancelled_by_client" {
			eligible += count
		}
		if outcome == "success" {
			successful += count
		}
	}
	successRate = percentFloatValue(successful, eligible)
	return
}

type ModelHealth struct {
	ObservedRequests   int64
	EligibleRequests   int64
	SuccessfulRequests int64
	SuccessRatePercent *float64
	FallbackRequests   int64
	FirstOutputMsP50   *float64
	FirstOutputMsP95   *float64
	FullMsP50          *float64
	FullMsP95          *float64
}

type ModelMetricsResult struct {
	Items            []ModelMetric
	DataStatus       string
	UsageDataStatus  string
	HealthDataStatus string
	HealthScope      string
	ObservedFrom     *time.Time
	ObservedTo       *time.Time
}

type ModelHealthMetricsPort interface {
	QueryWorkspaceModels(ctx context.Context, workspaceID int64, window ModelHealthWindow) ([]ModelHealthRaw, error)
	QueryPublicModel(ctx context.Context, modelID string, window ModelHealthWindow) (*ModelHealthRaw, error)
}

// CatalogPerformanceMetricsPort exposes the three independently refreshable
// public model-performance query families.
type CatalogPerformanceMetricsPort interface {
	QueryPublicModelSummary(ctx context.Context, modelID string, window ModelHealthWindow) (*ModelHealthRaw, error)
	QueryPublicModelTrends(ctx context.Context, modelID string, window ModelHealthWindow) (*ModelHealthRaw, error)
	QueryPublicModelTokens(ctx context.Context, modelID string, window ModelHealthWindow) (ModelTokenRaw, error)
}

// UsageRepo is the analytics-read port for Workspace-specific Usage records.
type UsageRepo interface {
	Summary(ctx context.Context, workspaceID int64, memberID *int64, r UsageRange) (*UsageSummary, error)
	Trend(ctx context.Context, workspaceID int64, memberID *int64, r UsageRange, bucket, metric string) ([]TrendPoint, error)
	Split(ctx context.Context, workspaceID int64, memberID *int64, r UsageRange, groupBy, query string, offset, limit int) ([]SplitRow, float64, string, int64, error)
	ModelMetrics(ctx context.Context, workspaceID int64, memberID *int64, r UsageRange) ([]ModelMetric, error)
}

// UsageUsecase serves the usage analytics surface (§7).
type UsageUsecase struct {
	repo   UsageRepo
	ws     *WorkspaceUsecase
	health ModelHealthMetricsPort
	log    *log.Helper
}

// NewUsageUsecase constructs the usage usecase.
func NewUsageUsecase(repo UsageRepo, ws *WorkspaceUsecase, health ModelHealthMetricsPort, logger log.Logger) *UsageUsecase {
	return &UsageUsecase{repo: repo, ws: ws, health: health, log: log.NewHelper(logger)}
}

// ResolveRange maps a range keyword to a UTC window. New clients send exact
// RFC3339 instants; date-only boundaries remain a compatibility alias and are
// normalized to an exclusive UTC day boundary.
func ResolveRange(rangeKey string, from, to string) (UsageRange, error) {
	now := time.Now().UTC()
	switch rangeKey {
	case "1h":
		return UsageRange{From: now.Add(-time.Hour), To: now}, nil
	case "1d":
		return UsageRange{From: now.Add(-24 * time.Hour), To: now}, nil
	case "7d":
		return UsageRange{From: now.AddDate(0, 0, -7), To: now}, nil
	case "30d":
		return UsageRange{From: now.AddDate(0, 0, -30), To: now}, nil
	case "month":
		start := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
		return UsageRange{From: start, To: now}, nil
	case "custom":
		f, fromDateOnly, ferr := parseUsageRangeBoundary(from)
		t, toDateOnly, terr := parseUsageRangeBoundary(to)
		if ferr != nil || terr != nil {
			return UsageRange{}, apierr.New(apierr.ValidationFailed, "custom range requires RFC3339 or YYYY-MM-DD from/to")
		}
		if fromDateOnly != toDateOnly {
			return UsageRange{}, apierr.New(apierr.ValidationFailed, "custom range boundaries must use the same format")
		}
		if toDateOnly {
			t = t.Add(24 * time.Hour)
		}
		validFrom, validTo, err := ValidateTimeRange(f, t, 30*24*time.Hour)
		return UsageRange{From: validFrom, To: validTo}, err
	default:
		return UsageRange{}, apierr.New(apierr.ValidationFailed, "invalid range")
	}
}

func parseUsageRangeBoundary(value string) (time.Time, bool, error) {
	if parsed, err := time.Parse(time.RFC3339, value); err == nil {
		return parsed.UTC(), false, nil
	}
	parsed, err := time.Parse("2006-01-02", value)
	return parsed.UTC(), true, err
}

// Summary returns range KPIs (§7.1).
func (uc *UsageUsecase) Summary(ctx context.Context, userID, workspaceID int64, r UsageRange) (*UsageSummary, error) {
	memberID, err := uc.ws.ResolveAnalyticsMemberScope(ctx, userID, workspaceID, r.Scope)
	if err != nil {
		return nil, err
	}
	return uc.repo.Summary(ctx, workspaceID, memberID, r)
}

func memberScope(access *WorkspaceAccess) *int64 {
	if access != nil && access.Role == RoleMember {
		id := access.MemberID
		return &id
	}
	return nil
}

const maxUsageTrendBuckets = 4096

func trendBucket(timestamp time.Time, bucket string) (time.Time, time.Duration, bool) {
	timestamp = timestamp.UTC()
	switch bucket {
	case "hour":
		return timestamp.Truncate(time.Hour), time.Hour, true
	case "day":
		return time.Date(timestamp.Year(), timestamp.Month(), timestamp.Day(), 0, 0, 0, 0, time.UTC), 24 * time.Hour, true
	case "week":
		day := time.Date(timestamp.Year(), timestamp.Month(), timestamp.Day(), 0, 0, 0, 0, time.UTC)
		daysSinceMonday := (int(day.Weekday()) + 6) % 7
		return day.AddDate(0, 0, -daysSinceMonday), 7 * 24 * time.Hour, true
	default:
		return time.Time{}, 0, false
	}
}

func completeTrendPoints(points []TrendPoint, r UsageRange, bucket, metric string) []TrendPoint {
	if !r.To.After(r.From) {
		return points
	}
	first, step, validBucket := trendBucket(r.From, bucket)
	last, _, _ := trendBucket(r.To.Add(-time.Nanosecond), bucket)
	if !validBucket || last.Before(first) {
		return points
	}

	pointsByBucket := make(map[time.Time]TrendPoint, len(points))
	for _, point := range points {
		key, _, valid := trendBucket(point.Ts, bucket)
		if valid && !key.Before(first) && !key.After(last) {
			point.Ts = key
			pointsByBucket[key] = point
		}
	}

	completed := make([]TrendPoint, 0, len(pointsByBucket))
	for timestamp := first; !timestamp.After(last); timestamp = timestamp.Add(step) {
		if len(completed) >= maxUsageTrendBuckets {
			return points
		}
		if point, ok := pointsByBucket[timestamp]; ok {
			completed = append(completed, point)
			continue
		}
		point := TrendPoint{Ts: timestamp}
		if metric == "cost_usd" {
			point.ValueExact = "0"
		}
		completed = append(completed, point)
	}
	return completed
}

// Trend returns a bucketed series (§7.2).
func (uc *UsageUsecase) Trend(ctx context.Context, userID, workspaceID int64, r UsageRange, bucket, metric string) ([]TrendPoint, string, error) {
	memberID, err := uc.ws.ResolveAnalyticsMemberScope(ctx, userID, workspaceID, r.Scope)
	if err != nil {
		return nil, "", err
	}
	if _, _, valid := trendBucket(r.From, bucket); !valid {
		return nil, "", apierr.New(apierr.ValidationFailed, "invalid bucket")
	}
	unit := "USD"
	switch metric {
	case "cost_usd":
		unit = "USD"
	case "requests", "input_tokens", "output_tokens":
		unit = "count"
	default:
		return nil, "", apierr.New(apierr.ValidationFailed, "invalid metric")
	}
	points, err := uc.repo.Trend(ctx, workspaceID, memberID, r, bucket, metric)
	if err != nil {
		return nil, unit, err
	}
	return completeTrendPoints(points, r, bucket, metric), unit, nil
}

// Split returns grouped cost/requests (§7.3).
func (uc *UsageUsecase) Split(ctx context.Context, userID, workspaceID int64, r UsageRange, groupBy, query string, offset, limit int) ([]SplitRow, float64, string, int64, error) {
	memberID, err := uc.ws.ResolveAnalyticsMemberScope(ctx, userID, workspaceID, r.Scope)
	if err != nil {
		return nil, 0, "", 0, err
	}
	switch groupBy {
	case "member", "key", "model":
	default:
		return nil, 0, "", 0, apierr.New(apierr.ValidationFailed, "invalid group_by")
	}
	if limit <= 0 {
		limit = 20
	}
	rows, totalCost, totalCostExact, total, err := uc.repo.Split(
		ctx, workspaceID, memberID, r, groupBy, strings.TrimSpace(query), offset, limit,
	)
	if err != nil {
		return nil, 0, "", 0, err
	}
	return rows, totalCost, totalCostExact, total, nil
}

// ModelMetrics returns per-model performance (§7.4). Range capped to 30 days
// since percentile_cont runs over raw request-level Usage records.
func (uc *UsageUsecase) ModelMetrics(ctx context.Context, userID, workspaceID int64, r UsageRange) (*ModelMetricsResult, error) {
	access, err := uc.ws.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	if r.To.Sub(r.From) > 31*24*time.Hour {
		return nil, apierr.New(apierr.ValidationFailed, "range too large for model metrics").
			WithDetails(map[string]any{"max_range": "30d"})
	}
	memberID, err := uc.ws.ResolveAnalyticsMemberScope(ctx, userID, workspaceID, r.Scope)
	if err != nil {
		return nil, err
	}
	items, err := uc.repo.ModelMetrics(ctx, workspaceID, memberID, r)
	if err != nil {
		return nil, err
	}
	result := &ModelMetricsResult{
		Items: items, DataStatus: "complete", UsageDataStatus: "complete",
		HealthDataStatus: "unavailable", HealthScope: "none",
	}
	if len(items) == 0 {
		result.DataStatus = "empty"
		result.UsageDataStatus = "empty"
	}
	allowed, err := uc.ws.CanViewWorkspaceHealth(ctx, workspaceID, access)
	if err != nil {
		return nil, err
	}
	if !allowed || uc.health == nil {
		return result, nil
	}
	result.HealthScope = "workspace"
	window := ModelHealthWindow{From: r.From.UTC(), To: r.To.UTC()}
	partialWindow := false
	if minimum := window.To.Add(-7 * 24 * time.Hour); window.From.Before(minimum) {
		window.From = minimum
		partialWindow = true
	}
	result.ObservedFrom, result.ObservedTo = &window.From, &window.To
	healthRows, healthErr := uc.health.QueryWorkspaceModels(ctx, workspaceID, window)
	if healthErr != nil {
		uc.log.Warnw("msg", "query workspace model health failed", "workspace_id", workspaceID, "err", healthErr)
		if len(items) > 0 {
			result.DataStatus = "partial"
		} else {
			result.DataStatus = "unavailable"
		}
		return result, nil
	}
	if len(healthRows) == 0 {
		result.HealthDataStatus = "empty"
		if len(items) == 0 {
			result.DataStatus = "empty"
		}
		if partialWindow {
			result.DataStatus = "partial"
			result.HealthDataStatus = "partial"
		}
		return result, nil
	}
	result.HealthDataStatus = "complete"
	if partialWindow {
		result.DataStatus = "partial"
		result.HealthDataStatus = "partial"
	}
	result.Items = mergeModelHealth(items, healthRows)
	if result.DataStatus == "empty" {
		result.DataStatus = "complete"
	}
	if partialWindow {
		result.DataStatus = "partial"
	}
	return result, nil
}

func mergeModelHealth(usageItems []ModelMetric, healthRows []ModelHealthRaw) []ModelMetric {
	index := make(map[string]int, len(usageItems)+len(healthRows))
	out := append([]ModelMetric(nil), usageItems...)
	for i := range out {
		index[out[i].Model] = i
	}
	for _, raw := range healthRows {
		i, ok := index[raw.Model]
		if !ok {
			i = len(out)
			index[raw.Model] = i
			out = append(out, ModelMetric{Model: raw.Model})
		}
		observed, eligible, successful, successRate := raw.Counts()
		health := &ModelHealth{
			ObservedRequests: roundedCount(observed), EligibleRequests: roundedCount(eligible),
			SuccessfulRequests: roundedCount(successful), FallbackRequests: roundedCount(raw.FallbackRequests),
			FirstOutputMsP50: raw.FirstOutputMsP50, FirstOutputMsP95: raw.FirstOutputMsP95,
			FullMsP50: raw.FullMsP50, FullMsP95: raw.FullMsP95,
		}
		health.SuccessRatePercent = successRate
		out[i].Health = health
	}
	return out
}
