package data

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

type catalogModelHealthStub struct {
	mu         sync.Mutex
	raw        *biz.ModelHealthRaw
	tokens     biz.ModelTokenRaw
	summaryErr error
	trendErr   error
	tokenErr   error
	windows    []biz.ModelHealthWindow
}

func (*catalogModelHealthStub) QueryWorkspaceModels(context.Context, int64, biz.ModelHealthWindow) ([]biz.ModelHealthRaw, error) {
	return nil, nil
}
func (s *catalogModelHealthStub) QueryPublicModel(context.Context, string, biz.ModelHealthWindow) (*biz.ModelHealthRaw, error) {
	return s.raw, s.summaryErr
}

func (s *catalogModelHealthStub) QueryPublicModelSummary(_ context.Context, _ string, window biz.ModelHealthWindow) (*biz.ModelHealthRaw, error) {
	s.mu.Lock()
	s.windows = append(s.windows, window)
	s.mu.Unlock()
	return s.raw, s.summaryErr
}

func (s *catalogModelHealthStub) QueryPublicModelTrends(_ context.Context, _ string, window biz.ModelHealthWindow) (*biz.ModelHealthRaw, error) {
	s.mu.Lock()
	s.windows = append(s.windows, window)
	s.mu.Unlock()
	return s.raw, s.trendErr
}

func (s *catalogModelHealthStub) QueryPublicModelTokens(_ context.Context, _ string, window biz.ModelHealthWindow) (biz.ModelTokenRaw, error) {
	s.mu.Lock()
	s.windows = append(s.windows, window)
	s.mu.Unlock()
	if s.tokens.DataStatus == "" && s.raw != nil {
		return s.raw.Tokens, s.tokenErr
	}
	return s.tokens, s.tokenErr
}

