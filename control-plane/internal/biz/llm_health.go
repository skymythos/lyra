package biz

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// ErrMetricsNotConfigured identifies a missing metrics backend configuration.
// Callers can distinguish this setup state from a transient query failure.
var ErrMetricsNotConfigured = errors.New("metrics backend is not configured")

// LLMHealthWindow is the scene query sent to the Prometheus adapter.
// Clients choose Key and may preserve an exact matching rolling range; Platform owns the bucket.
type LLMHealthWindow struct {
	Key     string
	From    time.Time
	To      time.Time
	Bucket  time.Duration
	ModelID string
}

type LLMHealthLimitCount struct {
	Type        string
	Count       float64
	RatePercent float64
}

type ModelTokenRawPoint struct {
	Ts                  time.Time
	CachedInputTokens   float64
	PromptTokens        float64
	OutputTokens        float64
	ObservationCount    float64
	CacheHitFractionSum float64
	SampledRequests     float64
}

type ModelTokenRaw struct {
	DataStatus          string
	CachedInputTokens   float64
	PromptTokens        float64
	OutputTokens        float64
	ObservationCount    float64
	CacheHitFractionSum float64
	SampledRequests     float64
	Points              []ModelTokenRawPoint
}

type CacheTokenPoint struct {
	Ts                    time.Time `json:"ts"`
	CachedInputTokens     int64     `json:"cached_input_tokens"`
	PromptTokens          int64     `json:"prompt_tokens"`
	AverageHitRatePercent *float64  `json:"average_hit_rate_percent"`
	SampledRequests       int64     `json:"sampled_requests"`
}

type CacheTokenMetrics struct {
	DataStatus            string            `json:"data_status"`
	CachedInputTokens     int64             `json:"cached_input_tokens"`
	PromptTokens          int64             `json:"prompt_tokens"`
	AverageHitRatePercent *float64          `json:"average_hit_rate_percent"`
	SampledRequests       int64             `json:"sampled_requests"`
	Points                []CacheTokenPoint `json:"points"`
}

func CacheTokenMetricsFromRaw(raw ModelTokenRaw) CacheTokenMetrics {
	status := strings.TrimSpace(raw.DataStatus)
	if status == "" {
		status = "empty"
	}
	out := CacheTokenMetrics{
		DataStatus:            status,
		CachedInputTokens:     roundedCount(raw.CachedInputTokens),
		PromptTokens:          roundedCount(raw.PromptTokens),
		AverageHitRatePercent: percentFloatValue(raw.CacheHitFractionSum, raw.SampledRequests),
		SampledRequests:       roundedCount(raw.SampledRequests),
		Points:                make([]CacheTokenPoint, 0, len(raw.Points)),
	}
	for _, point := range raw.Points {
		out.Points = append(out.Points, CacheTokenPoint{
			Ts: point.Ts, CachedInputTokens: roundedCount(point.CachedInputTokens),
			PromptTokens:          roundedCount(point.PromptTokens),
			AverageHitRatePercent: percentFloatValue(point.CacheHitFractionSum, point.SampledRequests),
			SampledRequests:       roundedCount(point.SampledRequests),
		})
	}
	return out
}

type LLMHealthRawPoint struct {
	Ts                 time.Time
	Requests           float64
	SuccessfulRequests float64
}

type LLMHealthRaw struct {
	Requests           float64
	SuccessfulRequests float64
	Points             []LLMHealthRawPoint
	Cache              ModelTokenRaw
}

type LLMHealthPoint struct {
	Ts                 time.Time
	Requests           int64
	SuccessfulRequests int64
	SuccessRatePercent *float64
}

type LLMHealth struct {
	Requests           int64
	SuccessfulRequests int64
	SuccessRatePercent float64
	Points             []LLMHealthPoint
	Range              string
	From               time.Time
	To                 time.Time
	Bucket             time.Duration
	DataStatus         string
	SampledAt          time.Time
	Cache              CacheTokenMetrics
}

type LLMHealthMetricsPort interface {
	Query(ctx context.Context, workspaceID int64, window LLMHealthWindow) (*LLMHealthRaw, error)
}

type LLMHealthUsecase struct {
	metrics LLMHealthMetricsPort
	ws      *WorkspaceUsecase
	log     *log.Helper
	now     func() time.Time
}

func NewLLMHealthUsecase(metrics LLMHealthMetricsPort, ws *WorkspaceUsecase, logger log.Logger) *LLMHealthUsecase {
	return &LLMHealthUsecase{metrics: metrics, ws: ws, log: log.NewHelper(logger), now: func() time.Time { return time.Now().UTC() }}
}

