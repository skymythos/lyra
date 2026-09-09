package data

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/redis/go-redis/v9"
)

// emailCodeRepo stores short-lived email verification codes in Redis. Codes are
// single-use, attempt-bounded, and expire via native TTL.
type emailCodeRepo struct {
	rdb redis.UniversalClient
}

// NewEmailCodeRepo builds the Redis-backed email verification code store.
func NewEmailCodeRepo(data *Data) biz.EmailCodeRepo {
	return &emailCodeRepo{rdb: data.rdb}
}

const emailCodeMaxAttempts = 5

var saveEmailCodeScript = redis.NewScript(`
redis.call("SET", KEYS[1], ARGV[1], "PX", ARGV[2])
redis.call("DEL", KEYS[2])
return 1
`)

// verifyEmailCodeScript returns 1 only to the request that atomically consumes
// the matching code. Failed attempts share the code's remaining TTL and the
// fifth failed guess invalidates both keys.
var verifyEmailCodeScript = redis.NewScript(`
local stored = redis.call("GET", KEYS[1])
if not stored then
  return 0
end
local remaining = redis.call("PTTL", KEYS[1])
if remaining <= 0 then
  redis.call("DEL", KEYS[1], KEYS[2])
  return 0
end
if stored == ARGV[1] then
  redis.call("DEL", KEYS[1], KEYS[2])
  return 1
end
local attempts = redis.call("INCR", KEYS[2])
if attempts == 1 then
  redis.call("PEXPIRE", KEYS[2], remaining)
end
if attempts >= tonumber(ARGV[2]) then
  redis.call("DEL", KEYS[1], KEYS[2])
end
return 0
`)

var cancelEmailCodeScript = redis.NewScript(`
local current = redis.call("GET", KEYS[1])
if not current then
  redis.call("DEL", KEYS[2], KEYS[3])
elseif current == ARGV[1] then
  redis.call("DEL", KEYS[1], KEYS[2], KEYS[3])
end
return 1
`)

func emailCodeHashTag(scene, email string) string {
	sum := sha256.Sum256([]byte(scene + "\x00" + email))
	return "{" + hex.EncodeToString(sum[:16]) + "}"
}

func emailCodeKey(scene, email string) string {
	return "emailcode:" + emailCodeHashTag(scene, email) + ":code"
}
func emailCodeAttemptsKey(scene, email string) string {
	return "emailcode:" + emailCodeHashTag(scene, email) + ":attempts"
}
func emailCodeCooldownKey(scene, email string) string {
	return "emailcode:" + emailCodeHashTag(scene, email) + ":cooldown"
}

func (r *emailCodeRepo) Save(ctx context.Context, scene, email, code string, ttl time.Duration) error {
	if r == nil || r.rdb == nil {
		return nil
	}
	return saveEmailCodeScript.Run(ctx, r.rdb,
		[]string{emailCodeKey(scene, email), emailCodeAttemptsKey(scene, email)},
		code, ttl.Milliseconds()).Err()
}

func (r *emailCodeRepo) Verify(ctx context.Context, scene, email, code string) (bool, error) {
	if r == nil || r.rdb == nil {
		return false, nil
	}
	result, err := verifyEmailCodeScript.Run(ctx, r.rdb,
		[]string{emailCodeKey(scene, email), emailCodeAttemptsKey(scene, email)},
		code, emailCodeMaxAttempts).Int()
	if err != nil {
		return false, err
	}
	return result == 1, nil
}

func (r *emailCodeRepo) Cooldown(ctx context.Context, scene, email string, window time.Duration) (bool, error) {
	if r == nil || r.rdb == nil {
		return true, nil
	}
	ok, err := r.rdb.SetNX(ctx, emailCodeCooldownKey(scene, email), "1", window).Result()
	if err != nil {
		return false, err
	}
	return ok, nil
}

func (r *emailCodeRepo) Cancel(ctx context.Context, scene, email, expectedCode string) error {
	if r == nil || r.rdb == nil {
		return nil
	}
	return cancelEmailCodeScript.Run(ctx, r.rdb, []string{
		emailCodeKey(scene, email), emailCodeAttemptsKey(scene, email), emailCodeCooldownKey(scene, email),
	}, expectedCode).Err()
}
