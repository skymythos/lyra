package data

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestRateLimiterFixedWindowDoesNotRefreshTTL(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	limiter := &tokenBucketLimiter{rdb: client}
	ctx := context.Background()
	key := "rl:test:fixed-window"
	window := time.Hour

	allowed, err := limiter.Allow(ctx, key, 2, window)
	if err != nil || !allowed {
		t.Fatalf("first Allow() = %v, %v; want true, nil", allowed, err)
	}
	if got := server.TTL(key); got != window {
		t.Fatalf("first TTL = %v, want %v", got, window)
	}

	server.FastForward(10 * time.Minute)
	allowed, err = limiter.Allow(ctx, key, 2, window)
	if err != nil || !allowed {
		t.Fatalf("second Allow() = %v, %v; want true, nil", allowed, err)
	}
	if got := server.TTL(key); got != 50*time.Minute {
		t.Fatalf("TTL after allowed repeat = %v, want %v", got, 50*time.Minute)
	}

	allowed, err = limiter.Allow(ctx, key, 2, window)
	if err != nil || allowed {
		t.Fatalf("limited Allow() = %v, %v; want false, nil", allowed, err)
	}
	if got := server.TTL(key); got != 50*time.Minute {
		t.Fatalf("TTL after rejection = %v, want %v", got, 50*time.Minute)
	}

	server.FastForward(50 * time.Minute)
	allowed, err = limiter.Allow(ctx, key, 2, window)
	if err != nil || !allowed {
		t.Fatalf("Allow() after expiry = %v, %v; want true, nil", allowed, err)
	}
	if got := server.TTL(key); got != window {
		t.Fatalf("reset TTL = %v, want %v", got, window)
	}
}

func TestRateLimiterConcurrentRequestsAllowExactlyLimit(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	limiter := &tokenBucketLimiter{rdb: client}

	const requests = 40
	const limit = 7
	var allowed atomic.Int64
	var wg sync.WaitGroup
	wg.Add(requests)
	for range requests {
		go func() {
			defer wg.Done()
			ok, err := limiter.Allow(context.Background(), "rl:test:concurrent", limit, time.Minute)
			if err != nil {
				t.Errorf("Allow() error = %v", err)
				return
			}
			if ok {
				allowed.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := allowed.Load(); got != limit {
		t.Fatalf("allowed = %d, want %d", got, limit)
	}
}

func TestRateLimiterRejectsInvalidParameters(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	limiter := &tokenBucketLimiter{rdb: client}

	if _, err := limiter.Allow(context.Background(), "rl:test:invalid", 0, time.Hour); err == nil {
		t.Fatal("Allow() accepted zero limit")
	}
	if _, err := limiter.Allow(context.Background(), "rl:test:invalid", 1, 0); err == nil {
		t.Fatal("Allow() accepted zero window")
	}
}
