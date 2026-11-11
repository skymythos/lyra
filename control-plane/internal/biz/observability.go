package biz

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type ObservabilityProviderModels struct {
	ProviderID int64
	ModelIDs   []string
}

type ObservabilityScopeRepo interface {
	ListProviderModels(context.Context) ([]ObservabilityProviderModels, error)
}

type ObservabilityWindow struct {
	Key       string
	From      time.Time
	To        time.Time
	Bucket    time.Duration
	APIKeyIDs []int64
	ModelIDs  []string
	Providers []ObservabilityProviderModels
}

type ObservabilityRawPoint struct {
	Ts                 time.Time
	Tokens             TokenTrendRawTokens
	Requests           float64
	SuccessfulRequests float64
	TokenObservations  float64
	Concurrency        float64
	P50MS              *float64
	P95MS              *float64
	P99MS              *float64
}

type ObservabilityRawProvider struct {
	ProviderID         int64
	Requests           float64
	SuccessfulRequests float64
}

type ObservabilityRaw struct {
	TokenStatus       string
	RuntimeStatus     string
	LatencyStatus     string
	CacheStatus       string
	Tokens            TokenTrendRawTokens
	TokenObservations float64
	Points            []ObservabilityRawPoint
	Providers         []ObservabilityRawProvider
}

type ObservabilityMetricsPort interface {
	QueryObservability(context.Context, ObservabilityWindow) (*ObservabilityRaw, error)
}

type ObservabilityQuery struct {
	APIKeyID   *int64
	ProviderID *int64
	ModelID    string
	Range      string
	From       string
	To         string
}

type ObservabilityPoint struct {
	Ts                 time.Time
	Tokens             TokenTrendTokens
	Requests           int64
	SuccessfulRequests int64
	TokenObservations  int64
	CacheHitPercent    *float64
	Concurrency        float64
	P50MS              *float64
	P95MS              *float64
	P99MS              *float64
}

type ObservabilityProvider struct {
	ProviderID         int64
	Requests           int64
	SuccessfulRequests int64
	SuccessRatePercent *float64
}

type ObservabilityResult struct {
	APIKeyID          *int64
	ProviderID        *int64
	ModelID           string
	From              time.Time
	To                time.Time
	Bucket            time.Duration
	TokenStatus       string
	RuntimeStatus     string
	LatencyStatus     string
	CacheStatus       string
	Tokens            TokenTrendTokens
	CacheHitPercent   *float64
	TokenObservations int64
	Points            []ObservabilityPoint
	Providers         []ObservabilityProvider
}

type ObservabilityUsecase struct {
	metrics  ObservabilityMetricsPort
	scope    ObservabilityScopeRepo
	keys     TokenTrendAPIKeyRepo
	identity *IdentityUsecase
	log      *log.Helper
	now      func() time.Time
}

func NewObservabilityUsecase(
	metrics ObservabilityMetricsPort,
	scope ObservabilityScopeRepo,
	keys TokenTrendAPIKeyRepo,
	identity *IdentityUsecase,
	logger log.Logger,
) *ObservabilityUsecase {
	return &ObservabilityUsecase{
		metrics:  metrics,
		scope:    scope,
		keys:     keys,
		identity: identity,
		log:      log.NewHelper(logger),
		now:      func() time.Time { return time.Now().UTC() },
	}
}

