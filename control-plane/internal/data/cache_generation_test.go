package data

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/redis/go-redis/v9"
)

func TestWorkspaceACLCacheRejectsFillAfterConcurrentInvalidation(t *testing.T) {
	t.Parallel()
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &workspaceACLCache{rdb: rdb}
	ctx := context.Background()

	_, ok, generation := cache.GetAccess(ctx, 1, 2)
	if ok {
		t.Fatal("empty cache unexpectedly hit")
	}
	cache.Invalidate(ctx, 1, 2)
	if cache.SetAccess(ctx, 1, 2, &biz.WorkspaceAccess{Role: biz.RoleAdmin, MemberID: 3}, generation) {
		t.Fatal("stale access filled after a concurrent invalidation")
	}
	_, ok, current := cache.GetAccess(ctx, 1, 2)
	if ok || current == generation {
		t.Fatalf("post-invalidation cache = ok=%v generation=%d, old=%d", ok, current, generation)
	}
}

func TestNotificationCacheRejectsFillAfterConcurrentInvalidation(t *testing.T) {
	t.Parallel()
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &notificationCache{rdb: rdb}
	ctx := context.Background()

	_, ok, generation := cache.GetUnread(ctx, 1)
	if ok {
		t.Fatal("empty cache unexpectedly hit")
	}
	cache.Invalidate(ctx, 1)
	if cache.SetUnread(ctx, 1, 9, generation) {
		t.Fatal("stale unread count filled after a concurrent invalidation")
	}
	_, ok, current := cache.GetUnread(ctx, 1)
	if ok || current == generation {
		t.Fatalf("post-invalidation cache = ok=%v generation=%d, old=%d", ok, current, generation)
	}
}

func TestNotificationCachePreservesGenerationAfterValueExpiry(t *testing.T) {
	t.Parallel()
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	cache := &notificationCache{rdb: rdb}
	ctx := context.Background()

	cache.Invalidate(ctx, 8)
	_, ok, generation := cache.GetUnread(ctx, 8)
	if ok || generation == 0 {
		t.Fatalf("invalidated cache = ok=%v generation=%d", ok, generation)
	}
	if !cache.SetUnread(ctx, 8, 4, generation) {
		t.Fatal("current generation fill was rejected")
	}
	count, ok, filledGeneration := cache.GetUnread(ctx, 8)
	if !ok || count != 4 || filledGeneration != generation {
		t.Fatalf("filled cache = count=%d ok=%v generation=%d", count, ok, filledGeneration)
	}
	if err := rdb.HSet(ctx, notifKey(8), versionedCacheExpiresAtField, "0").Err(); err != nil {
		t.Fatal(err)
	}
	_, ok, afterExpiry := cache.GetUnread(ctx, 8)
	if ok || afterExpiry != generation {
		t.Fatalf("expired cache = ok=%v generation=%d, want generation %d", ok, afterExpiry, generation)
	}
}
