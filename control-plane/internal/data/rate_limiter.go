package data

import (
	"context"
	"fmt"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/service"
	"github.com/redis/go-redis/v9"
)

// tokenBucketLimiter implements service.RateLimiter using a Redis fixed-window
// counter for account security and public catalog abuse protection.
type tokenBucketLimiter struct {
	rdb redis.UniversalClient
}

const fixedWindowAllowScript = `
local count = redis.call("INCR", KEYS[1])
local ttl = redis.call("PTTL", KEYS[1])
if count == 1 or ttl < 0 then
  redis.call("PEXPIRE", KEYS[1], ARGV[2])
end
if count <= tonumber(ARGV[1]) then
  return 1
end
return 0
`

// NewRateLimiter builds the Redis-backed rate limiter and exposes it via the
// service.RateLimiter interface for interface compatibility.
func NewRateLimiter(data *Data) service.RateLimiter {
	return &tokenBucketLimiter{rdb: data.rdb}
}

// Allow returns true when the current key has room in the window. Uses INCR
// on a keyed counter with a TTL matching the window; the first hit sets TTL.
func (l *tokenBucketLimiter) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, error) {
	if l == nil || l.rdb == nil {
		return true, nil
	}
	if limit < 1 || window <= 0 {
		return false, fmt.Errorf("rate limit and window must be positive")
	}
	allowed, err := l.rdb.Eval(ctx, fixedWindowAllowScript, []string{key}, limit, window.Milliseconds()).Int()
	if err != nil {
		return false, err
	}
	return allowed == 1, nil
}

// RetryAfter returns the remaining fixed-window duration for response hints.
func (l *tokenBucketLimiter) RetryAfter(ctx context.Context, key string) (time.Duration, error) {
	if l == nil || l.rdb == nil {
		return 0, nil
	}
	return l.rdb.PTTL(ctx, key).Result()
}
