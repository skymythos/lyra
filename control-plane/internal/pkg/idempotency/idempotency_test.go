package idempotency

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestBeginAllowsExactlyOneConcurrentFirstExecution(t *testing.T) {
	t.Parallel()

	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := NewStore(rdb)
	ctx := context.Background()

	const callers = 16
	start := make(chan struct{})
	claims := make(chan *Claim, callers)
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			record, claim, err := store.Begin(ctx, 7, "POST /api/v1/apikey/create", "same-key")
			if record != nil {
				errs <- errors.New("first wave unexpectedly replayed a completed response")
				return
			}
			if err != nil && !errors.Is(err, ErrInProgress) {
				errs <- err
				return
			}
			claims <- claim
		}()
	}
	close(start)
	wg.Wait()
	close(claims)
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var winner *Claim
	var winners atomic.Int32
	for claim := range claims {
		if claim != nil {
			winner = claim
			winners.Add(1)
		}
	}
	if winners.Load() != 1 {
		t.Fatalf("winning claims = %d, want 1", winners.Load())
	}
	if err := store.Complete(ctx, winner, 201, json.RawMessage(`{"id":"key_1"}`)); err != nil {
		t.Fatal(err)
	}
	record, claim, err := store.Begin(ctx, 7, "POST /api/v1/apikey/create", "same-key")
	if err != nil || claim != nil || record == nil || record.Status != 201 {
		t.Fatalf("completed replay = record=%#v claim=%#v err=%v", record, claim, err)
	}
}

func TestExpiredClaimCannotAbortReplacementOwner(t *testing.T) {
	t.Parallel()

	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	store := NewStore(rdb)
	ctx := context.Background()

	_, first, err := store.Begin(ctx, 9, "POST /api/v1/apikey/create", "takeover-key")
	if err != nil || first == nil {
		t.Fatalf("first begin = claim=%#v err=%v", first, err)
	}
	server.FastForward(PendingTTL + time.Millisecond)
	_, replacement, err := store.Begin(ctx, 9, "POST /api/v1/apikey/create", "takeover-key")
	if err != nil || replacement == nil {
		t.Fatalf("replacement begin = claim=%#v err=%v", replacement, err)
	}
	if err := store.Abort(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := store.Complete(ctx, replacement, 201, json.RawMessage(`{"id":"key_2"}`)); err != nil {
		t.Fatalf("replacement owner lost after stale abort: %v", err)
	}
}
