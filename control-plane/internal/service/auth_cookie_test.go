package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/middleware"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
)

type cookieAuthRepo struct {
	user *biz.User
}

func (r *cookieAuthRepo) CreateUser(context.Context, biz.NewUserInput) (*biz.User, error) {
	return r.user, nil
}
func (r *cookieAuthRepo) BootstrapRequired(context.Context) (bool, error) {
	return r.user == nil, nil
}
func (r *cookieAuthRepo) CreateBootstrapAdmin(_ context.Context, in biz.NewUserInput) (*biz.User, error) {
	if r.user != nil {
		return nil, biz.ErrBootstrapUnavailable
	}
	r.user = &biz.User{ID: 8, Email: in.Email, Name: in.Name, Status: "active", Role: biz.RoleAdmin, AccessStatus: biz.AccessActive, Locale: in.Locale, Timezone: in.Timezone}
	r.user.SetPasswordHash(in.PasswordHash)
	return r.user, nil
}
func (r *cookieAuthRepo) GetUserByEmail(context.Context, string) (*biz.User, error) {
	return r.user, nil
}
func (r *cookieAuthRepo) GetUserByID(context.Context, int64) (*biz.User, error) {
	return r.user, nil
}
func (r *cookieAuthRepo) UpdateUser(context.Context, int64, map[string]any) (*biz.User, error) {
	return r.user, nil
}
func (r *cookieAuthRepo) TouchLastLogin(context.Context, int64) error             { return nil }
func (r *cookieAuthRepo) UpdatePasswordHash(context.Context, int64, string) error { return nil }
func (r *cookieAuthRepo) SetStatus(context.Context, int64, string) error          { return nil }

type cookieSessionRepo struct {
	byHash map[string]*biz.SessionRecord
}

func newCookieSessionRepo() *cookieSessionRepo {
	return &cookieSessionRepo{byHash: map[string]*biz.SessionRecord{}}
}

func (r *cookieSessionRepo) CreateRoot(_ context.Context, session *biz.SessionRecord) error {
	cloned := *session
	r.byHash[session.RefreshTokenHash] = &cloned
	return nil
}
func (r *cookieSessionRepo) Rotate(_ context.Context, oldID int64, replacement *biz.SessionRecord) (bool, error) {
	for _, session := range r.byHash {
		if session.ID == oldID && session.RevokedAt == nil {
			now := time.Now()
			session.RevokedAt = &now
			cloned := *replacement
			r.byHash[replacement.RefreshTokenHash] = &cloned
			return true, nil
		}
	}
	return false, nil
}
func (r *cookieSessionRepo) GetByID(_ context.Context, id int64) (*biz.SessionRecord, error) {
	for _, session := range r.byHash {
		if session.ID == id {
			return session, nil
		}
	}
	return nil, nil
}
func (r *cookieSessionRepo) GetByRefreshHash(_ context.Context, hash string) (*biz.SessionRecord, error) {
	return r.byHash[hash], nil
}
func (r *cookieSessionRepo) Revoke(_ context.Context, id int64, _ string) error {
	for _, session := range r.byHash {
		if session.ID == id {
			now := time.Now()
			session.RevokedAt = &now
		}
	}
	return nil
}
func (r *cookieSessionRepo) RevokeAllForUser(context.Context, int64) error        { return nil }
func (r *cookieSessionRepo) RevokeAllExcept(context.Context, int64, string) error { return nil }
func (r *cookieSessionRepo) MarkReused(context.Context, int64) error              { return nil }
func (r *cookieSessionRepo) ListRecentLoginDevices(context.Context, int64, int) ([]biz.LoginDeviceRecord, error) {
	return nil, nil
}

func newCookieAuthService(t *testing.T) (*AuthService, *cookieSessionRepo) {
	t.Helper()
	passwordHash, err := crypto.HashPassword("correct-password")
	if err != nil {
		t.Fatal(err)
	}
	user := &biz.User{
		ID: 7, Email: "user@example.com", Name: "User", Status: "active",
		Role: biz.RoleMember, AccessStatus: biz.AccessActive, Locale: "zh-CN", Timezone: "Asia/Shanghai",
		HasPassword: true,
	}
	user.SetPasswordHash(passwordHash)
	sessions := newCookieSessionRepo()
	uc := biz.NewAuthUsecase(
		&cookieAuthRepo{user: user}, sessions, nil,
		&conf.Auth{JWTSecret: "cookie-test-secret", JWTExpireMinutes: 30, RefreshExpireDays: 7},
		log.NewStdLogger(io.Discard),
	)
	return NewAuthService(uc, authLimiterStub{allowed: true}), sessions
}

