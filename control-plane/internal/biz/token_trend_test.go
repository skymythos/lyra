package biz

import (
	"context"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type tokenMetricsFake struct{ window TokenTrendWindow }

func (f *tokenMetricsFake) QueryTokenTrend(_ context.Context, w TokenTrendWindow) (*TokenTrendRaw, error) {
	f.window = w
	return &TokenTrendRaw{Tokens: TokenTrendRawTokens{InputTokens: 2.4, OutputTokens: 3.6}, Observations: 1, DataStatus: TokenTrendDataComplete}, nil
}

type tokenKeysFake struct {
	keys    map[int64]*TokenTrendAPIKey
	members map[[2]int64]bool
}

func (f tokenKeysFake) GetTokenTrendAPIKey(_ context.Context, id int64) (*TokenTrendAPIKey, error) {
	return f.keys[id], nil
}
func (f tokenKeysFake) ListTokenTrendAPIKeyIDs(_ context.Context, userID int64) ([]int64, error) {
	var out []int64
	for id, k := range f.keys {
		if k.ScopeType == APIKeyScopeUser && k.ScopeID == userID {
			out = append(out, id)
		}
	}
	return out, nil
}
func (f tokenKeysFake) IsProjectMember(_ context.Context, projectID, userID int64) (bool, error) {
	return f.members[[2]int64{projectID, userID}], nil
}
func TestTokenTrendMemberCanOnlyReadOwnKey(t *testing.T) {
	keyID := int64(8)
	uc := NewTokenTrendUsecase(&tokenMetricsFake{}, tokenKeysFake{keys: map[int64]*TokenTrendAPIKey{8: {ID: 8, ScopeType: APIKeyScopeUser, ScopeID: 2}}}, NewIdentityUsecase(routingIdentityRepo{RoleMember}), nil)
	_, err := uc.Get(context.Background(), 1, &keyID, "1h", "", "", "", AnalyticsScopeInput{})
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("error=%v", err)
	}
}
func TestTokenTrendMemberReadsProjectKeyOnlyWhenBound(t *testing.T) {
	keyID := int64(9)
	keys := map[int64]*TokenTrendAPIKey{9: {ID: 9, ScopeType: APIKeyScopeProject, ScopeID: 55}}
	bound := NewTokenTrendUsecase(&tokenMetricsFake{}, tokenKeysFake{keys: keys, members: map[[2]int64]bool{{55, 1}: true}}, NewIdentityUsecase(routingIdentityRepo{RoleMember}), nil)
	if _, err := bound.Get(context.Background(), 1, &keyID, "1h", "", "", "", AnalyticsScopeInput{}); err != nil {
		t.Fatalf("bound member error=%v", err)
	}
	stranger := NewTokenTrendUsecase(&tokenMetricsFake{}, tokenKeysFake{keys: keys}, NewIdentityUsecase(routingIdentityRepo{RoleMember}), nil)
	if _, err := stranger.Get(context.Background(), 1, &keyID, "1h", "", "", "", AnalyticsScopeInput{}); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("stranger error=%v", err)
	}
}
func TestTokenTrendAdminCanReadInstanceAndRoundsTokens(t *testing.T) {
	metrics := &tokenMetricsFake{}
	uc := NewTokenTrendUsecase(metrics, tokenKeysFake{}, NewIdentityUsecase(routingIdentityRepo{RoleAdmin}), nil)
	uc.now = func() time.Time { return time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC) }
	got, err := uc.Get(context.Background(), 1, nil, "1h", "", "", "", AnalyticsScopeInput{Scope: AnalyticsScopeInstance})
	if err != nil {
		t.Fatal(err)
	}
	if got.Tokens.InputTokens != 2 || got.Tokens.OutputTokens != 4 || len(metrics.window.APIKeyIDs) != 0 {
		t.Fatalf("result=%+v window=%+v", got, metrics.window)
	}
}
