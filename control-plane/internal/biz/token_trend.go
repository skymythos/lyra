package biz

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

const (
	TokenTrendDataComplete    = "complete"
	TokenTrendDataPartial     = "partial"
	TokenTrendDataEmpty       = "empty"
	TokenTrendDataUnavailable = "unavailable"
)

// TokenTrendWindow is the fixed, server-owned Prometheus query contract.
// APIKeyIDs is nil for the whole instance and non-empty for an API Key or
// user-scoped query. An empty non-nil slice is resolved as an empty result
// before reaching the metrics backend.
type TokenTrendWindow struct {
	Key       string
	From      time.Time
	To        time.Time
	Bucket    time.Duration
	ModelID   string
	APIKeyIDs []int64
}

type TokenTrendRawTokens struct {
	InputTokens        float64
	CachedInputTokens  float64
	CacheWrite5mTokens float64
	CacheWrite1hTokens float64
	CacheWriteTokens   float64
	OutputTokens       float64
	ReasoningTokens    float64
}

type TokenTrendRawPoint struct {
	Ts           time.Time
	Tokens       TokenTrendRawTokens
	Observations float64
	Failures     float64
}

type TokenTrendRaw struct {
	Tokens       TokenTrendRawTokens
	Observations float64
	Failures     float64
	Points       []TokenTrendRawPoint
	DataStatus   string
}

type TokenTrendMetricsPort interface {
	QueryTokenTrend(context.Context, TokenTrendWindow) (*TokenTrendRaw, error)
}

type TokenTrendAPIKey struct {
	ID        int64
	ScopeType string
	ScopeID   int64
	Name      string
	Status    string
}

// TokenTrendAPIKeyRepo intentionally exposes only non-secret API Key metadata.
// It reads api_keys for authorization and labels; Usage tables are not part of
// the interactive Token trend path.
type TokenTrendAPIKeyRepo interface {
	GetTokenTrendAPIKey(context.Context, int64) (*TokenTrendAPIKey, error)
	ListTokenTrendAPIKeyIDs(context.Context, int64) ([]int64, error)
	IsProjectMember(ctx context.Context, projectID, userID int64) (bool, error)
}

type TokenTrendTokens struct {
	InputTokens        int64
	CachedInputTokens  int64
	CacheWrite5mTokens int64
	CacheWrite1hTokens int64
	CacheWriteTokens   int64
	OutputTokens       int64
	ReasoningTokens    int64
	TotalTokens        int64
}

type TokenTrendPoint struct {
	Ts           time.Time
	Tokens       TokenTrendTokens
	Observations int64
	Failures     int64
}

type TokenTrendResult struct {
	Range        string
	From         time.Time
	To           time.Time
	Bucket       time.Duration
	SampledAt    time.Time
	DataStatus   string
	ModelID      string
	APIKey       *TokenTrendAPIKey
	Tokens       TokenTrendTokens
	Observations int64
	Failures     int64
	Points       []TokenTrendPoint
}

type TokenTrendUsecase struct {
	metrics  TokenTrendMetricsPort
	keys     TokenTrendAPIKeyRepo
	identity *IdentityUsecase
	log      *log.Helper
	now      func() time.Time
}

func NewTokenTrendUsecase(metrics TokenTrendMetricsPort, keys TokenTrendAPIKeyRepo, identity *IdentityUsecase, logger log.Logger) *TokenTrendUsecase {
	return &TokenTrendUsecase{
		metrics: metrics, keys: keys, identity: identity, log: log.NewHelper(logger),
		now: func() time.Time { return time.Now().UTC() },
	}
}

func (uc *TokenTrendUsecase) Get(
	ctx context.Context,
	userID int64,
	apiKeyID *int64,
	rangeKey, from, to, modelID string,
	scopes ...AnalyticsScopeInput,
) (*TokenTrendResult, error) {
	var scope AnalyticsScopeInput
	if len(scopes) > 0 {
		scope = scopes[0]
	}
	scopedUserID, err := uc.identity.ResolveAnalyticsUserScope(ctx, userID, scope)
	if err != nil {
		return nil, err
	}

	now := uc.now().UTC()
	window, err := resolveTokenTrendWindow(rangeKey, from, to, now)
	if err != nil {
		return nil, err
	}
	window.ModelID = strings.TrimSpace(modelID)
	if len(window.ModelID) > 255 {
		return nil, apierr.New(apierr.ValidationFailed, "model is too long")
	}

	var selectedKey *TokenTrendAPIKey
	if apiKeyID != nil {
		selectedKey, err = uc.keys.GetTokenTrendAPIKey(ctx, *apiKeyID)
		if err != nil {
			return nil, err
		}
		if selectedKey == nil {
			return nil, apierr.New(apierr.KeyNotFound, "key not found")
		}
		if scopedUserID != nil {
			visible := false
			switch selectedKey.ScopeType {
			case APIKeyScopeUser:
				visible = selectedKey.ScopeID == *scopedUserID
			case APIKeyScopeProject:
				visible, err = uc.keys.IsProjectMember(ctx, selectedKey.ScopeID, *scopedUserID)
				if err != nil {
					return nil, err
				}
			}
			if !visible {
				return nil, apierr.New(apierr.PermissionDenied, "not allowed to view this key")
			}
		}
		window.APIKeyIDs = []int64{selectedKey.ID}
	} else if scopedUserID != nil {
		window.APIKeyIDs, err = uc.keys.ListTokenTrendAPIKeyIDs(ctx, *scopedUserID)
		if err != nil {
			return nil, err
		}
		if len(window.APIKeyIDs) == 0 {
			return buildTokenTrendResult(window, selectedKey, emptyTokenTrendRaw(window), now), nil
		}
	}

	if uc.metrics == nil {
		return buildTokenTrendResult(window, selectedKey, &TokenTrendRaw{DataStatus: TokenTrendDataUnavailable}, now), nil
	}
	raw, queryErr := uc.metrics.QueryTokenTrend(ctx, window)
	if queryErr != nil {
		uc.log.Warnw("msg", "query API Key token trend failed", "err", queryErr)
		if errors.Is(queryErr, ErrMetricsNotConfigured) {
			return nil, apierr.New(apierr.UpstreamError, "Token trend metrics are not configured").
				WithDetails(map[string]any{"reason": "metrics_not_configured"}).WithCause(queryErr)
		}
		raw = &TokenTrendRaw{DataStatus: TokenTrendDataUnavailable}
	}
	if raw == nil {
		raw = &TokenTrendRaw{DataStatus: TokenTrendDataUnavailable}
	}
	return buildTokenTrendResult(window, selectedKey, raw, now), nil
}

