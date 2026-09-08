package data

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/apigo-labs/gateway-control-plane/internal/data/apikeycache"
	"github.com/redis/go-redis/v9"
)

func TestAPIKeySpendReaderUsesWorkspaceTimezoneProjection(t *testing.T) {
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	ctx := context.Background()
	instant := time.Date(2026, 8, 3, 16, 30, 0, 0, time.UTC) // Shanghai 2026-08-04 00:30

	rdb.HSet(ctx, "rl:apikey:8:cfg", "workspace_id", 7, apikeycache.SpendTimezoneField, "America/New_York", apikeycache.CfgFieldGen, 1)
	rdb.HSet(ctx, apikeycache.KeyWorkspaceSpendProjection(7), apikeycache.WorkspaceSpendTimezoneField, "Asia/Shanghai", apikeycache.SpendProjectionVersionField, 2)
	currentKey, _ := apikeycache.KeySpendDayInTimezone(8, instant, "Asia/Shanghai")
	previousKey, _ := apikeycache.KeySpendDateInTimezone(8, "2026-08-03", "Asia/Shanghai")
	rdb.HSet(ctx, currentKey, apikeycache.SpendFieldCents, 3)
	rdb.HSet(ctx, previousKey, apikeycache.SpendFieldCents, 5)
	// A stale legacy UTC bucket must not leak into the timezone-aware view.
	rdb.HSet(ctx, apikeycache.KeySpendDay(8, instant), apikeycache.SpendFieldCents, 999)

	reader := &apiKeySpendReader{rdb: rdb, now: func() time.Time { return instant }}
	got, err := reader.Spend(ctx, []int64{8})
	if err != nil {
		t.Fatal(err)
	}
	if got[8].DayUsdCents != 3 || got[8].D7UsdCents != 8 || got[8].D30UsdCents != 8 {
		t.Fatalf("spend = %+v, want day=3 d7=8 d30=8", got[8])
	}
}

func TestAPIKeySpendReaderFallsBackToLegacyUTCWithoutTimezoneField(t *testing.T) {
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	ctx := context.Background()
	instant := time.Date(2026, 8, 3, 16, 30, 0, 0, time.UTC)
	rdb.HSet(ctx, "rl:apikey:8:cfg", "workspace_id", 7, apikeycache.CfgFieldGen, 1)
	rdb.HSet(ctx, apikeycache.KeySpendDay(8, instant), apikeycache.SpendFieldCents, 7)

	reader := &apiKeySpendReader{rdb: rdb, now: func() time.Time { return instant }}
	got, err := reader.Spend(ctx, []int64{8})
	if err != nil || got[8].DayUsdCents != 7 {
		t.Fatalf("legacy spend = %+v, err=%v", got[8], err)
	}
}

func TestAPIKeySpendReaderReturnsRedisFailureInsteadOfShowingZero(t *testing.T) {
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	if err := rdb.Close(); err != nil {
		t.Fatal(err)
	}
	reader := &apiKeySpendReader{rdb: rdb, now: time.Now}
	if _, err := reader.Spend(context.Background(), []int64{8}); err == nil {
		t.Fatal("closed Redis client must surface an error")
	}
}