func TestCatalogPerformanceRepoUsesAnonymousObservedHealth(t *testing.T) {
	firstP50, firstP95, firstP99 := 120.5, 350.0, 620.0
	fullP50, fullP95, fullP99 := 800.0, 1250.0, 2100.0
	repo := NewCatalogPerformanceRepo(&catalogModelHealthStub{raw: &biz.ModelHealthRaw{
		Model: "gpt-5.5", Outcomes: map[string]float64{"success": 39, "upstream_error": 1, "limited": 2},
		FallbackRequests: 3,
		FirstOutputMsP50: &firstP50, FirstOutputMsP95: &firstP95, FirstOutputMsP99: &firstP99,
		FullMsP50: &fullP50, FullMsP95: &fullP95, FullMsP99: &fullP99,
		Points: []biz.ModelHealthRawPoint{{
			Ts: time.Unix(100, 0), Outcomes: map[string]float64{"success": 9, "upstream_error": 1},
			FirstOutputMsP50: &firstP50, FirstOutputMsP95: &firstP95, FirstOutputMsP99: &firstP99,
			FullMsP50: &fullP50, FullMsP95: &fullP95, FullMsP99: &fullP99,
		}},
		Tokens: biz.ModelTokenRaw{
			DataStatus: "complete", CachedInputTokens: 250, PromptTokens: 1000, OutputTokens: 300, ObservationCount: 40,
			Points: []biz.ModelTokenRawPoint{{Ts: time.Unix(100, 0), CachedInputTokens: 25, PromptTokens: 100, OutputTokens: 30, ObservationCount: 25}},
		},
	}})
	got, err := repo.ForModel(context.Background(), "gpt-5.5", time.Now().Add(-7*24*time.Hour), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got.DataStatus != "complete" || got.ObservedRequests != 42 || got.EligibleRequests != 40 ||
		got.SuccessRatePercent == nil || *got.SuccessRatePercent != 97.5 ||
		got.FirstOutputMsP50 == nil || *got.FirstOutputMsP50 != firstP50 ||
		got.FirstOutputMsP95 == nil || *got.FirstOutputMsP95 != firstP95 ||
		got.FirstOutputMsP99 == nil || *got.FirstOutputMsP99 != firstP99 ||
		got.FullP50Ms == nil || *got.FullP50Ms != fullP50 ||
		got.FullP95Ms == nil || *got.FullP95Ms != fullP95 ||
		got.FullP99Ms == nil || *got.FullP99Ms != fullP99 {
		t.Fatalf("unexpected performance: %+v", got)
	}
	if got.Cache.DataStatus != "complete" || got.Cache.CachedInputTokens != 250 || got.Cache.PromptTokens != 1000 || len(got.Cache.Points) != 1 {
		t.Fatalf("unexpected cache performance: %+v", got.Cache)
	}
	if got.TokenDataStatus != "complete" ||
		got.EstimatedInputTokens == nil || *got.EstimatedInputTokens != 1000 ||
		got.EstimatedOutputTokens == nil || *got.EstimatedOutputTokens != 300 ||
		got.EstimatedTotalTokens == nil || *got.EstimatedTotalTokens != 1300 {
		t.Fatalf("unexpected token estimate: %+v", got)
	}
	if len(got.Points) != 1 || got.Points[0].ObservedRequests != 10 ||
		got.Points[0].SuccessRatePercent == nil || *got.Points[0].SuccessRatePercent != 90 ||
		got.Points[0].FirstOutputMsP50 == nil || *got.Points[0].FirstOutputMsP50 != firstP50 ||
		got.Points[0].FirstOutputMsP95 == nil || *got.Points[0].FirstOutputMsP95 != firstP95 ||
		got.Points[0].FirstOutputMsP99 == nil || *got.Points[0].FirstOutputMsP99 != firstP99 ||
		got.Points[0].FullP50Ms == nil || *got.Points[0].FullP50Ms != fullP50 ||
		got.Points[0].FullP95Ms == nil || *got.Points[0].FullP95Ms != fullP95 ||
		got.Points[0].FullP99Ms == nil || *got.Points[0].FullP99Ms != fullP99 ||
		got.Points[0].EstimatedInputTokens == nil || *got.Points[0].EstimatedInputTokens != 100 ||
		got.Points[0].EstimatedOutputTokens == nil || *got.Points[0].EstimatedOutputTokens != 30 ||
		got.Points[0].EstimatedTotalTokens == nil || *got.Points[0].EstimatedTotalTokens != 130 {
		t.Fatalf("unexpected performance points: %+v", got.Points)
	}
}

func TestCatalogPerformanceRepoSuppressesSparsePublicCacheMetrics(t *testing.T) {
	repo := NewCatalogPerformanceRepo(&catalogModelHealthStub{raw: &biz.ModelHealthRaw{
		Model: "gpt-5.5", Outcomes: map[string]float64{"success": 19},
		Points: []biz.ModelHealthRawPoint{{
			Ts: time.Unix(100, 0), Outcomes: map[string]float64{"success": 19},
		}},
		Tokens: biz.ModelTokenRaw{
			DataStatus: "complete", CachedInputTokens: 25, PromptTokens: 100, OutputTokens: 50, ObservationCount: 19,
			Points: []biz.ModelTokenRawPoint{{Ts: time.Unix(100, 0), CachedInputTokens: 25, PromptTokens: 100, ObservationCount: 19}},
		},
	}})
	got, err := repo.ForModel(context.Background(), "gpt-5.5", time.Now().Add(-7*24*time.Hour), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got.Cache.DataStatus != "insufficient" || got.Cache.CachedInputTokens != 0 || got.Cache.PromptTokens != 0 || len(got.Cache.Points) != 0 {
		t.Fatalf("sparse cache metrics were exposed: %+v", got.Cache)
	}
	if got.TokenDataStatus != "insufficient" ||
		got.EstimatedInputTokens != nil ||
		got.EstimatedOutputTokens != nil ||
		got.EstimatedTotalTokens != nil {
		t.Fatalf("sparse token estimate was exposed: %+v", got)
	}
	if len(got.Points) != 1 || got.Points[0].EstimatedTotalTokens != nil {
		t.Fatalf("sparse token trend was exposed: %+v", got.Points)
	}
}

func TestCatalogPerformanceRepoSuppressesPartialTokenTrend(t *testing.T) {
	repo := NewCatalogPerformanceRepo(&catalogModelHealthStub{raw: &biz.ModelHealthRaw{
		Model: "gpt-5.5", Outcomes: map[string]float64{"success": 40},
		Points: []biz.ModelHealthRawPoint{{
			Ts: time.Unix(100, 0), Outcomes: map[string]float64{"success": 40},
		}},
		Tokens: biz.ModelTokenRaw{
			DataStatus: "partial", PromptTokens: 100, OutputTokens: 50, ObservationCount: 40,
			Points: []biz.ModelTokenRawPoint{{
				Ts: time.Unix(100, 0), PromptTokens: 100, OutputTokens: 50, ObservationCount: 40,
			}},
		},
	}})
	got, err := repo.ForModel(context.Background(), "gpt-5.5", time.Now().Add(-7*24*time.Hour), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if got.EstimatedTotalTokens == nil || *got.EstimatedTotalTokens != 150 {
		t.Fatalf("partial aggregate token estimate=%+v", got.EstimatedTotalTokens)
	}
	if len(got.Points) != 1 || got.Points[0].EstimatedTotalTokens != nil {
		t.Fatalf("partial token trend was exposed: %+v", got.Points)
	}
}

func TestCatalogPerformanceRepoDegradesPrometheusFailure(t *testing.T) {
	got, err := NewCatalogPerformanceRepo(&catalogModelHealthStub{summaryErr: errors.New("down"), trendErr: errors.New("down"), tokenErr: errors.New("down")}).ForModel(context.Background(), "gpt-5.5", time.Now().Add(-time.Hour), time.Now())
	if err != nil || got == nil || got.DataStatus != "unavailable" || got.SuccessRatePercent != nil ||
		got.TokenDataStatus != "unavailable" || got.EstimatedTotalTokens != nil {
		t.Fatalf("degraded performance=%+v err=%v", got, err)
	}
}

func TestCatalogPerformancePartsFailIndependentlyAndUseOneDayBucket(t *testing.T) {
	stub := &catalogModelHealthStub{
		raw:      &biz.ModelHealthRaw{Model: "gpt-5.5", Outcomes: map[string]float64{"success": 40}},
		tokens:   biz.ModelTokenRaw{DataStatus: "complete", PromptTokens: 100, OutputTokens: 50, ObservationCount: 40},
		trendErr: errors.New("trend down"),
	}
	repo := NewCatalogPerformanceRepo(stub)
	from, to := time.Unix(0, 0).UTC(), time.Unix(7*24*60*60, 0).UTC()
	summary, err := repo.Summary(context.Background(), "gpt-5.5", from, to)
	if err != nil || summary.DataStatus != "complete" || summary.ObservedRequests != 40 {
		t.Fatalf("summary=%+v err=%v", summary, err)
	}
	tokens, err := repo.Tokens(context.Background(), "gpt-5.5", from, to)
	if err != nil || tokens.DataStatus != "complete" || tokens.EstimatedTotalTokens == nil || *tokens.EstimatedTotalTokens != 150 {
		t.Fatalf("tokens=%+v err=%v", tokens, err)
	}
	trends, err := repo.Trends(context.Background(), "gpt-5.5", from, to)
	if err != nil || trends.DataStatus != "unavailable" || trends.BucketSeconds != 86400 {
		t.Fatalf("trends=%+v err=%v", trends, err)
	}
	for _, window := range stub.windows {
		if window.Bucket != 24*time.Hour {
			t.Fatalf("bucket=%s, want 24h", window.Bucket)
		}
	}
}

func TestSaturatingTokenTotalDoesNotOverflow(t *testing.T) {
	if got := saturatingTokenTotal(math.MaxInt64, 1); got != math.MaxInt64 {
		t.Fatalf("saturating token total=%d", got)
	}
}
