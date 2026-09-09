package service

import (
	"context"
	"errors"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type authLimiterStub struct {
	allowed bool
	err     error
}

type acceptingTurnstileVerifier struct{}

func (acceptingTurnstileVerifier) Verify(context.Context, string, string) error { return nil }

func (l authLimiterStub) Allow(context.Context, string, int, time.Duration) (bool, error) {
	return l.allowed, l.err
}

type authLimiterCall struct {
	key    string
	limit  int
	window time.Duration
}

type recordingAuthLimiter struct {
	calls []authLimiterCall
}

func (l *recordingAuthLimiter) Allow(_ context.Context, key string, limit int, window time.Duration) (bool, error) {
	l.calls = append(l.calls, authLimiterCall{key: key, limit: limit, window: window})
	return true, nil
}

func TestRegisterCodeRateLimitReadsLiveConfig(t *testing.T) {
	limiter := &recordingAuthLimiter{}
	runtime := live.New(&live.Snapshot{AuthRateLimits: conf.AuthRateLimits{
		RegisterCode: conf.AuthRateLimitRule{Enabled: true, EmailLimit: 7, IPLimit: 19, WindowSeconds: 120},
	}})
	svc := &AuthService{uc: &biz.AuthUsecase{}, rateLim: limiter, live: runtime, turnstile: acceptingTurnstileVerifier{}}
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").POST("/auth/register/send_code", svc.SendRegisterCode)
	req := httptest.NewRequest(stdhttp.MethodPost, "/api/v1/auth/register/send_code", strings.NewReader(`{"email":"bad","cf-turnstile-response":"token"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)

	if len(limiter.calls) != 2 {
		t.Fatalf("rate limiter calls = %d, want 2; response=%s", len(limiter.calls), res.Body.String())
	}
	if limiter.calls[0].limit != 7 || limiter.calls[0].window != 120*time.Second ||
		limiter.calls[1].limit != 19 || limiter.calls[1].window != 120*time.Second {
		t.Fatalf("rate limiter calls = %#v", limiter.calls)
	}
	if !strings.Contains(limiter.calls[0].key, "register_code:v0:7:19:120") {
		t.Fatalf("email limiter key = %q, want versioned policy namespace", limiter.calls[0].key)
	}
}

func TestRegisterCodeRateLimitCanBeDisabled(t *testing.T) {
	limiter := &recordingAuthLimiter{}
	runtime := live.New(&live.Snapshot{AuthRateLimits: conf.AuthRateLimits{
		RegisterCode: conf.AuthRateLimitRule{Enabled: false, EmailLimit: 5, IPLimit: 15, WindowSeconds: 3600},
	}})
	svc := &AuthService{uc: &biz.AuthUsecase{}, rateLim: limiter, live: runtime, turnstile: acceptingTurnstileVerifier{}}
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").POST("/auth/register/send_code", svc.SendRegisterCode)
	req := httptest.NewRequest(stdhttp.MethodPost, "/api/v1/auth/register/send_code", strings.NewReader(`{"email":"bad","cf-turnstile-response":"token"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)

	if len(limiter.calls) != 0 {
		t.Fatalf("disabled rate limiter calls = %d, want 0", len(limiter.calls))
	}
}

func TestLoginRateLimitRunsBeforePasswordVerification(t *testing.T) {
	for _, tc := range []struct {
		name string
		lim  RateLimiter
		want int
	}{
		{name: "denied", lim: authLimiterStub{allowed: false}, want: stdhttp.StatusTooManyRequests},
		{name: "backend unavailable", lim: authLimiterStub{err: errors.New("redis down")}, want: stdhttp.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &AuthService{rateLim: tc.lim}
			srv := transporthttp.NewServer()
			srv.Route("/api/v1").POST("/auth/login", svc.Login)
			req := httptest.NewRequest(stdhttp.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"user@example.com","password":"wrong"}`))
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			srv.ServeHTTP(res, req)
			if res.Code != tc.want {
				t.Fatalf("status = %d, want %d; body=%s", res.Code, tc.want, res.Body.String())
			}
			if tc.want == stdhttp.StatusTooManyRequests && res.Header().Get("Retry-After") != "900" {
				t.Fatalf("Retry-After = %q", res.Header().Get("Retry-After"))
			}
		})
	}
}

type retryAfterAuthLimiter struct {
	remaining time.Duration
}

func (l retryAfterAuthLimiter) Allow(context.Context, string, int, time.Duration) (bool, error) {
	return false, nil
}

func (l retryAfterAuthLimiter) RetryAfter(context.Context, string) (time.Duration, error) {
	return l.remaining, nil
}

func TestAuthRateLimitRetryAfterUsesRemainingWindow(t *testing.T) {
	svc := &AuthService{rateLim: retryAfterAuthLimiter{remaining: 61*time.Second + time.Millisecond}}
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").POST("/auth/login", svc.Login)
	req := httptest.NewRequest(stdhttp.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"user@example.com","password":"wrong"}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)
	if res.Code != stdhttp.StatusTooManyRequests {
		t.Fatalf("status = %d, want %d", res.Code, stdhttp.StatusTooManyRequests)
	}
	if got := res.Header().Get("Retry-After"); got != "62" {
		t.Fatalf("Retry-After = %q, want 62", got)
	}
}
