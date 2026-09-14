package biz

import (
	"context"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"testing"
	"time"
)

type observabilityMetricsFake struct{ window ObservabilityWindow }

func (f *observabilityMetricsFake) QueryObservability(_ context.Context, w ObservabilityWindow) (*ObservabilityRaw, error) {
	f.window = w
	return &ObservabilityRaw{TokenStatus: TokenTrendDataComplete, RuntimeStatus: TokenTrendDataComplete, LatencyStatus: TokenTrendDataComplete, CacheStatus: TokenTrendDataComplete, Tokens: TokenTrendRawTokens{InputTokens: 60, CachedInputTokens: 40, OutputTokens: 20}, TokenObservations: 8}, nil
}

type observabilityScopeFake []ObservabilityProviderModels

func (f observabilityScopeFake) ListProviderModels(context.Context) ([]ObservabilityProviderModels, error) {
	return f, nil
}
func TestObservabilityAppliesKeyModelProviderScope(t *testing.T) {
	metrics := &observabilityMetricsFake{}
	keys := tokenKeysFake{keys: map[int64]*TokenTrendAPIKey{12: {ID: 12, ScopeType: APIKeyScopeUser, ScopeID: 7}}}
	uc := NewObservabilityUsecase(metrics, observabilityScopeFake{{ProviderID: 21, ModelIDs: []string{"supplier/model"}}}, keys, NewIdentityUsecase(routingIdentityRepo{RoleAdmin}), nil)
	uc.now = func() time.Time { return time.Date(2026, 9, 11, 10, 0, 0, 0, time.UTC) }
	key, provider := int64(12), int64(21)
	got, err := uc.Get(context.Background(), 7, ObservabilityQuery{APIKeyID: &key, ProviderID: &provider, ModelID: "supplier/model", Range: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Tokens.TotalTokens != 120 || len(metrics.window.APIKeyIDs) != 1 || len(metrics.window.ModelIDs) != 1 || len(metrics.window.Providers) != 1 {
		t.Fatalf("got=%+v window=%+v", got, metrics.window)
	}
}
func TestObservabilityRejectsMember(t *testing.T) {
	uc := NewObservabilityUsecase(&observabilityMetricsFake{}, observabilityScopeFake{}, tokenKeysFake{}, NewIdentityUsecase(routingIdentityRepo{RoleMember}), nil)
	_, err := uc.Get(context.Background(), 1, ObservabilityQuery{})
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("error=%v", err)
	}
}
