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

type tokenKeysFake struct{ keys map[int64]*TokenTrendAPIKey }

func (f tokenKeysFake) GetTokenTrendAPIKey(_ context.Context, id int64) (*TokenTrendAPIKey, error) {
	return f.keys[id], nil
}
func (f tokenKeysFake) ListTokenTrendAPIKeyIDs(_ context.Context, userID int64) ([]int64, error) {
	var out []int64
	for id, k := range f.keys {
		if k.UserID == userID {
			out = append(out, id)
		}
	}
	return out, nil
}
func TestTokenTrendMemberCanOnlyReadOwnKey(t *testing.T) {
	keyID := int64(8)
	uc := NewTokenTrendUsecase(&tokenMetricsFake{}, tokenKeysFake{map[int64]*TokenTrendAPIKey{8: {ID: 8, UserID: 2}}}, NewIdentityUsecase(routingIdentityRepo{RoleMember}), nil)
	_, err := uc.Get(context.Background(), 1, &keyID, "1h", "", "", "", AnalyticsScopeInput{})
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("error=%v", err)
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
