package data

import (
	"crypto/tls"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/redis/go-redis/v9"
)

// newRedisUniversalClient supports both a standalone address and a
// comma-separated Valkey/Redis Cluster seed list without changing the
// repository interfaces that consume Redis.
func newRedisUniversalClient(c *conf.Redis) redis.UniversalClient {
	return redisClient(redisOptions(c))
}

func newLyraContentRedis(c *conf.Redis) redis.UniversalClient {
	opts := redisOptions(c)
	opts.ContextTimeoutEnabled = true
	opts.MaxRetries = -1
	opts.DialTimeout = 150 * time.Millisecond
	opts.ReadTimeout = opts.DialTimeout
	opts.WriteTimeout = opts.DialTimeout
	opts.PoolTimeout = opts.DialTimeout
	return redisClient(opts)
}

func redisClient(opts *redis.Options) redis.UniversalClient {
	rawAddrs := strings.Split(opts.Addr, ",")
	addrs := make([]string, 0, len(rawAddrs))
	for _, addr := range rawAddrs {
		if addr = strings.TrimSpace(addr); addr != "" {
			addrs = append(addrs, addr)
		}
	}
	if len(addrs) <= 1 {
		if len(addrs) == 1 {
			opts.Addr = addrs[0]
		}
		return redis.NewClient(opts)
	}
	return redis.NewClusterClient(&redis.ClusterOptions{
		ContextTimeoutEnabled: opts.ContextTimeoutEnabled,
		MaxRetries:            opts.MaxRetries,
		PoolTimeout:           opts.PoolTimeout,
		Addrs:                 addrs,
		Password:              opts.Password,
		DialTimeout:           opts.DialTimeout,
		ReadTimeout:           opts.ReadTimeout,
		WriteTimeout:          opts.WriteTimeout,
		PoolSize:              opts.PoolSize,
		TLSConfig:             opts.TLSConfig,
	})
}

// redisOptions builds go-redis options from bootstrap Redis config.
// When TLS is enabled, the client uses TLS 1.2+ like tclaw-gateway REDIS_TLS.
func redisOptions(c *conf.Redis) *redis.Options {
	opts := &redis.Options{}
	if c == nil {
		return opts
	}
	opts.Addr = c.Addr
	opts.Password = c.Password
	opts.DB = c.DB
	if c.TLS {
		opts.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	return opts
}