func (uc *ObservabilityUsecase) Get(
	ctx context.Context,
	userID int64,
	query ObservabilityQuery,
) (*ObservabilityResult, error) {
	// Members may query observability too, but always scoped to their own keys
	// (personal plus project memberships), mirroring the token trend usecase.
	scopedUserID, err := uc.identity.ResolveAnalyticsUserScope(ctx, userID, AnalyticsScopeInput{})
	if err != nil {
		return nil, err
	}

	window, err := resolveObservabilityWindow(query.Range, query.From, query.To, uc.now().UTC())
	if err != nil {
		return nil, err
	}
	modelID := strings.TrimSpace(query.ModelID)
	if len(modelID) > 300 {
		return nil, apierr.New(apierr.ValidationFailed, "model is too long")
	}
	if modelID != "" {
		separator := strings.IndexByte(modelID, '/')
		if separator <= 0 || separator == len(modelID)-1 {
			return nil, apierr.New(apierr.ValidationFailed, "model must use the full supplier/model ID")
		}
	}

	if query.APIKeyID != nil {
		key, keyErr := uc.keys.GetTokenTrendAPIKey(ctx, *query.APIKeyID)
		if keyErr != nil {
			return nil, keyErr
		}
		if key == nil {
			return nil, apierr.New(apierr.KeyNotFound, "key not found")
		}
		if scopedUserID != nil {
			visible := false
			switch key.ScopeType {
			case APIKeyScopeUser:
				visible = key.ScopeID == *scopedUserID
			case APIKeyScopeProject:
				visible, err = uc.keys.IsProjectMember(ctx, key.ScopeID, *scopedUserID)
				if err != nil {
					return nil, err
				}
			}
			if !visible {
				return nil, apierr.New(apierr.PermissionDenied, "not allowed to view this key")
			}
		}
		window.APIKeyIDs = []int64{key.ID}
	} else if scopedUserID != nil {
		window.APIKeyIDs, err = uc.keys.ListTokenTrendAPIKeyIDs(ctx, *scopedUserID)
		if err != nil {
			return nil, err
		}
		// Never fall through to an unscoped query for members: without key
		// selectors the metrics read would span the whole platform.
		if len(window.APIKeyIDs) == 0 {
			return buildObservabilityResult(window, query.APIKeyID, query.ProviderID, modelID, emptyObservabilityRaw()), nil
		}
	}

	mappings, err := uc.scope.ListProviderModels(ctx)
	if err != nil {
		return nil, err
	}
	selectedProviders, modelIDs, err := selectObservabilityScope(mappings, query.ProviderID, modelID)
	if err != nil {
		return nil, err
	}

	if uc.metrics == nil {
		return nil, apierr.New(apierr.UpstreamError, "observability metrics unavailable")
	}
	raw, err := uc.metrics.QueryObservability(ctx, ObservabilityWindow{
		Key: window.Key, From: window.From, To: window.To, Bucket: window.Bucket,
		APIKeyIDs: window.APIKeyIDs, ModelIDs: modelIDs, Providers: selectedProviders,
	})
	if err != nil {
		uc.log.Warnw("msg", "query observability metrics failed", "err", err)
		if errors.Is(err, ErrMetricsNotConfigured) {
			return nil, apierr.New(apierr.UpstreamError, "observability metrics are not configured").
				WithDetails(map[string]any{"reason": "metrics_not_configured"}).WithCause(err)
		}
		return nil, apierr.New(apierr.UpstreamError, "observability metrics unavailable").WithCause(err)
	}
	if raw == nil {
		return nil, apierr.New(apierr.UpstreamError, "observability metrics unavailable")
	}
	return buildObservabilityResult(window, query.APIKeyID, query.ProviderID, modelID, raw), nil
}

func resolveObservabilityWindow(key, fromValue, toValue string, now time.Time) (TokenTrendWindow, error) {
	if key == "custom" || (fromValue == "" && toValue == "") {
		return resolveTokenTrendWindow(key, fromValue, toValue, now)
	}
	if fromValue == "" || toValue == "" {
		return TokenTrendWindow{}, apierr.New(apierr.ValidationFailed, "fixed range requires both from and to")
	}
	var duration, bucket time.Duration
	switch key {
	case "1h":
		duration, bucket = time.Hour, 10*time.Second
	case "1d":
		duration, bucket = 24*time.Hour, 10*time.Minute
	case "7d":
		duration, bucket = 7*24*time.Hour, time.Hour
	default:
		return TokenTrendWindow{}, apierr.New(apierr.ValidationFailed, "invalid observability range")
	}
	from, to, err := ResolveRFC3339Range(fromValue, toValue, duration)
	if err != nil {
		return TokenTrendWindow{}, err
	}
	if to.Sub(from) != duration {
		return TokenTrendWindow{}, apierr.New(apierr.ValidationFailed, "fixed range duration does not match range")
	}
	if to.After(now) {
		return TokenTrendWindow{}, apierr.New(apierr.ValidationFailed, "range end cannot be in the future")
	}
	return TokenTrendWindow{Key: key, From: from.UTC(), To: to.UTC(), Bucket: bucket}, nil
}

func selectObservabilityScope(
	mappings []ObservabilityProviderModels,
	providerID *int64,
	modelID string,
) ([]ObservabilityProviderModels, []string, error) {
	normalized := normalizeProviderMappings(mappings)
	if providerID != nil {
		for _, provider := range normalized {
			if provider.ProviderID != *providerID {
				continue
			}
			if modelID != "" && !containsString(provider.ModelIDs, modelID) {
				return nil, nil, apierr.New(apierr.ValidationFailed, "model does not belong to provider")
			}
			models := append([]string(nil), provider.ModelIDs...)
			if modelID != "" {
				models = []string{modelID}
			}
			return []ObservabilityProviderModels{{ProviderID: provider.ProviderID, ModelIDs: models}}, models, nil
		}
		return nil, nil, apierr.New(apierr.ResourceNotFound, "provider not found")
	}

	if modelID == "" {
		return normalized, nil, nil
	}
	selected := make([]ObservabilityProviderModels, 0)
	for _, provider := range normalized {
		if containsString(provider.ModelIDs, modelID) {
			selected = append(selected, ObservabilityProviderModels{ProviderID: provider.ProviderID, ModelIDs: []string{modelID}})
		}
	}
	if len(selected) == 0 {
		return nil, nil, apierr.New(apierr.ModelNotAvailable, "model is not available")
	}
	return selected, []string{modelID}, nil
}

