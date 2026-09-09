package data

import (
	"crypto/tls"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/redis/go-redis/v9"
)

func TestRedisOptionsTLS(t *testing.T) {
	t.Parallel()

	plain := redisOptions(&conf.Redis{Addr: "127.0.0.1:6379", DB: 1})
	if plain.TLSConfig != nil {
		t.Fatalf("expected nil TLSConfig when tls=false")
	}
	if plain.Addr != "127.0.0.1:6379" || plain.DB != 1 {
		t.Fatalf("unexpected plain options: %+v", plain)
	}

	secure := redisOptions(&conf.Redis{
		Addr:     "master.example.cache.amazonaws.com:6379",
		Password: "secret",
		TLS:      true,
	})
	if secure.TLSConfig == nil {
		t.Fatal("expected TLSConfig when tls=true")
	}
	if secure.TLSConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf("MinVersion=%v want TLS1.2", secure.TLSConfig.MinVersion)
	}
	if secure.Password != "secret" {
		t.Fatalf("password not preserved")
	}

	if redisOptions(nil).TLSConfig != nil {
		t.Fatal("nil redis config must not enable TLS")
	}
}

func TestNewRedisUniversalClientSelectsStandaloneOrCluster(t *testing.T) {
	standalone := newRedisUniversalClient(&conf.Redis{Addr: "127.0.0.1:6379"})
	t.Cleanup(func() { _ = standalone.Close() })
	if _, ok := standalone.(*redis.Client); !ok {
		t.Fatalf("single address client = %T, want *redis.Client", standalone)
	}

	cluster := newRedisUniversalClient(&conf.Redis{Addr: "node-a:6379, node-b:6379"})
	t.Cleanup(func() { _ = cluster.Close() })
	if got, ok := cluster.(*redis.ClusterClient); !ok {
		t.Fatalf("seed-list client = %T, want *redis.ClusterClient", cluster)
	} else if len(got.Options().Addrs) != 2 {
		t.Fatalf("cluster addrs = %#v", got.Options().Addrs)
	}
}
