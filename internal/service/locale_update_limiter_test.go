package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

func TestLocaleUpdateLimiterStrictRollingWindow(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	limiter := newLocaleUpdateLimiter(10, 2, time.Minute, func() time.Time { return now })

	for i := 0; i < 2; i++ {
		allowed, retryAfter := limiter.Allow(101)
		if !allowed || retryAfter != 0 {
			t.Fatalf("call %d = allowed %v, retry_after %s; want allowed", i+1, allowed, retryAfter)
		}
	}

	now = now.Add(59*time.Second + 999*time.Millisecond)
	allowed, retryAfter := limiter.Allow(101)
	if allowed {
		t.Fatal("third call inside the rolling minute was allowed")
	}
	if retryAfter != time.Millisecond {
		t.Fatalf("retry_after = %s, want 1ms", retryAfter)
	}

	now = now.Add(time.Millisecond)
	allowed, retryAfter = limiter.Allow(101)
	if !allowed || retryAfter != 0 {
		t.Fatalf("call at exact rolling-window expiry = allowed %v, retry_after %s", allowed, retryAfter)
	}
}

func TestDefaultLocaleUpdateLimiterPolicy(t *testing.T) {
	limiter := newDefaultLocaleUpdateLimiter()
	if limiter.capacity != 10_000 || limiter.limit != 2 || limiter.window != time.Minute {
		t.Fatalf("default locale limiter = capacity %d, limit %d, window %s", limiter.capacity, limiter.limit, limiter.window)
	}
}

func TestLocaleUpdateLimiterRejectsInvalidConstruction(t *testing.T) {
	if limiter := newLocaleUpdateLimiter(0, 2, time.Minute, time.Now); limiter != nil {
		t.Fatal("zero-capacity limiter should fail closed during construction")
	}
}

func TestDefaultLocaleUpdateLimiterBoundsCacheAtTenThousandUsers(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	limiter := newLocaleUpdateLimiter(10_000, 2, time.Minute, func() time.Time { return now })
	for userID := int64(1); userID <= 10_001; userID++ {
		if allowed, _ := limiter.Allow(userID); !allowed {
			t.Fatalf("user %d first call was denied", userID)
		}
	}
	if got := len(limiter.entries); got != 10_000 {
		t.Fatalf("cache entries = %d, want 10000", got)
	}
	if _, ok := limiter.entries[1]; ok {
		t.Fatal("oldest user was not evicted at capacity")
	}
}

func TestLocaleUpdateLimiterIsolatesUsersAndEvictsLeastRecentlyUsed(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	limiter := newLocaleUpdateLimiter(2, 2, time.Minute, func() time.Time { return now })

	if allowed, _ := limiter.Allow(1); !allowed {
		t.Fatal("user 1 first call was denied")
	}
	if allowed, _ := limiter.Allow(2); !allowed {
		t.Fatal("user 2 first call was denied")
	}
	if allowed, _ := limiter.Allow(1); !allowed {
		t.Fatal("user 1 second call was denied")
	}
	if allowed, _ := limiter.Allow(3); !allowed {
		t.Fatal("user 3 first call was denied")
	}

	if _, ok := limiter.entries[2]; ok {
		t.Fatal("least recently used user 2 was not evicted")
	}
	if _, ok := limiter.entries[1]; !ok {
		t.Fatal("recently used user 1 was evicted")
	}
	if _, ok := limiter.entries[3]; !ok {
		t.Fatal("new user 3 is missing from the cache")
	}

	if allowed, _ := limiter.Allow(2); !allowed {
		t.Fatal("evicted user should start with a fresh window")
	}
}

func TestLocaleUpdateLimiterConcurrentCallsAllowExactlyTwo(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	limiter := newLocaleUpdateLimiter(10, 2, time.Minute, func() time.Time { return now })

	var allowed atomic.Int64
	var wg sync.WaitGroup
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ok, _ := limiter.Allow(101); ok {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()

	if got := allowed.Load(); got != 2 {
		t.Fatalf("allowed calls = %d, want 2", got)
	}
}

func TestUpdateLocaleReturnsRateLimitEnvelopeBeforeBinding(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	limiter := newLocaleUpdateLimiter(10, 2, time.Minute, func() time.Time { return now })
	userID := int64(101)
	for range 2 {
		if allowed, _ := limiter.Allow(userID); !allowed {
			t.Fatal("failed to prime locale limiter")
		}
	}

	svc := &AuthService{localeLim: limiter}
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").POST("/account/locale/update", svc.UpdateLocale)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/account/locale/update", strings.NewReader("not-json"))
	req = req.WithContext(context.WithValue(req.Context(), middleware.CtxUserID, idcodec.Encode(idcodec.PrefixUser, userID)))
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)

	if res.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429; body=%s", res.Code, res.Body.String())
	}
	if got := res.Header().Get("Retry-After"); got != "60" {
		t.Fatalf("Retry-After = %q, want 60", got)
	}
	if body := res.Body.String(); !strings.Contains(body, `"code":42901`) || !strings.Contains(body, `"message":"too many locale update attempts"`) {
		t.Fatalf("unexpected rate-limit envelope: %s", body)
	}
}

func TestUpdateLocaleAllowsTwoCallsPerUserThenRejectsThird(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	svc, _ := newCookieAuthService(t)
	svc.localeLim = newLocaleUpdateLimiter(10, 2, time.Minute, func() time.Time { return now })
	srv := transporthttp.NewServer()
	srv.Route("/api/v1").POST("/account/locale/update", svc.UpdateLocale)

	for call := 1; call <= 3; call++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/account/locale/update", strings.NewReader(`{"locale":"en-US"}`))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(context.WithValue(req.Context(), middleware.CtxUserID, idcodec.Encode(idcodec.PrefixUser, 7)))
		res := httptest.NewRecorder()
		srv.ServeHTTP(res, req)

		want := http.StatusOK
		if call == 3 {
			want = http.StatusTooManyRequests
		}
		if res.Code != want {
			t.Fatalf("call %d status = %d, want %d; body=%s", call, res.Code, want, res.Body.String())
		}
	}
}