func (uc *LLMHealthUsecase) Get(ctx context.Context, userID, workspaceID int64, rangeKey, from, to string) (*LLMHealth, error) {
	return uc.GetForModel(ctx, userID, workspaceID, rangeKey, from, to, "")
}

func (uc *LLMHealthUsecase) GetForModel(ctx context.Context, userID, workspaceID int64, rangeKey, from, to, modelID string) (*LLMHealth, error) {
	access, err := uc.ws.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	allowed, err := uc.ws.CanViewWorkspaceHealth(ctx, workspaceID, access)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, apierr.New(apierr.PermissionDenied, "LLM health requires workspace management access")
	}
	now := uc.now().UTC()
	window, err := resolveLLMHealthWindow(rangeKey, from, to, now)
	if err != nil {
		return nil, err
	}
	window.ModelID = strings.TrimSpace(modelID)
	raw, err := uc.metrics.Query(ctx, workspaceID, window)
	if err != nil {
		uc.log.Warnw("msg", "query LLM health metrics failed", "workspace_id", workspaceID, "err", err)
		if errors.Is(err, ErrMetricsNotConfigured) {
			return nil, apierr.New(apierr.UpstreamError, "LLM health metrics are not configured").
				WithDetails(map[string]any{"reason": "metrics_not_configured"}).WithCause(err)
		}
		return nil, apierr.New(apierr.UpstreamError, "LLM health metrics unavailable").WithCause(err)
	}
	if raw == nil {
		return nil, apierr.New(apierr.UpstreamError, "LLM health metrics unavailable")
	}
	result := &LLMHealth{
		Requests:           roundedCount(raw.Requests),
		SuccessfulRequests: roundedCount(raw.SuccessfulRequests),
		Range:              window.Key,
		From:               window.From,
		To:                 window.To,
		Bucket:             window.Bucket,
		DataStatus:         "complete",
		SampledAt:          now,
		Cache:              CacheTokenMetricsFromRaw(raw.Cache),
	}
	result.SuccessRatePercent = percent(result.SuccessfulRequests, result.Requests)
	result.Points = make([]LLMHealthPoint, 0, len(raw.Points))
	for _, point := range raw.Points {
		requests := roundedCount(point.Requests)
		successful := roundedCount(point.SuccessfulRequests)
		resultPoint := LLMHealthPoint{
			Ts: point.Ts, Requests: requests, SuccessfulRequests: successful,
			SuccessRatePercent: percentFloatValue(point.SuccessfulRequests, point.Requests),
		}
		result.Points = append(result.Points, resultPoint)
	}
	return result, nil
}

func resolveLLMHealthWindow(key, fromValue, toValue string, now time.Time) (LLMHealthWindow, error) {
	var duration, bucket time.Duration
	switch key {
	case "1h":
		duration, bucket = time.Hour, 10*time.Second
	case "6h":
		duration, bucket = 6*time.Hour, 15*time.Minute
	case "24h", "":
		key, duration, bucket = "24h", 24*time.Hour, 10*time.Minute
	case "7d":
		duration, bucket = 7*24*time.Hour, 6*time.Hour
	case "custom":
		from, to, rangeErr := ResolveRFC3339Range(fromValue, toValue, 7*24*time.Hour)
		if rangeErr != nil {
			return LLMHealthWindow{}, rangeErr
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
		return LLMHealthWindow{Key: key, From: from.UTC(), To: to.UTC(), Bucket: bucket}, nil
	default:
		return LLMHealthWindow{}, apierr.New(apierr.ValidationFailed, "invalid LLM health range")
	}
	if fromValue == "" && toValue == "" {
		return LLMHealthWindow{Key: key, From: now.Add(-duration), To: now, Bucket: bucket}, nil
	}
	if fromValue == "" || toValue == "" {
		return LLMHealthWindow{}, apierr.New(apierr.ValidationFailed, "fixed range requires both from and to")
	}
	from, to, rangeErr := ResolveRFC3339Range(fromValue, toValue, duration)
	if rangeErr != nil {
		return LLMHealthWindow{}, rangeErr
	}
	if to.Sub(from) != duration {
		return LLMHealthWindow{}, apierr.New(apierr.ValidationFailed, "fixed range duration does not match range")
	}
	return LLMHealthWindow{Key: key, From: from, To: to, Bucket: bucket}, nil
}

func roundedCount(value float64) int64 {
	if value <= 0 {
		return 0
	}
	return int64(math.Round(value))
}

func percent(part, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return math.Round(float64(part)/float64(total)*10000) / 100
}

func percentFloat(part, total float64) float64 {
	if total <= 0 {
		return 0
	}
	return math.Round(part/total*10000) / 100
}

func percentFloatValue(part, total float64) *float64 {
	if total <= 0 {
		return nil
	}
	value := percentFloat(part, total)
	return &value
}
