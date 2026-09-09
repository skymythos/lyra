package service

import (
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type tokenTrendBucketView struct {
	InputTokens        int64 `json:"input_tokens"`
	CachedInputTokens  int64 `json:"cached_input_tokens"`
	CacheWrite5mTokens int64 `json:"cache_write_5m_tokens"`
	CacheWrite1hTokens int64 `json:"cache_write_1h_tokens"`
	OutputTokens       int64 `json:"output_tokens"`
	ReasoningTokens    int64 `json:"reasoning_tokens"`
	TotalTokens        int64 `json:"total_tokens"`
	Observations       int64 `json:"observations"`
	Failures           int64 `json:"failures"`
}

type tokenTrendPointView struct {
	Ts string `json:"ts"`
	tokenTrendBucketView
}

type tokenTrendAPIKeyView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

type tokenTrendView struct {
	Range         string                `json:"range"`
	From          string                `json:"from"`
	To            string                `json:"to"`
	BucketSeconds int64                 `json:"bucket_seconds"`
	SampledAt     string                `json:"sampled_at"`
	DataStatus    string                `json:"data_status"`
	Model         string                `json:"model,omitempty"`
	APIKey        *tokenTrendAPIKeyView `json:"api_key,omitempty"`
	Totals        tokenTrendBucketView  `json:"totals"`
	Points        []tokenTrendPointView `json:"points"`
}

// TokenTrend handles GET /api/v1/usage/token_trend. The browser supplies only
// bounded scene parameters; PromQL is generated inside Platform.
func (s *LLMHealthService) TokenTrend(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	workspaceID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	if s.tokenTrend == nil {
		return fail(ctx, apierr.New(apierr.UpstreamError, "token trend unavailable"))
	}

	query := ctx.Query()
	scope, scopeErr := analyticsScopeFromQuery(query.Get)
	if scopeErr != nil {
		return fail(ctx, scopeErr)
	}
	var apiKeyID *int64
	if encoded := query.Get("api_key_id"); encoded != "" {
		decoded, decodeErr := idcodec.Decode(idcodec.PrefixAPIKey, encoded)
		if decodeErr != nil {
			return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid api_key_id"))
		}
		apiKeyID = &decoded
	}
	result, err := s.tokenTrend.Get(
		ctx, userID, workspaceID, apiKeyID,
		query.Get("range"), query.Get("from"), query.Get("to"), query.Get("model"),
		scope,
	)
	if err != nil {
		return fail(ctx, err)
	}
	ctx.Response().Header().Set("X-Data-Freshness", "prometheus")
	ctx.Response().Header().Set("Cache-Control", "private, no-store")
	return success(ctx, toTokenTrendView(result))
}

func toTokenTrendView(result *biz.TokenTrendResult) tokenTrendView {
	view := tokenTrendView{
		Range: result.Range, From: result.From.UTC().Format(time.RFC3339),
		To: result.To.UTC().Format(time.RFC3339), BucketSeconds: int64(result.Bucket.Seconds()),
		SampledAt: result.SampledAt.UTC().Format(time.RFC3339), DataStatus: result.DataStatus,
		Model:  result.ModelID,
		Totals: toTokenTrendBucketView(result.Tokens, result.Observations, result.Failures),
		Points: make([]tokenTrendPointView, 0, len(result.Points)),
	}
	if result.APIKey != nil {
		view.APIKey = &tokenTrendAPIKeyView{
			ID:   idcodec.Encode(idcodec.PrefixAPIKey, result.APIKey.ID),
			Name: result.APIKey.Name, Status: result.APIKey.Status,
		}
	}
	for _, point := range result.Points {
		view.Points = append(view.Points, tokenTrendPointView{
			Ts:                   point.Ts.UTC().Format(time.RFC3339),
			tokenTrendBucketView: toTokenTrendBucketView(point.Tokens, point.Observations, point.Failures),
		})
	}
	return view
}

func toTokenTrendBucketView(tokens biz.TokenTrendTokens, observations, failures int64) tokenTrendBucketView {
	return tokenTrendBucketView{
		InputTokens: tokens.InputTokens, CachedInputTokens: tokens.CachedInputTokens,
		CacheWrite5mTokens: tokens.CacheWrite5mTokens, CacheWrite1hTokens: tokens.CacheWrite1hTokens,
		OutputTokens: tokens.OutputTokens, ReasoningTokens: tokens.ReasoningTokens,
		TotalTokens: tokens.TotalTokens, Observations: observations, Failures: failures,
	}
}
