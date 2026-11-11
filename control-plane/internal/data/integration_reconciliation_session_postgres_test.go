package data

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/middleware"
)

// Reconciliation after restoration must preserve every freshly issued session.
func TestIntegrationRestoredLoginSurvivesRepeatedEnsurePostgres(t *testing.T) {
	repo, _ := integrationTestRepo(t)
	ctx := context.Background()
	if _, err := repo.EnsureMember(ctx, "install", managedInput("admin")); err != nil {
		t.Fatal(err)
	}
	in := managedInput("member")
	in.Role = biz.RoleMember
	member, err := repo.EnsureMember(ctx, "install", in)
	if err != nil {
		t.Fatal(err)
	}
	secret := "integration-reconciliation-native-session-secret"
	auth := biz.NewAuthUsecase(NewAuthRepo(repo.data, log.DefaultLogger), NewSessionRepo(repo.data, log.DefaultLogger), nil, &conf.Auth{JWTSecret: secret, JWTExpireMinutes: 30, RefreshExpireDays: 7}, log.DefaultLogger)
	old, err := auth.LoginExternal(ctx, member.UserID, biz.DeviceMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	in.AccessStatus = biz.AccessSuspended
	if _, err = repo.EnsureMember(ctx, "install", in); err != nil {
		t.Fatal(err)
	}
	in.AccessStatus = biz.AccessActive
	if _, err = repo.EnsureMember(ctx, "install", in); err != nil {
		t.Fatal(err)
	}
	pair, err := auth.LoginExternal(ctx, member.UserID, biz.DeviceMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	assertIntegrationAccessStatus(t, auth, secret, old.AccessToken, http.StatusUnauthorized)
	for range 8 {
		if _, err = repo.EnsureMember(ctx, "install", in); err != nil {
			t.Fatal(err)
		}
		assertIntegrationAccessStatus(t, auth, secret, pair.AccessToken, http.StatusNoContent)
	}
	pair, err = auth.Refresh(ctx, pair.RefreshToken, biz.DeviceMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	for range 8 {
		if _, err = repo.EnsureMember(ctx, "install", in); err != nil {
			t.Fatal(err)
		}
		assertIntegrationAccessStatus(t, auth, secret, pair.AccessToken, http.StatusNoContent)
	}
	if _, err = auth.Refresh(ctx, pair.RefreshToken, biz.DeviceMetadata{}); err != nil {
		t.Fatal(err)
	}
}

func assertIntegrationAccessStatus(t *testing.T, auth *biz.AuthUsecase, secret, accessToken string, want int) {
	t.Helper()
	handler := middleware.JWTAuthFilter(secret, auth)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	request := httptest.NewRequest(http.MethodGet, "/api/v1/apikey/personal", nil)
	request.Header.Set("Authorization", "Bearer "+accessToken)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != want {
		t.Fatalf("access status %d, want %d: %s", response.Code, want, response.Body.String())
	}
}

// An independent browser refresh invalidates the session-bound access from the preceding refresh.
func TestIntegrationSessionRefreshInvalidatesPreviousAccessWithoutEnsurePostgres(t *testing.T) {
	repo, _ := integrationTestRepo(t)
	ctx := context.Background()
	member, err := repo.EnsureMember(ctx, "install", managedInput("admin"))
	if err != nil {
		t.Fatal(err)
	}
	secret := "integration-refresh-native-session-secret"
	auth := biz.NewAuthUsecase(NewAuthRepo(repo.data, log.DefaultLogger), NewSessionRepo(repo.data, log.DefaultLogger), nil, &conf.Auth{JWTSecret: secret, JWTExpireMinutes: 30, RefreshExpireDays: 7}, log.DefaultLogger)
	root, err := auth.LoginExternal(ctx, member.UserID, biz.DeviceMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	first, err := auth.Refresh(ctx, root.RefreshToken, biz.DeviceMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	assertIntegrationAccessStatus(t, auth, secret, first.AccessToken, http.StatusNoContent)
	second, err := auth.Refresh(ctx, first.RefreshToken, biz.DeviceMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	assertIntegrationAccessStatus(t, auth, secret, first.AccessToken, http.StatusUnauthorized)
	assertIntegrationAccessStatus(t, auth, secret, second.AccessToken, http.StatusNoContent)
}
