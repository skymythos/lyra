package service

import (
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type LLMHealthService struct {
	uc         *biz.LLMHealthUsecase
	tokenTrend *biz.TokenTrendUsecase
}

func NewLLMHealthService(uc *biz.LLMHealthUsecase, tokenTrend *biz.TokenTrendUsecase) *LLMHealthService {
	return &LLMHealthService{uc: uc, tokenTrend: tokenTrend}
}

func (s *LLMHealthService) Get(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	workspaceID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	query := ctx.Query()
	health, err := s.uc.GetForModel(
		ctx,
		userID,
		workspaceID,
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