func TestLoginCookieTransportUsesSessionCookieAndOmitsRefreshToken(t *testing.T) {
	svc, _ := newCookieAuthService(t)
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").POST("/auth/login", svc.Login)

	req := httptest.NewRequest(http.MethodPost, "http://platform.example/api/v1/auth/login",
		strings.NewReader(`{"email":"user@example.com","password":"correct-password","remember":false}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://platform.example")
	req.Header.Set("X-Auth-Transport", "cookie")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", res.Code, res.Body.String())
	}
	cookies := res.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %#v, want one refresh cookie", cookies)
	}
	cookie := cookies[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" {
		t.Fatalf("refresh cookie attributes = %#v", cookie)
	}
	if cookie.Secure || cookie.MaxAge != 0 || !cookie.Expires.IsZero() {
		t.Fatalf("remember=false must use a non-Secure local session cookie: %#v", cookie)
	}

	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if _, exists := envelope.Data["refresh_token"]; exists {
		t.Fatalf("cookie transport leaked refresh_token: %s", res.Body.String())
	}
	if envelope.Data["access_token"] == "" {
		t.Fatalf("cookie transport omitted access_token: %s", res.Body.String())
	}
}

func TestBootstrapHTTPContractIsNoStoreAndRequiresLogin(t *testing.T) {
	repo := &cookieAuthRepo{}
	uc := biz.NewAuthUsecase(
		repo, newCookieSessionRepo(), nil,
		&conf.Auth{JWTSecret: "bootstrap-test-secret", JWTExpireMinutes: 30, RefreshExpireDays: 7},
		log.NewStdLogger(io.Discard),
	)
	svc := NewAuthService(uc, authLimiterStub{allowed: true})
	srv := transporthttp.NewServer()
	route := srv.Route("/api/v1")
	route.GET("/auth/bootstrap/status", svc.BootstrapStatus)
	route.POST("/auth/bootstrap", svc.Bootstrap)

	statusReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/bootstrap/status", nil)
	statusRes := httptest.NewRecorder()
	srv.ServeHTTP(statusRes, statusReq)
	if statusRes.Code != http.StatusOK || statusRes.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status response code=%d cache-control=%q body=%s", statusRes.Code, statusRes.Header().Get("Cache-Control"), statusRes.Body.String())
	}
	if body := statusRes.Body.String(); !strings.Contains(body, `"code":0`) || !strings.Contains(body, `"required":true`) {
		t.Fatalf("status body = %s", body)
	}

	bootstrapReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/bootstrap", strings.NewReader(`{"name":"Admin","email":"admin@example.com","password":"Password123","locale":"en-US","timezone":"UTC"}`))
	bootstrapReq.Header.Set("Content-Type", "application/json")
	bootstrapRes := httptest.NewRecorder()
	srv.ServeHTTP(bootstrapRes, bootstrapReq)
	if bootstrapRes.Code != http.StatusOK || bootstrapRes.Header().Get("Set-Cookie") != "" {
		t.Fatalf("bootstrap response code=%d set-cookie=%q body=%s", bootstrapRes.Code, bootstrapRes.Header().Get("Set-Cookie"), bootstrapRes.Body.String())
	}
	if body := bootstrapRes.Body.String(); !strings.Contains(body, `"ok":true`) || !strings.Contains(body, `"requires_login":true`) {
		t.Fatalf("bootstrap body = %s", body)
	}

	repeatReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/bootstrap", strings.NewReader(`{"name":"Second","email":"second@example.com","password":"Password123","locale":"en-US","timezone":"UTC"}`))
	repeatReq.Header.Set("Content-Type", "application/json")
	repeatRes := httptest.NewRecorder()
	srv.ServeHTTP(repeatRes, repeatReq)
	if repeatRes.Code != http.StatusOK || !strings.Contains(repeatRes.Body.String(), `"code":40901`) {
		t.Fatalf("repeat response code=%d body=%s", repeatRes.Code, repeatRes.Body.String())
	}
}

func TestLoginCookieTransportRememberUsesPersistentSecureCookie(t *testing.T) {
	svc, _ := newCookieAuthService(t)
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").POST("/auth/login", svc.Login)

	req := httptest.NewRequest(http.MethodPost, "http://platform.example/api/v1/auth/login",
		strings.NewReader(`{"email":"user@example.com","password":"correct-password","remember":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://console.example")
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("X-Auth-Transport", "cookie")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", res.Code, res.Body.String())
	}
	cookie := res.Result().Cookies()[0]
	if !cookie.Secure || cookie.MaxAge <= 0 || cookie.Expires.IsZero() {
		t.Fatalf("remember=true forwarded HTTPS cookie = %#v", cookie)
	}
	if cookie.MaxAge > 7*24*60*60 {
		t.Fatalf("cookie MaxAge = %d, exceeds refresh session expiry", cookie.MaxAge)
	}
}

func TestLoginBodyTransportRetainsRefreshTokenCompatibility(t *testing.T) {
	svc, _ := newCookieAuthService(t)
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").POST("/auth/login", svc.Login)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"email":"user@example.com","password":"correct-password","remember":false}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)

	if len(res.Result().Cookies()) != 0 {
		t.Fatalf("body transport unexpectedly wrote cookies: %#v", res.Result().Cookies())
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Data["refresh_token"] == "" {
		t.Fatalf("body transport omitted refresh_token: %s", res.Body.String())
	}
}

func TestRefreshCookieTransportRotatesAndLogoutClearsCookie(t *testing.T) {
	svc, sessions := newCookieAuthService(t)
	srv := transporthttp.NewServer()
	route := srv.Route("/api/v1")
	route.POST("/auth/login", svc.Login)
	route.POST("/auth/refresh", svc.RefreshToken)
	route.POST("/auth/logout", svc.Logout)

	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"email":"user@example.com","password":"correct-password","remember":false}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("X-Auth-Transport", "cookie")
	loginRes := httptest.NewRecorder()
	srv.ServeHTTP(loginRes, loginReq)
	original := loginRes.Result().Cookies()[0]

	refreshReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", strings.NewReader(`{}`))
	refreshReq.Header.Set("Content-Type", "application/json")
	refreshReq.Header.Set("X-Auth-Transport", "cookie")
	refreshReq.AddCookie(original)
	refreshRes := httptest.NewRecorder()
	srv.ServeHTTP(refreshRes, refreshReq)

	if refreshRes.Code != http.StatusOK {
		t.Fatalf("refresh status = %d, body=%s", refreshRes.Code, refreshRes.Body.String())
	}
	rotated := refreshRes.Result().Cookies()[0]
	if rotated.Value == original.Value || rotated.MaxAge != 0 {
		t.Fatalf("rotated session cookie = %#v, original=%#v", rotated, original)
	}
	if len(sessions.byHash) != 2 {
		t.Fatalf("session rotation count = %d, want 2", len(sessions.byHash))
	}
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(refreshRes.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if _, exists := envelope.Data["refresh_token"]; exists {
		t.Fatalf("refresh response leaked token: %s", refreshRes.Body.String())
	}

	logoutReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", strings.NewReader(`{}`))
	logoutReq.Header.Set("Content-Type", "application/json")
	logoutReq.Header.Set("X-Auth-Transport", "cookie")
	logoutReq.AddCookie(rotated)
	logoutRes := httptest.NewRecorder()
	srv.ServeHTTP(logoutRes, logoutReq)

	cleared := logoutRes.Result().Cookies()[0]
	if cleared.Name != refreshCookieName || cleared.MaxAge >= 0 || !cleared.Expires.Before(time.Now()) {
		t.Fatalf("logout did not clear refresh cookie: %#v", cleared)
	}
}

func TestRefreshCookieTransportRejectsCrossSiteRequest(t *testing.T) {
	svc, _ := newCookieAuthService(t)
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").POST("/auth/refresh", svc.RefreshToken)

	req := httptest.NewRequest(http.MethodPost, "https://platform.example/api/v1/auth/refresh", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Auth-Transport", "cookie")
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.AddCookie(&http.Cookie{Name: refreshCookieName, Value: "s.rt_stolen"})
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)

	if res.Code != http.StatusForbidden {
		t.Fatalf("cross-site refresh status = %d, body=%s", res.Code, res.Body.String())
	}
}

func TestRefreshCookieTransportAcceptsCORSAllowlistedOrigin(t *testing.T) {
	svc, _ := newCookieAuthService(t)
	srv := transporthttp.NewServer()
	route := srv.Route("/api/v1")
	route.POST("/auth/login", svc.Login)
	route.POST("/auth/refresh", svc.RefreshToken)
	handler := middleware.CORSFilter("https://console.example")(srv)

	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login",
		strings.NewReader(`{"email":"user@example.com","password":"correct-password","remember":false}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("X-Auth-Transport", "cookie")
	loginRes := httptest.NewRecorder()
	handler.ServeHTTP(loginRes, loginReq)

	refreshReq := httptest.NewRequest(http.MethodPost, "http://platform.internal/api/v1/auth/refresh", strings.NewReader(`{}`))
	refreshReq.Header.Set("Content-Type", "application/json")
	refreshReq.Header.Set("Origin", "https://console.example")
	refreshReq.Header.Set("Sec-Fetch-Site", "same-site")
	refreshReq.Header.Set("X-Auth-Transport", "cookie")
	refreshReq.AddCookie(loginRes.Result().Cookies()[0])
	refreshRes := httptest.NewRecorder()
	handler.ServeHTTP(refreshRes, refreshReq)

	if refreshRes.Code != http.StatusOK {
		t.Fatalf("allowlisted refresh status = %d, body=%s", refreshRes.Code, refreshRes.Body.String())
	}
	if got := refreshRes.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Fatalf("credentialed CORS = %q, want true", got)
	}
}

func TestLogoutCookieTransportClearsStaleCookieIdempotently(t *testing.T) {
	svc, _ := newCookieAuthService(t)
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").POST("/auth/logout", svc.Logout)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Auth-Transport", "cookie")
	req.AddCookie(&http.Cookie{Name: refreshCookieName, Value: "stale"})
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)

	if res.Code != http.StatusOK {
		t.Fatalf("stale-cookie logout status = %d, body=%s", res.Code, res.Body.String())
	}
	cleared := res.Result().Cookies()[0]
	if cleared.Name != refreshCookieName || cleared.MaxAge >= 0 {
		t.Fatalf("stale-cookie logout did not clear cookie: %#v", cleared)
	}
}
