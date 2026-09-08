package data

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestEmailCodeKeysShareOpaqueClusterHashTag(t *testing.T) {
	keys := []string{
		emailCodeKey("register", "a@example.com"),
		emailCodeAttemptsKey("register", "a@example.com"),
		emailCodeCooldownKey("register", "a@example.com"),
	}
	tag := emailCodeHashTag("register", "a@example.com")
	for _, key := range keys {
		if !strings.Contains(key, tag) {
			t.Fatalf("key %q does not share hash tag %q", key, tag)
		}
		if strings.Contains(key, "a@example.com") {
			t.Fatalf("key leaks email address: %q", key)
		}
	}
}

func newTestEmailCodeRepo(t *testing.T) (*emailCodeRepo, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return &emailCodeRepo{rdb: client}, mr
}

func TestEmailCodeExpiresAndAttemptTTLTracksCode(t *testing.T) {
	repo, mr := newTestEmailCodeRepo(t)
	ctx := context.Background()
	const ttl = 2 * time.Minute
	if err := repo.Save(ctx, "register", "a@example.com", "123456", ttl); err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.Verify(ctx, "register", "a@example.com", "000000"); err != nil || ok {
		t.Fatalf("wrong code = (%v, %v), want (false, nil)", ok, err)
	}
	codeTTL := mr.TTL(emailCodeKey("register", "a@example.com"))
	attemptTTL := mr.TTL(emailCodeAttemptsKey("register", "a@example.com"))
	if attemptTTL <= 0 || attemptTTL > codeTTL || codeTTL-attemptTTL > time.Second {
		t.Fatalf("attempt TTL %s must track remaining code TTL %s", attemptTTL, codeTTL)
	}
	mr.FastForward(ttl)
	if ok, err := repo.Verify(ctx, "register", "a@example.com", "123456"); err != nil || ok {
		t.Fatalf("expired code = (%v, %v), want (false, nil)", ok, err)
	}
}

func TestEmailCodeInvalidatesOnFifthFailedAttempt(t *testing.T) {
	repo, _ := newTestEmailCodeRepo(t)
	ctx := context.Background()
	if err := repo.Save(ctx, "register", "a@example.com", "123456", time.Minute); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < emailCodeMaxAttempts; i++ {
		if ok, err := repo.Verify(ctx, "register", "a@example.com", "000000"); err != nil || ok {
			t.Fatalf("attempt %d = (%v, %v), want (false, nil)", i+1, ok, err)
		}
	}
	if ok, err := repo.Verify(ctx, "register", "a@example.com", "123456"); err != nil || ok {
		t.Fatalf("correct code after limit = (%v, %v), want (false, nil)", ok, err)
	}
}

func TestEmailCodeSaveReplacesCodeAndResetsAttempts(t *testing.T) {
	repo, _ := newTestEmailCodeRepo(t)
	ctx := context.Background()
	for _, scene := range []string{"register", "enterprise_activate"} {
		if err := repo.Save(ctx, scene, "a@example.com", "111111", time.Minute); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < emailCodeMaxAttempts-1; i++ {
			_, _ = repo.Verify(ctx, scene, "a@example.com", "000000")
		}
		if err := repo.Save(ctx, scene, "a@example.com", "222222", time.Minute); err != nil {
			t.Fatal(err)
		}
		if ok, err := repo.Verify(ctx, scene, "a@example.com", "111111"); err != nil || ok {
			t.Fatalf("scene %s old code = (%v, %v), want false", scene, ok, err)
		}
		if ok, err := repo.Verify(ctx, scene, "a@example.com", "222222"); err != nil || !ok {
			t.Fatalf("scene %s replacement = (%v, %v), want true", scene, ok, err)
		}
	}
}

func TestEmailCodeConcurrentVerifySucceedsOnce(t *testing.T) {
	repo, _ := newTestEmailCodeRepo(t)
	ctx := context.Background()
	if err := repo.Save(ctx, "register", "a@example.com", "123456", time.Minute); err != nil {
		t.Fatal(err)
	}
	const workers = 24
	var successes atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			ok, err := repo.Verify(ctx, "register", "a@example.com", "123456")
			if err != nil {
				t.Errorf("Verify: %v", err)
				return
			}
			if ok {
				successes.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if got := successes.Load(); got != 1 {
		t.Fatalf("successful consumes = %d, want 1", got)
	}
}

func TestEmailCodeCancelAllowsRetryAndDoesNotDeleteNewerCode(t *testing.T) {
	repo, _ := newTestEmailCodeRepo(t)
	ctx := context.Background()
	const scene = "register"
	const email = "a@example.com"
	if ok, err := repo.Cooldown(ctx, scene, email, time.Minute); err != nil || !ok {
		t.Fatalf("first cooldown = (%v, %v)", ok, err)
	}
	if err := repo.Save(ctx, scene, email, "111111", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := repo.Cancel(ctx, scene, email, "111111"); err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.Cooldown(ctx, scene, email, time.Minute); err != nil || !ok {
		t.Fatalf("retry cooldown = (%v, %v), want allowed", ok, err)
	}

	if err := repo.Save(ctx, scene, email, "222222", time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := repo.Cancel(ctx, scene, email, "111111"); err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.Verify(ctx, scene, email, "222222"); err != nil || !ok {
		t.Fatalf("newer code after stale cancel = (%v, %v), want valid", ok, err)
	}
	if ok, err := repo.Cooldown(ctx, scene, email, time.Minute); err != nil || ok {
		t.Fatalf("stale cancel must preserve cooldown, got (%v, %v)", ok, err)
	}
}
