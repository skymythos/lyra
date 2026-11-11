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

// Revoking a managed member must reject an already issued access token, even when Redis propagation fails.
func TestIntegrationSuspensionRejectsExistingNativeAccessTokenPostgres(t *testing.T) {
	repo, cache := integrationTestRepo(t)
	ctx := context.Background()
	in := managedInput("admin")
	member, err := repo.EnsureMember(ctx, "install", in)
	if err != nil {
		t.Fatal(err)
	}
	secret := "integration-native-session-test-secret"
	auth := biz.NewAuthUsecase(NewAuthRepo(repo.data, log.DefaultLogger), NewSessionRepo(repo.data, log.DefaultLogger), nil, &conf.Auth{JWTSecret: secret, JWTExpireMinutes: 30, RefreshExpireDays: 7}, log.DefaultLogger)
	pair, err := auth.LoginExternal(ctx, member.UserID, biz.DeviceMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	handler := middleware.JWTAuthFilter(secret, auth)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	request := func() int {
		req := httptest.NewRequest(http.MethodGet, "/protected", nil)
		req.Header.Set("Authorization", "Bearer "+pair.AccessToken)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, req)
		return response.Code
	}
	if request() != http.StatusNoContent {
		t.Fatal("fresh native access token rejected")
	}
	personal, err := repo.EnsureCredential(ctx, "install", "admin")
	if err != nil {
		t.Fatal(err)
	}
	platform, err := repo.EnsurePlatformCredential(ctx, "install")
	if err != nil {
		t.Fatal(err)
	}
	cache.fail.Store(true)
	in.AccessStatus = biz.AccessSuspended
	if _, err = repo.EnsureMember(ctx, "install", in); err == nil {
		t.Fatal("failed projection reported success")
	}
	if request() != http.StatusUnauthorized {
		t.Fatal("suspended member retained an issued access token")
	}
	if _, err = auth.Refresh(ctx, pair.RefreshToken, biz.DeviceMetadata{}); err == nil {
		t.Fatal("suspended member retained refresh session")
	}
	cache.fail.Store(false)
	if _, err = repo.EnsureMember(ctx, "install", in); err != nil {
		t.Fatal(err)
	}
	in.AccessStatus = biz.AccessActive
	restored, err := repo.EnsureMember(ctx, "install", in)
	if err != nil || restored.ID != member.ID {
		t.Fatalf("restoration changed identity: %v", err)
	}
	assertRestoredIntegrationKeys(t, repo, personal, platform)
	if request() != http.StatusUnauthorized {
		t.Fatal("restoration revived a revoked native session")
	}
}

func assertRestoredIntegrationKeys(t *testing.T, repo *integrationRepo, personal, platform *biz.ManagedCredential) {
	t.Helper()
	again, err := repo.EnsureCredential(context.Background(), "install", "admin")
	if err != nil || again == nil || *again != *personal {
		t.Fatalf("restoration rotated personal key: %v", err)
	}
	project, err := repo.EnsurePlatformCredential(context.Background(), "install")
	if err != nil || project == nil || *project != *platform {
		t.Fatalf("personal suspension changed platform project credential: %v", err)
	}
}

func TestIntegrationCreatorExceptionDoesNotPermitUnmarkedNativeChangesPostgres(t *testing.T) {
	repo, _ := integrationTestRepo(t)
	member, err := repo.EnsureMember(context.Background(), "install", managedInput("admin"))
	if err != nil {
		t.Fatal(err)
	}
	for _, fields := range []map[string]any{{"access_status": biz.AccessSuspended}, {"role": biz.RoleMember}} {
		if err = repo.data.primary.Model(&User{}).Where("id = ?", member.UserID).Updates(fields).Error; err == nil {
			t.Fatal("ordinary update bypassed creator protection")
		}
	}
}
