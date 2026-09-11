package service

import (
	"context"
	"errors"
	stdhttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type authLimiterStub struct {
	allowed bool
	err     error
}

func (l authLimiterStub) Allow(context.Context, string, int, time.Duration) (bool, error) {
	return l.allowed, l.err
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
