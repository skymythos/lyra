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
func TestObservabilityScopesMemberToOwnKeys(t *testing.T) {
	metrics := &observabilityMetricsFake{}
	keys := tokenKeysFake{keys: map[int64]*TokenTrendAPIKey{
		12: {ID: 12, ScopeType: APIKeyScopeUser, ScopeID: 1},
		13: {ID: 13, ScopeType: APIKeyScopeUser, ScopeID: 2},
	}}
	uc := NewObservabilityUsecase(metrics, observabilityScopeFake{{ProviderID: 21, ModelIDs: []string{"supplier/model"}}}, keys, NewIdentityUsecase(routingIdentityRepo{RoleMember}), nil)
	uc.now = func() time.Time { return time.Date(2026, 9, 11, 10, 0, 0, 0, time.UTC) }
	got, err := uc.Get(context.Background(), 1, ObservabilityQuery{Range: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	if len(metrics.window.APIKeyIDs) != 1 || metrics.window.APIKeyIDs[0] != 12 {
		t.Fatalf("window=%+v", metrics.window)
	}
	if got.Tokens.TotalTokens != 120 {
		t.Fatalf("got=%+v", got)
	}
}
func TestObservabilityMemberAllowsVisibleProjectKey(t *testing.T) {
	metrics := &observabilityMetricsFake{}
	keys := tokenKeysFake{
		keys:    map[int64]*TokenTrendAPIKey{14: {ID: 14, ScopeType: APIKeyScopeProject, ScopeID: 21}},
		members: map[[2]int64]bool{{21, 1}: true},
	}
	uc := NewObservabilityUsecase(metrics, observabilityScopeFake{}, keys, NewIdentityUsecase(routingIdentityRepo{RoleMember}), nil)
	uc.now = func() time.Time { return time.Date(2026, 9, 11, 10, 0, 0, 0, time.UTC) }
	key := int64(14)
	if _, err := uc.Get(context.Background(), 1, ObservabilityQuery{APIKeyID: &key, Range: "1h"}); err != nil {
		t.Fatal(err)
	}
	if len(metrics.window.APIKeyIDs) != 1 || metrics.window.APIKeyIDs[0] != 14 {
		t.Fatalf("window=%+v", metrics.window)
	}
}
func TestObservabilityMemberRejectsForeignKey(t *testing.T) {
	keys := tokenKeysFake{keys: map[int64]*TokenTrendAPIKey{12: {ID: 12, ScopeType: APIKeyScopeUser, ScopeID: 2}}}
	uc := NewObservabilityUsecase(&observabilityMetricsFake{}, observabilityScopeFake{}, keys, NewIdentityUsecase(routingIdentityRepo{RoleMember}), nil)
	uc.now = func() time.Time { return time.Date(2026, 9, 11, 10, 0, 0, 0, time.UTC) }
	key := int64(12)
	_, err := uc.Get(context.Background(), 1, ObservabilityQuery{APIKeyID: &key, Range: "1h"})
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("error=%v", err)
	}
}
func TestObservabilityMemberWithoutKeysGetsEmptyResult(t *testing.T) {
	metrics := &observabilityMetricsFake{}
	uc := NewObservabilityUsecase(metrics, observabilityScopeFake{}, tokenKeysFake{}, NewIdentityUsecase(routingIdentityRepo{RoleMember}), nil)
	uc.now = func() time.Time { return time.Date(2026, 9, 11, 10, 0, 0, 0, time.UTC) }
	got, err := uc.Get(context.Background(), 1, ObservabilityQuery{Range: "1h"})
	if err != nil {
		t.Fatal(err)
	}
	if got.TokenStatus != TokenTrendDataEmpty || got.RuntimeStatus != TokenTrendDataEmpty ||
		got.LatencyStatus != TokenTrendDataEmpty || got.CacheStatus != TokenTrendDataEmpty {
		t.Fatalf("got=%+v", got)
	}
	if metrics.window.APIKeyIDs != nil {
		t.Fatalf("metrics must not be queried for a keyless member, window=%+v", metrics.window)
	}
}