func normalizeProviderMappings(mappings []ObservabilityProviderModels) []ObservabilityProviderModels {
	modelsByProvider := map[int64]map[string]struct{}{}
	for _, provider := range mappings {
		if provider.ProviderID <= 0 {
			continue
		}
		if modelsByProvider[provider.ProviderID] == nil {
			modelsByProvider[provider.ProviderID] = map[string]struct{}{}
		}
		for _, modelID := range provider.ModelIDs {
			if modelID = strings.TrimSpace(modelID); modelID != "" {
				modelsByProvider[provider.ProviderID][modelID] = struct{}{}
			}
		}
	}
	providerIDs := make([]int64, 0, len(modelsByProvider))
	for providerID := range modelsByProvider {
		providerIDs = append(providerIDs, providerID)
	}
	sort.Slice(providerIDs, func(i, j int) bool { return providerIDs[i] < providerIDs[j] })
	out := make([]ObservabilityProviderModels, 0, len(providerIDs))
	for _, providerID := range providerIDs {
		models := make([]string, 0, len(modelsByProvider[providerID]))
		for modelID := range modelsByProvider[providerID] {
			models = append(models, modelID)
		}
		sort.Strings(models)
		out = append(out, ObservabilityProviderModels{ProviderID: providerID, ModelIDs: models})
	}
	return out
}

func containsString(values []string, target string) bool {
	index := sort.SearchStrings(values, target)
	return index < len(values) && values[index] == target
}

// emptyObservabilityRaw reports a scoped query that matched no API keys, so
// the console renders empty charts instead of an error banner.
func emptyObservabilityRaw() *ObservabilityRaw {
	return &ObservabilityRaw{
		TokenStatus:   TokenTrendDataEmpty,
		RuntimeStatus: TokenTrendDataEmpty,
		LatencyStatus: TokenTrendDataEmpty,
		CacheStatus:   TokenTrendDataEmpty,
	}
}

func buildObservabilityResult(
	window TokenTrendWindow,
	apiKeyID, providerID *int64,
	modelID string,
	raw *ObservabilityRaw,
) *ObservabilityResult {
	result := &ObservabilityResult{
		APIKeyID: apiKeyID, ProviderID: providerID, ModelID: modelID,
		From: window.From.UTC(), To: window.To.UTC(), Bucket: window.Bucket,
		TokenStatus:   normalizeTokenTrendDataStatus(raw.TokenStatus),
		RuntimeStatus: normalizeTokenTrendDataStatus(raw.RuntimeStatus),
		LatencyStatus: normalizeTokenTrendDataStatus(raw.LatencyStatus),
		CacheStatus:   normalizeTokenTrendDataStatus(raw.CacheStatus),
		Tokens:        tokenTrendTokens(raw.Tokens), TokenObservations: roundedCount(raw.TokenObservations),
		Points:    make([]ObservabilityPoint, 0, len(raw.Points)),
		Providers: make([]ObservabilityProvider, 0, len(raw.Providers)),
	}
	result.CacheHitPercent = observabilityCacheHitPercent(raw.Tokens)
	for _, point := range raw.Points {
		result.Points = append(result.Points, ObservabilityPoint{
			Ts: point.Ts.UTC(), Tokens: tokenTrendTokens(point.Tokens),
			Requests: roundedCount(point.Requests), SuccessfulRequests: roundedCount(point.SuccessfulRequests),
			TokenObservations: roundedCount(point.TokenObservations), CacheHitPercent: observabilityCacheHitPercent(point.Tokens),
			Concurrency: point.Concurrency,
			P50MS:       point.P50MS, P95MS: point.P95MS, P99MS: point.P99MS,
		})
	}
	for _, provider := range raw.Providers {
		requests := roundedCount(provider.Requests)
		successful := roundedCount(provider.SuccessfulRequests)
		result.Providers = append(result.Providers, ObservabilityProvider{
			ProviderID: provider.ProviderID, Requests: requests, SuccessfulRequests: successful,
			SuccessRatePercent: percentFloatValue(provider.SuccessfulRequests, provider.Requests),
		})
	}
	return result
}

func observabilityCacheHitPercent(tokens TokenTrendRawTokens) *float64 {
	prompt := tokens.InputTokens + tokens.CachedInputTokens + tokens.CacheWrite5mTokens + tokens.CacheWrite1hTokens + tokens.CacheWriteTokens
	return percentFloatValue(tokens.CachedInputTokens, prompt)
}
