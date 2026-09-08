package biz

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type tokenTrendMetricsStub struct {
	called      bool
	workspaceID int64
	window      TokenTrendWindow
	raw         *TokenTrendRaw
	err         error
}

func (s *tokenTrendMetricsStub) QueryTokenTrend(_ context.Context, workspaceID int64, window TokenTrendWindow) (*TokenTrendRaw, error) {
	s.called, s.workspaceID, s.window = true, workspaceID, window
	return s.raw, s.err
}

type tokenTrendKeyRepoStub struct {
	keys       map[int64]*TokenTrendAPIKey
	memberIDs  []int64
	listWS     int64
	listMember int64
}

func (r *tokenTrendKeyRepoStub) GetTokenTrendAPIKey(_ context.Context, workspaceID, apiKeyID int64) (*TokenTrendAPIKey, error) {
	key := r.keys[apiKeyID]
	if key == nil || key.WorkspaceID != workspaceID {
		return nil, nil
	}
	copy := *key
	return &copy, nil
}

func (r *tokenTrendKeyRepoStub) ListTokenTrendAPIKeyIDs(_ context.Context, workspaceID, memberID int64) ([]int64, error) {
	r.listWS, r.listMember = workspaceID, memberID
	return append([]int64(nil), r.memberIDs...), nil
}

func newTokenTrendUsecaseForTest(t *testing.T, role string, metrics *tokenTrendMetricsStub, keys *tokenTrendKeyRepoStub) *TokenTrendUsecase {
	t.Helper()
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.accesses[[2]int64{7, 9}] = &WorkspaceAccess{Role: role, MemberID: 777, IsCreator: role == RoleAdmin}
	uc := NewTokenTrendUsecase(metrics, keys, ws, log.NewStdLogger(io.Discard))
	uc.now = func() time.Time { return time.Date(2026, 8, 15, 12, 0, 0, 0, time.UTC) }
	return uc
}

func TestTokenTrendAllowsManagerToQueryDeletedAPIKeyAndBuildsDisjointTotals(t *testing.T) {
	metrics := &tokenTrendMetricsStub{raw: &TokenTrendRaw{
		DataStatus: TokenTrendDataPartial,
		Tokens: TokenTrendRawTokens{
			InputTokens: 10, CachedInputTokens: 20, CacheWrite5mTokens: 30,
			CacheWrite1hTokens: 40, OutputTokens: 50, ReasoningTokens: 60,
		},
		Observations: 3, Failures: 1,
		Points: []TokenTrendRawPoint{{
			Ts:           time.Date(2026, 8, 15, 11, 0, 10, 0, time.UTC),
			Tokens:       TokenTrendRawTokens{InputTokens: 1, CachedInputTokens: 2, OutputTokens: 3},
			Observations: 1,
		}},
	}}
	keys := &tokenTrendKeyRepoStub{keys: map[int64]*TokenTrendAPIKey{
		12: {ID: 12, WorkspaceID: 9, MemberID: 888, Name: "old key", Status: APIKeyDeleted},
	}}
	uc := newTokenTrendUsecaseForTest(t, RoleManager, metrics, keys)
	keyID := int64(12)
	got, err := uc.Get(context.Background(), 7, 9, &keyID, "1h", "", "", "gpt-5.5")
	if err != nil {
		t.Fatal(err)
	}
	if !metrics.called || metrics.workspaceID != 9 || metrics.window.Bucket != 10*time.Second ||
		len(metrics.window.APIKeyIDs) != 1 || metrics.window.APIKeyIDs[0] != 12 || metrics.window.ModelID != "gpt-5.5" {
		t.Fatalf("metrics scope = %#v", metrics.window)
	}
	if got.APIKey == nil || got.APIKey.Status != APIKeyDeleted || got.APIKey.Name != "old key" {
		t.Fatalf("api key metadata = %#v", got.APIKey)
	}
	if got.DataStatus != TokenTrendDataPartial || got.Tokens.TotalTokens != 210 || got.Observations != 3 || got.Failures != 1 {
		t.Fatalf("result = %#v", got)
	}
	if len(got.Points) != 1 || got.Points[0].Tokens.TotalTokens != 6 || got.Points[0].Observations != 1 {
		t.Fatalf("points = %#v", got.Points)
	}
}

func TestTokenTrendMemberWorkspaceQueryUsesOnlyServerResolvedMemberKeys(t *testing.T) {
	metrics := &tokenTrendMetricsStub{raw: &TokenTrendRaw{DataStatus: TokenTrendDataEmpty}}
	keys := &tokenTrendKeyRepoStub{keys: map[int64]*TokenTrendAPIKey{}, memberIDs: []int64{12, 11}}
	uc := newTokenTrendUsecaseForTest(t, RoleMember, metrics, keys)
	if _, err := uc.Get(context.Background(), 7, 9, nil, "7d", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if keys.listWS != 9 || keys.listMember != 777 {
		t.Fatalf("member key lookup = workspace %d member %d", keys.listWS, keys.listMember)
	}
	if len(metrics.window.APIKeyIDs) != 2 || metrics.window.APIKeyIDs[0] != 12 || metrics.window.APIKeyIDs[1] != 11 {
		t.Fatalf("metrics key scope = %#v", metrics.window.APIKeyIDs)
	}
}

func TestTokenTrendRejectsCrossMemberAPIKeyBeforePrometheus(t *testing.T) {
	metrics := &tokenTrendMetricsStub{}
	keys := &tokenTrendKeyRepoStub{keys: map[int64]*TokenTrendAPIKey{
		12: {ID: 12, WorkspaceID: 9, MemberID: 888, Status: APIKeyActive},
	}}
	uc := newTokenTrendUsecaseForTest(t, RoleMember, metrics, keys)
	keyID := int64(12)
	_, err := uc.Get(context.Background(), 7, 9, &keyID, "1d", "", "", "")
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("error = %v", err)
	}
	if metrics.called {
		t.Fatal("cross-member query reached Prometheus")
	}
}

