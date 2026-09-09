package data

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestWorkerMembershipStoreRefreshExpiresAndRemovesMembers(t *testing.T) {
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	store := &workerMembershipStore{rdb: rdb}
	ctx := context.Background()

	members, err := store.Refresh(ctx, "pod-a/boot-a", 20*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 1 || members[0] != "pod-a/boot-a" {
		t.Fatalf("members = %v", members)
	}

	if err := rdb.ZAdd(ctx, workerMembershipKey, redis.Z{Score: float64(time.Now().Add(-time.Second).UnixMilli()), Member: "stale/boot"}).Err(); err != nil {
		t.Fatal(err)
	}
	members, err = store.Refresh(ctx, "pod-b/boot-b", 20*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 2 || members[0] != "pod-a/boot-a" || members[1] != "pod-b/boot-b" {
		t.Fatalf("active members = %v", members)
	}
	if score := rdb.ZScore(ctx, workerMembershipKey, "stale/boot"); score.Err() != redis.Nil {
		t.Fatalf("stale member still present: score=%v err=%v", score.Val(), score.Err())
	}

	if err := store.Remove(ctx, "pod-a/boot-a"); err != nil {
		t.Fatal(err)
	}
	if score := rdb.ZScore(ctx, workerMembershipKey, "pod-a/boot-a"); score.Err() != redis.Nil {
		t.Fatalf("removed member still present: score=%v err=%v", score.Val(), score.Err())
	}
	if ttl := rdb.PTTL(ctx, workerMembershipKey).Val(); ttl <= 0 || ttl > 40*time.Second {
		t.Fatalf("membership key ttl = %v", ttl)
	}
}