func resolveTokenTrendWindow(key, fromValue, toValue string, now time.Time) (TokenTrendWindow, error) {
	if key == "custom" {
		from, to, err := ResolveRFC3339Range(fromValue, toValue, 30*24*time.Hour)
		if err != nil {
			return TokenTrendWindow{}, err
		}
		if to.After(now) {
			return TokenTrendWindow{}, apierr.New(apierr.ValidationFailed, "custom range end cannot be in the future")
		}
		return TokenTrendWindow{
			Key: "custom", From: from, To: to, Bucket: tokenTrendBucketForDuration(to.Sub(from)),
		}, nil
	}
	if fromValue != "" || toValue != "" {
		return TokenTrendWindow{}, apierr.New(apierr.ValidationFailed, "token trend does not accept custom boundaries")
	}
	var duration, bucket time.Duration
	switch key {
	case "1h":
		duration, bucket = time.Hour, 10*time.Second
	case "1d":
		duration, bucket = 24*time.Hour, 10*time.Minute
	case "7d":
		duration, bucket = 7*24*time.Hour, time.Hour
	case "30d":
		duration, bucket = 30*24*time.Hour, 6*time.Hour
	default:
		return TokenTrendWindow{}, apierr.New(apierr.ValidationFailed, "invalid token trend range")
	}
	to := now.UTC().Truncate(bucket)
	return TokenTrendWindow{Key: key, From: to.Add(-duration), To: to, Bucket: bucket}, nil
}

func tokenTrendBucketForDuration(duration time.Duration) time.Duration {
	switch {
	case duration <= time.Hour:
		return 10 * time.Second
	case duration <= 24*time.Hour:
		return 10 * time.Minute
	case duration <= 7*24*time.Hour:
		return time.Hour
	default:
		return 6 * time.Hour
	}
}

func emptyTokenTrendRaw(window TokenTrendWindow) *TokenTrendRaw {
	raw := &TokenTrendRaw{DataStatus: TokenTrendDataEmpty}
	for ts := window.From.Add(window.Bucket); !ts.After(window.To); ts = ts.Add(window.Bucket) {
		raw.Points = append(raw.Points, TokenTrendRawPoint{Ts: ts.UTC()})
	}
	return raw
}

func buildTokenTrendResult(window TokenTrendWindow, key *TokenTrendAPIKey, raw *TokenTrendRaw, sampledAt time.Time) *TokenTrendResult {
	result := &TokenTrendResult{
		Range: window.Key, From: window.From.UTC(), To: window.To.UTC(), Bucket: window.Bucket,
		SampledAt: sampledAt.UTC(), DataStatus: normalizeTokenTrendDataStatus(raw.DataStatus),
		ModelID: window.ModelID, APIKey: key, Tokens: tokenTrendTokens(raw.Tokens),
		Observations: roundedCount(raw.Observations), Failures: roundedCount(raw.Failures),
		Points: make([]TokenTrendPoint, 0, len(raw.Points)),
	}
	for _, point := range raw.Points {
		result.Points = append(result.Points, TokenTrendPoint{
			Ts: point.Ts.UTC(), Tokens: tokenTrendTokens(point.Tokens),
			Observations: roundedCount(point.Observations), Failures: roundedCount(point.Failures),
		})
	}
	return result
}

func tokenTrendTokens(raw TokenTrendRawTokens) TokenTrendTokens {
	out := TokenTrendTokens{
		InputTokens: roundedCount(raw.InputTokens), CachedInputTokens: roundedCount(raw.CachedInputTokens),
		CacheWrite5mTokens: roundedCount(raw.CacheWrite5mTokens), CacheWrite1hTokens: roundedCount(raw.CacheWrite1hTokens),
		CacheWriteTokens: roundedCount(raw.CacheWriteTokens),
		OutputTokens:     roundedCount(raw.OutputTokens), ReasoningTokens: roundedCount(raw.ReasoningTokens),
	}
	out.TotalTokens = out.InputTokens + out.CachedInputTokens + out.CacheWrite5mTokens +
		out.CacheWrite1hTokens + out.CacheWriteTokens + out.OutputTokens + out.ReasoningTokens
	return out
}

func normalizeTokenTrendDataStatus(status string) string {
	switch status {
	case TokenTrendDataComplete, TokenTrendDataPartial, TokenTrendDataEmpty, TokenTrendDataUnavailable:
		return status
	default:
		return TokenTrendDataUnavailable
	}
}