func TestTokenTrendMemberWithoutKeysReturnsZeroFilledEmptySeries(t *testing.T) {
	metrics := &tokenTrendMetricsStub{}
	keys := &tokenTrendKeyRepoStub{keys: map[int64]*TokenTrendAPIKey{}}
	uc := newTokenTrendUsecaseForTest(t, RoleMember, metrics, keys)
	got, err := uc.Get(context.Background(), 7, 9, nil, "1h", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if metrics.called || got.DataStatus != TokenTrendDataEmpty || len(got.Points) != 360 {
		t.Fatalf("empty member result called=%v status=%s points=%d", metrics.called, got.DataStatus, len(got.Points))
	}
}

func TestTokenTrendBackendFailureDegradesToUnavailable(t *testing.T) {
	metrics := &tokenTrendMetricsStub{err: errors.New("greptime unavailable")}
	keys := &tokenTrendKeyRepoStub{keys: map[int64]*TokenTrendAPIKey{}}
	uc := newTokenTrendUsecaseForTest(t, RoleManager, metrics, keys)
	got, err := uc.Get(context.Background(), 7, 9, nil, "1d", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.DataStatus != TokenTrendDataUnavailable || len(got.Points) != 0 {
		t.Fatalf("result = %#v", got)
	}
}

func TestTokenTrendReportsMetricsConfigurationWithoutUnavailablePlaceholder(t *testing.T) {
	metrics := &tokenTrendMetricsStub{err: ErrMetricsNotConfigured}
	keys := &tokenTrendKeyRepoStub{keys: map[int64]*TokenTrendAPIKey{}}
	uc := newTokenTrendUsecaseForTest(t, RoleManager, metrics, keys)

	_, err := uc.Get(context.Background(), 7, 9, nil, "1d", "", "", "")
	if !errors.Is(err, ErrMetricsNotConfigured) {
		t.Fatalf("error = %v, want ErrMetricsNotConfigured cause", err)
	}
	appErr := apierr.From(err)
	if appErr.Code != apierr.UpstreamError || appErr.Details["reason"] != "metrics_not_configured" {
		t.Fatalf("app error = %#v", appErr)
	}
}

func TestResolveTokenTrendWindowContract(t *testing.T) {
	now := time.Date(2026, 8, 15, 12, 34, 56, 0, time.UTC)
	for _, tc := range []struct {
		key      string
		duration time.Duration
		bucket   time.Duration
	}{
		{key: "1h", duration: time.Hour, bucket: 10 * time.Second},
		{key: "1d", duration: 24 * time.Hour, bucket: 10 * time.Minute},
		{key: "7d", duration: 7 * 24 * time.Hour, bucket: time.Hour},
		{key: "30d", duration: 30 * 24 * time.Hour, bucket: 6 * time.Hour},
	} {
		t.Run(tc.key, func(t *testing.T) {
			window, err := resolveTokenTrendWindow(tc.key, "", "", now)
			if err != nil || window.To.Sub(window.From) != tc.duration || window.Bucket != tc.bucket ||
				!window.To.Equal(now.Truncate(tc.bucket)) {
				t.Fatalf("window = %#v error = %v", window, err)
			}
		})
	}
	custom, err := resolveTokenTrendWindow(
		"custom", "2026-08-14T12:00:00Z", "2026-08-15T11:30:00Z", now,
	)
	if err != nil || custom.Key != "custom" || custom.From.Format(time.RFC3339) != "2026-08-14T12:00:00Z" ||
		custom.To.Format(time.RFC3339) != "2026-08-15T11:30:00Z" || custom.Bucket != 10*time.Minute {
		t.Fatalf("custom window = %#v error = %v", custom, err)
	}
	if _, err := resolveTokenTrendWindow("", "", "", now); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("missing range error = %v", err)
	}
	if _, err := resolveTokenTrendWindow("1h", "2026-08-15T11:00:00Z", "2026-08-15T12:00:00Z", now); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("explicit boundary error = %v", err)
	}
}

func TestResolveTokenTrendCustomWindowRejectsInvalidBoundaries(t *testing.T) {
	now := time.Date(2026, 8, 15, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		from string
		to   string
	}{
		{name: "missing", from: "", to: ""},
		{name: "invalid", from: "not-a-time", to: "2026-08-15T11:00:00Z"},
		{name: "reversed", from: "2026-08-15T11:00:00Z", to: "2026-08-15T10:00:00Z"},
		{name: "future", from: "2026-08-15T11:00:00Z", to: "2026-08-15T12:00:01Z"},
		{name: "too long", from: "2026-07-15T11:00:00Z", to: "2026-08-15T11:00:00Z"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := resolveTokenTrendWindow("custom", tc.from, tc.to, now); apierr.From(err).Code != apierr.ValidationFailed {
				t.Fatalf("error = %v", err)
			}
		})
	}
}
