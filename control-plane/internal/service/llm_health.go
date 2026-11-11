package service

import (
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type LLMHealthService struct {
	uc            *biz.LLMHealthUsecase
	tokenTrend    *biz.TokenTrendUsecase
	observability *biz.ObservabilityUsecase
}

func NewLLMHealthService(
	uc *biz.LLMHealthUsecase,
	tokenTrend *biz.TokenTrendUsecase,
	observability ...*biz.ObservabilityUsecase,
) *LLMHealthService {
	service := &LLMHealthService{uc: uc, tokenTrend: tokenTrend}
	if len(observability) > 0 {
		service.observability = observability[0]
	}
	return service
}

func (s *LLMHealthService) Get(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	query := ctx.Query()
	health, err := s.uc.GetForModel(
		ctx,
		userID,
		query.Get("range"),
		query.Get("from"),
		query.Get("to"),
		query.Get("model"),
	)
	if err != nil {
		return fail(ctx, err)
	}
	ctx.Response().Header().Set("X-Data-Freshness", "prometheus")
	return success(ctx, toLLMHealthView(health))
}

// Observability combines the bounded, server-owned metrics scenes for the
// console. It deliberately does not configure admission limits.
func (s *LLMHealthService) Observability(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	if s.observability == nil {
		return fail(ctx, apierr.New(apierr.UpstreamError, "observability unavailable"))
	}
	var keyID *int64
	if encoded := q.Get("api_key_id"); encoded != "" {
		id, e := idcodec.Decode(idcodec.PrefixAPIKey, encoded)
		if e != nil {
			return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid api_key_id"))
		}
		keyID = &id
	}
	// Provider IDs are opaque numeric supply IDs. Mapping them to their models
	// belongs to the supply catalog adapter; reject malformed input here rather
	// than constructing a PromQL selector from client text.
	providerID := q.Get("provider_id")
	parsedProviderID, e := parseObservabilityProviderID(providerID)
	if e != nil {
		return fail(ctx, e)
	}
	result, e := s.observability.Get(ctx, userID, biz.ObservabilityQuery{
		APIKeyID: keyID, ProviderID: parsedProviderID, ModelID: q.Get("model"),
		Range: q.Get("range"), From: q.Get("from"), To: q.Get("to"),
	})
	if e != nil {
		return fail(ctx, e)
	}
	ctx.Response().Header().Set("X-Data-Freshness", "prometheus")
	ctx.Response().Header().Set("Cache-Control", "private, no-store")
	return success(ctx, toObservabilityView(result))
}

func parseObservabilityProviderID(value string) (*int64, error) {
	if value == "" {
		return nil, nil
	}
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != value {
		return nil, apierr.New(apierr.ValidationFailed, "invalid provider_id")
	}
	return &id, nil
}

type observabilityScopeView struct {
	APIKeyID      string `json:"api_key_id,omitempty"`
	ProviderID    string `json:"provider_id,omitempty"`
	Model         string `json:"model,omitempty"`
	From          string `json:"from"`
	To            string `json:"to"`
	BucketSeconds int64  `json:"bucket_seconds"`
}
type ObservabilityTokens struct {
	InputTokens        int64 `json:"input_tokens"`
	CachedInputTokens  int64 `json:"cached_input_tokens"`
	CacheWrite5mTokens int64 `json:"cache_write_5m_tokens"`
	CacheWrite1hTokens int64 `json:"cache_write_1h_tokens"`
	CacheWriteTokens   int64 `json:"cache_write_tokens"`
	OutputTokens       int64 `json:"output_tokens"`
	ReasoningTokens    int64 `json:"reasoning_tokens"`
	TotalTokens        int64 `json:"total_tokens"`
}
type observabilityPointView struct {
	Ts string `json:"ts"`
	ObservabilityTokens
}
type observabilityTokensView struct {
	DataStatus string                   `json:"data_status"`
	Totals     ObservabilityTokens      `json:"totals"`
	Points     []observabilityPointView `json:"points"`
}
type observabilityRuntimePoint struct {
	Ts          string  `json:"ts"`
	RPM         float64 `json:"rpm"`
	TPM         float64 `json:"tpm"`
	Concurrency float64 `json:"concurrency"`
}
type observabilityRuntimeView struct {
	DataStatus string                      `json:"data_status"`
	Points     []observabilityRuntimePoint `json:"points"`
}
type observabilityLatencyPoint struct {
	Ts    string   `json:"ts"`
	P50MS *float64 `json:"p50_ms"`
	P95MS *float64 `json:"p95_ms"`
	P99MS *float64 `json:"p99_ms"`
}
type observabilityLatencyView struct {
	DataStatus string                      `json:"data_status"`
	Points     []observabilityLatencyPoint `json:"points"`
}
type observabilityCachePoint struct {
	Ts                    string   `json:"ts"`
	AverageHitRatePercent *float64 `json:"average_hit_rate_percent"`
	SampledRequests       int64    `json:"sampled_requests"`
}
type observabilityCacheView struct {
	DataStatus            string                    `json:"data_status"`
	AverageHitRatePercent *float64                  `json:"average_hit_rate_percent"`
	Points                []observabilityCachePoint `json:"points"`
}
type observabilityProviderView struct {
	ProviderID         string   `json:"provider_id"`
	Requests           int64    `json:"requests"`
	SuccessfulRequests int64    `json:"successful_requests"`
	SuccessRatePercent *float64 `json:"success_rate_percent"`
}
type observabilityView struct {
	Scope     observabilityScopeView      `json:"scope"`
	Tokens    observabilityTokensView     `json:"tokens"`
	Runtime   observabilityRuntimeView    `json:"runtime"`
	Latency   observabilityLatencyView    `json:"latency"`
	Cache     observabilityCacheView      `json:"cache"`
	Providers []observabilityProviderView `json:"providers"`
}

func toObservabilityTokens(v biz.TokenTrendTokens) ObservabilityTokens {
	return ObservabilityTokens{InputTokens: v.InputTokens, CachedInputTokens: v.CachedInputTokens, CacheWrite5mTokens: v.CacheWrite5mTokens, CacheWrite1hTokens: v.CacheWrite1hTokens, CacheWriteTokens: v.CacheWriteTokens, OutputTokens: v.OutputTokens, ReasoningTokens: v.ReasoningTokens, TotalTokens: v.TotalTokens}
}

func toObservabilityView(result *biz.ObservabilityResult) observabilityView {
	view := observabilityView{
		Scope: observabilityScopeView{
			Model: result.ModelID, From: result.From.UTC().Format(time.RFC3339),
			To: result.To.UTC().Format(time.RFC3339), BucketSeconds: int64(result.Bucket.Seconds()),
		},
		Tokens: observabilityTokensView{
			DataStatus: result.TokenStatus, Totals: toObservabilityTokens(result.Tokens),
			Points: make([]observabilityPointView, 0, len(result.Points)),
		},
		Runtime: observabilityRuntimeView{
			DataStatus: result.RuntimeStatus,
			Points:     make([]observabilityRuntimePoint, 0, len(result.Points)),
		},
		Latency: observabilityLatencyView{
			DataStatus: result.LatencyStatus,
			Points:     make([]observabilityLatencyPoint, 0, len(result.Points)),
		},
		Cache: observabilityCacheView{
			DataStatus: result.CacheStatus, AverageHitRatePercent: result.CacheHitPercent,
			Points: make([]observabilityCachePoint, 0, len(result.Points)),
		},
		Providers: make([]observabilityProviderView, 0, len(result.Providers)),
	}
	if result.APIKeyID != nil {
		view.Scope.APIKeyID = idcodec.Encode(idcodec.PrefixAPIKey, *result.APIKeyID)
	}
	if result.ProviderID != nil {
		view.Scope.ProviderID = strconv.FormatInt(*result.ProviderID, 10)
	}
	seconds := result.Bucket.Seconds()
	for _, point := range result.Points {
		tokens := toObservabilityTokens(point.Tokens)
		ts := point.Ts.UTC().Format(time.RFC3339)
		view.Tokens.Points = append(view.Tokens.Points, observabilityPointView{Ts: ts, ObservabilityTokens: tokens})
		view.Runtime.Points = append(view.Runtime.Points, observabilityRuntimePoint{
			Ts: ts, RPM: float64(point.Requests) * 60 / seconds,
			TPM: float64(tokens.TotalTokens) * 60 / seconds, Concurrency: point.Concurrency,
		})
		view.Latency.Points = append(view.Latency.Points, observabilityLatencyPoint{
			Ts: ts, P50MS: point.P50MS, P95MS: point.P95MS, P99MS: point.P99MS,
		})
		view.Cache.Points = append(view.Cache.Points, observabilityCachePoint{
			Ts: ts, AverageHitRatePercent: point.CacheHitPercent, SampledRequests: point.TokenObservations,
		})
	}
	for _, provider := range result.Providers {
		view.Providers = append(view.Providers, observabilityProviderView{
			ProviderID: strconv.FormatInt(provider.ProviderID, 10), Requests: provider.Requests,
			SuccessfulRequests: provider.SuccessfulRequests, SuccessRatePercent: provider.SuccessRatePercent,
		})
	}
	return view
}

type llmHealthPointView struct {
	Ts                 string   `json:"ts"`
	Requests           int64    `json:"requests"`
	SuccessfulRequests int64    `json:"successful_requests"`
	SuccessRatePercent *float64 `json:"success_rate_percent"`
}

type cacheTokenPointView struct {
	Ts                    string   `json:"ts"`
	CachedInputTokens     int64    `json:"cached_input_tokens"`
	PromptTokens          int64    `json:"prompt_tokens"`
	AverageHitRatePercent *float64 `json:"average_hit_rate_percent"`
	SampledRequests       int64    `json:"sampled_requests"`
}

type cacheTokenMetricsView struct {
	DataStatus            string                `json:"data_status"`
	CachedInputTokens     int64                 `json:"cached_input_tokens"`
	PromptTokens          int64                 `json:"prompt_tokens"`
	AverageHitRatePercent *float64              `json:"average_hit_rate_percent"`
	SampledRequests       int64                 `json:"sampled_requests"`
	Points                []cacheTokenPointView `json:"points"`
}

type llmHealthView struct {
	Requests           int64                 `json:"requests"`
	SuccessfulRequests int64                 `json:"successful_requests"`
	SuccessRatePercent float64               `json:"success_rate_percent"`
	Points             []llmHealthPointView  `json:"points"`
	Range              string                `json:"range"`
	From               string                `json:"from"`
	To                 string                `json:"to"`
	BucketSeconds      int64                 `json:"bucket_seconds"`
	DataStatus         string                `json:"data_status"`
	SampledAt          string                `json:"sampled_at"`
	Cache              cacheTokenMetricsView `json:"cache"`
}

func toLLMHealthView(health *biz.LLMHealth) llmHealthView {
	view := llmHealthView{
		Requests: health.Requests, SuccessfulRequests: health.SuccessfulRequests,
		SuccessRatePercent: health.SuccessRatePercent, Range: health.Range,
		From: health.From.UTC().Format(time.RFC3339), To: health.To.UTC().Format(time.RFC3339),
		BucketSeconds: int64(health.Bucket.Seconds()), DataStatus: health.DataStatus,
		SampledAt: health.SampledAt.UTC().Format(time.RFC3339),
		Points:    make([]llmHealthPointView, 0, len(health.Points)),
		Cache: cacheTokenMetricsView{
			DataStatus: health.Cache.DataStatus, CachedInputTokens: health.Cache.CachedInputTokens,
			PromptTokens: health.Cache.PromptTokens, AverageHitRatePercent: health.Cache.AverageHitRatePercent,
			SampledRequests: health.Cache.SampledRequests,
			Points:          make([]cacheTokenPointView, 0, len(health.Cache.Points)),
		},
	}
	for _, point := range health.Points {
		pointView := llmHealthPointView{
			Ts: point.Ts.UTC().Format(time.RFC3339), Requests: point.Requests,
			SuccessfulRequests: point.SuccessfulRequests,
			SuccessRatePercent: point.SuccessRatePercent,
		}
		view.Points = append(view.Points, pointView)
	}
	for _, point := range health.Cache.Points {
		view.Cache.Points = append(view.Cache.Points, cacheTokenPointView{
			Ts: point.Ts.UTC().Format(time.RFC3339), CachedInputTokens: point.CachedInputTokens,
			PromptTokens: point.PromptTokens, AverageHitRatePercent: point.AverageHitRatePercent,
			SampledRequests: point.SampledRequests,
		})
	}
	return view
}
