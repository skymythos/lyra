package data

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/redis/go-redis/v9"
)

// workspaceACLCache caches (user, workspace) -> role in Redis for 60s (§3.4).
// An empty-string role is cached to short-circuit repeated non-member checks.
type workspaceACLCache struct {
	rdb redis.UniversalClient
}

// NewWorkspaceACLCache builds the Redis-backed ACL cache.
func NewWorkspaceACLCache(data *Data) biz.WorkspaceACLCache {
	return &workspaceACLCache{rdb: data.rdb}
}

const aclTTL = 60 * time.Second

const versionedCacheValueField = "value"
const versionedCacheGenerationField = "generation"
const versionedCacheExpiresAtField = "expires_at_ms"
const versionedCacheGenerationTTL = 24 * time.Hour

var readVersionedCacheScript = redis.NewScript(`
local value = redis.call('HGET', KEYS[1], ARGV[1])
local generation = redis.call('HGET', KEYS[1], ARGV[2]) or '0'
local expires_at = tonumber(redis.call('HGET', KEYS[1], ARGV[3]) or '0')
local redis_time = redis.call('TIME')
local now = tonumber(redis_time[1]) * 1000 + math.floor(tonumber(redis_time[2]) / 1000)
if value and expires_at <= now then
  redis.call('HDEL', KEYS[1], ARGV[1], ARGV[3])
  value = false
end
return {value or false, generation}
`)

var fillVersionedCacheScript = redis.NewScript(`
local generation = redis.call('HGET', KEYS[1], ARGV[2]) or '0'
if generation ~= ARGV[4] then
  return 0
end
local redis_time = redis.call('TIME')
local now = tonumber(redis_time[1]) * 1000 + math.floor(tonumber(redis_time[2]) / 1000)
redis.call('HSET', KEYS[1], ARGV[1], ARGV[5], ARGV[3], now + tonumber(ARGV[6]))
redis.call('EXPIRE', KEYS[1], ARGV[7])
return 1
`)

var invalidateVersionedCacheScript = redis.NewScript(`
redis.call('HINCRBY', KEYS[1], ARGV[1], 1)
redis.call('HDEL', KEYS[1], ARGV[2], ARGV[3])
redis.call('EXPIRE', KEYS[1], ARGV[4])
return 1
`)

func aclKey(userID, workspaceID int64) string {
	return fmt.Sprintf("ws_member:v3:%d:%d", userID, workspaceID)
}

func legacyACLKey(userID, workspaceID int64) string {
	return fmt.Sprintf("ws_member:v2:%d:%d", userID, workspaceID)
}

func (c *workspaceACLCache) GetAccess(ctx context.Context, userID, workspaceID int64) (*biz.WorkspaceAccess, bool, int64) {
	if c == nil || c.rdb == nil {
		return nil, false, 0
	}
	raw, err := readVersionedCacheScript.Run(ctx, c.rdb, []string{aclKey(userID, workspaceID)},
		versionedCacheValueField, versionedCacheGenerationField, versionedCacheExpiresAtField).Slice()
	if err != nil || len(raw) != 2 {
		return nil, false, 0
	}
	generation, _ := strconv.ParseInt(fmt.Sprint(raw[1]), 10, 64)
	if raw[0] == nil || raw[0] == false {
		return nil, false, generation
	}
	v := fmt.Sprint(raw[0])
	if v == "-" { // sentinel for "cached non-member"
		return nil, true, generation
	}
	parts := strings.Split(v, ":")
	if len(parts) != 3 {
		return nil, false, generation
	}
	memberID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return nil, false, generation
	}
	return &biz.WorkspaceAccess{Role: parts[0], MemberID: memberID, IsCreator: parts[2] == "1"}, true, generation
}

func (c *workspaceACLCache) SetAccess(ctx context.Context, userID, workspaceID int64, access *biz.WorkspaceAccess, expectedGeneration int64) bool {
	if c == nil || c.rdb == nil {
		return false
	}
	val := "-"
	if access != nil {
		creator := "0"
		if access.IsCreator {
			creator = "1"
		}
		val = fmt.Sprintf("%s:%d:%s", access.Role, access.MemberID, creator)
	}
	ok, err := fillVersionedCacheScript.Run(ctx, c.rdb, []string{aclKey(userID, workspaceID)},
		versionedCacheValueField, versionedCacheGenerationField, versionedCacheExpiresAtField,
		strconv.FormatInt(expectedGeneration, 10), val, aclTTL.Milliseconds(),
		strconv.FormatInt(int64(versionedCacheGenerationTTL/time.Second), 10)).Int64()
	return err == nil && ok == 1
}

func (c *workspaceACLCache) Invalidate(ctx context.Context, userID, workspaceID int64) {
	if c == nil || c.rdb == nil {
		return
	}
	_ = invalidateVersionedCacheScript.Run(ctx, c.rdb, []string{aclKey(userID, workspaceID)},
		versionedCacheGenerationField, versionedCacheValueField, versionedCacheExpiresAtField,
		strconv.FormatInt(int64(versionedCacheGenerationTTL/time.Second), 10)).Err()
	// Keep mutations from new replicas visible to old replicas during rollout.
	_ = c.rdb.Del(ctx, legacyACLKey(userID, workspaceID)).Err()
}
