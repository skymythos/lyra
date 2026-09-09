package data

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/redis/go-redis/v9"
)

const workerMembershipKey = "platform:{background-workers}:members"

var refreshWorkerMembershipScript = redis.NewScript(`
local redis_time = redis.call('TIME')
local now = tonumber(redis_time[1]) * 1000 + math.floor(tonumber(redis_time[2]) / 1000)
local expires_at = now + tonumber(ARGV[2])
redis.call('ZADD', KEYS[1], expires_at, ARGV[1])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
redis.call('PEXPIRE', KEYS[1], tonumber(ARGV[2]) * 2)
return redis.call('ZRANGEBYSCORE', KEYS[1], '(' .. now, '+inf')
`)

type workerMembershipStore struct{ rdb redis.UniversalClient }

func NewWorkerMembershipStore(data *Data) biz.WorkerMembershipStore {
	return &workerMembershipStore{rdb: data.rdb}
}

func (s *workerMembershipStore) Refresh(ctx context.Context, memberID string, ttl time.Duration) ([]string, error) {
	memberID = strings.TrimSpace(memberID)
	if memberID == "" || ttl <= 0 {
		return nil, errors.New("worker membership requires member id and positive ttl")
	}
	return refreshWorkerMembershipScript.Run(ctx, s.rdb, []string{workerMembershipKey}, memberID, ttl.Milliseconds()).StringSlice()
}

func (s *workerMembershipStore) Remove(ctx context.Context, memberID string) error {
	memberID = strings.TrimSpace(memberID)
	if memberID == "" {
		return nil
	}
	return s.rdb.ZRem(ctx, workerMembershipKey, memberID).Err()
}
