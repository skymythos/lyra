package apikeycache

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/redis/go-redis/v9"
)

func TestProjectionLockSerializesDatabaseReadThroughRedisPublish(t *testing.T) {
	t.Parallel()

	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	firstClient := NewClient(rdb, log.NewStdLogger(io.Discard))
	secondClient := NewClient(rdb, log.NewStdLogger(io.Discard))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	firstEntered := make(chan struct{})
	releaseFirst := make(chan struct{})
	secondEntered := make(chan struct{})
	errs := make(chan error, 2)
	var orderMu sync.Mutex
	var order []string
	go func() {
		errs <- firstClient.WithProjectionLock(ctx, 42, func(context.Context) error {
			orderMu.Lock()
			order = append(order, "first")
			orderMu.Unlock()
			close(firstEntered)
			<-releaseFirst
			return nil
		})
	}()
	<-firstEntered
	go func() {
		errs <- secondClient.WithProjectionLock(ctx, 42, func(context.Context) error {
			orderMu.Lock()
			order = append(order, "second")
			orderMu.Unlock()
			close(secondEntered)
			return nil
		})
	}()

	select {
	case <-secondEntered:
		t.Fatal("second projection entered before the first publish/delete completed")
	case <-time.After(50 * time.Millisecond):
	}
	close(releaseFirst)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	orderMu.Lock()
	defer orderMu.Unlock()
	if !reflect.DeepEqual(order, []string{"first", "second"}) {
		t.Fatalf("projection order = %#v", order)
	}
}

func TestNewClientDetectsClusterMode(t *testing.T) {
	cluster := redis.NewClusterClient(&redis.ClusterOptions{Addrs: []string{"node-a:6379", "node-b:6379"}})
	t.Cleanup(func() { _ = cluster.Close() })
	client := NewClient(cluster, log.NewStdLogger(io.Discard))
	if !client.isCluster {
		t.Fatal("cluster client was not detected")
	}
}

func TestClusterWriteProtocolRetiresPointerBeforePublishingReplacement(t *testing.T) {
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	client := NewClient(rdb, log.NewStdLogger(io.Discard))
	client.isCluster = true // exercise the cross-slot-safe ordered protocol
	ctx := context.Background()

	if _, err := client.WriteCfg(ctx, 42, CfgHash{Status: "active"}, "old-hash", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := client.WriteCfgReplacingHashes(ctx, 42, CfgHash{Status: "active"}, "new-hash", nil, []string{"old-hash"}); err != nil {
		t.Fatal(err)
	}
	if server.Exists(keyByHash("old-hash")) {
		t.Fatal("retired pointer survived cluster-mode replacement")
	}
	if got, err := server.Get(keyByHash("new-hash")); err != nil || got != "42" {
		t.Fatalf("replacement pointer = %q, %v", got, err)
	}
	if server.Exists(clusterWriteLockKey(42)) {
		t.Fatal("cluster write lock leaked")
	}
}

func TestWriteCfgReplacingHashesRetiresPreRemovalSecret(t *testing.T) {
	t.Parallel()

	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	client := NewClient(rdb, log.NewStdLogger(io.Discard))
	ctx := context.Background()

	const (
		keyID     = int64(42)
		oldHash   = "old-secret-hash"
		graceHash = "pre-removal-grace-hash"
		newHash   = "new-secret-hash"
	)
	if _, err := client.WriteCfg(ctx, keyID, CfgHash{Status: "disabled"}, oldHash, []string{graceHash}); err != nil {
		t.Fatalf("seed disabled config: %v", err)
	}
	failedRDB := redis.NewClient(&redis.Options{
		Addr: "127.0.0.1:1", DialTimeout: time.Millisecond, ReadTimeout: time.Millisecond, WriteTimeout: time.Millisecond,
	})
	failedClient := NewClient(failedRDB, log.NewStdLogger(io.Discard))
	t.Cleanup(func() { _ = failedRDB.Close() })
	if _, err := failedClient.WriteCfgReplacingHashes(
		ctx, keyID, CfgHash{Status: "active"}, newHash, nil, []string{oldHash, graceHash},
	); err == nil {
		t.Fatal("expected first reactivation cache write to fail")
	}
	// A later ordinary hydrate receives the same durable retirement hashes and
	// must converge Redis without reviving either previous secret.
	if _, err := client.WriteCfgReplacingHashes(
		ctx, keyID, CfgHash{Status: "active"}, newHash, []string{graceHash}, []string{oldHash, graceHash},
	); err != nil {
		t.Fatalf("reactivate with rotated secret: %v", err)
	}

	if _, err := rdb.Get(ctx, keyByHash(oldHash)).Result(); err != redis.Nil {
		t.Fatalf("old secret hash must be retired without grace, err = %v", err)
	}
	if _, err := rdb.Get(ctx, keyByHash(graceHash)).Result(); err != redis.Nil {
		t.Fatalf("pre-removal grace hash must also be retired, err = %v", err)
	}
	if got, err := rdb.Get(ctx, keyByHash(newHash)).Int64(); err != nil || got != keyID {
		t.Fatalf("new secret hash pointer = (%d, %v), want (%d, nil)", got, err, keyID)
	}
	if got := rdb.HGet(ctx, keyCfg(keyID), "status").Val(); got != "active" {
		t.Fatalf("config status = %q, want active", got)
	}
}

func TestWriteCfgStoresModelProtocolsAsJSON(t *testing.T) {
	t.Parallel()

	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	client := NewClient(rdb, log.NewStdLogger(io.Discard))
	ctx := context.Background()

	_, err := client.WriteCfg(ctx, 77, CfgHash{
		Status:          "active",
		RoutingPolicyID: "42", RoutingPolicyName: "Production fallback", RoutingPolicyVersion: 3,
		AuthorizedModels:       []string{"gpt-5", "gpt-4o"},
		ModelWebSearchAdapters: map[string]string{"gpt-4o": "openai_chat"},
		AllowedModels:          []string{"gpt-5", "gpt-4o"},
		FallbackChains:         []FallbackChain{{PrimaryModel: "gpt-5", FallbackModels: []string{"gpt-5-mini"}}},
		ModelProtocols: map[string][]string{
			"gpt-5":  {"openai_responses"},
			"gpt-4o": {"openai_chat_completions"},
		},
	}, "hash", nil)
	if err != nil {
		t.Fatalf("WriteCfg: %v", err)
	}
	raw := rdb.HGet(ctx, keyCfg(77), "model_protocols").Val()
	var got map[string][]string
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("model_protocols is not JSON: %q: %v", raw, err)
	}
	if len(got) != 2 || got["gpt-5"][0] != "openai_responses" {
		t.Fatalf("model_protocols = %#v", got)
	}
	if values := rdb.HMGet(ctx, keyCfg(77), "routing_policy_id", "routing_policy_name", "routing_policy_version").Val(); !reflect.DeepEqual(values, []any{"42", "Production fallback", "3"}) {
		t.Fatalf("routing policy metadata = %#v", values)
	}
	if got := rdb.HGet(ctx, keyCfg(77), "authorized_models").Val(); got != "gpt-5,gpt-4o" {
		t.Fatalf("authorized_models = %q, want explicit Platform inventory", got)
	}
	if got := rdb.HGet(ctx, keyCfg(77), "model_web_search_adapters").Val(); got != `{"gpt-4o":"openai_chat"}` {
		t.Fatalf("model_web_search_adapters = %q", got)
	}
	if got := rdb.HGet(ctx, keyCfg(77), "fallback_models").Val(); got != "" {
		t.Fatalf("legacy fallback_models = %q, want empty", got)
	}
	var chains []FallbackChain
	if raw := rdb.HGet(ctx, keyCfg(77), "fallback_chains").Val(); json.Unmarshal([]byte(raw), &chains) != nil || len(chains) != 1 || chains[0].PrimaryModel != "gpt-5" {
		t.Fatalf("fallback_chains = %q, decoded = %#v", raw, chains)
	}
}

func TestWriteCfgStoresEmptyAuthorizedModelsAsExplicitDenyAll(t *testing.T) {
	t.Parallel()

	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	client := NewClient(rdb, log.NewStdLogger(io.Discard))
	ctx := context.Background()

	if _, err := client.WriteCfg(ctx, 78, CfgHash{Status: "active"}, "hash", nil); err != nil {
		t.Fatalf("WriteCfg: %v", err)
	}
	if exists := rdb.HExists(ctx, keyCfg(78), "authorized_models").Val(); !exists {
		t.Fatal("authorized_models field is missing; empty must be an explicit deny-all projection")
	}
	if got := rdb.HGet(ctx, keyCfg(78), "authorized_models").Val(); got != "" {
		t.Fatalf("authorized_models = %q, want empty", got)
	}
}

func TestWriteCfgStoresDisabledRuntimeQuotaContractForGatewaySnapshot(t *testing.T) {
	t.Parallel()

	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	client := NewClient(rdb, log.NewStdLogger(io.Discard))
	ctx := context.Background()

	if _, err := client.WriteCfg(ctx, 79, CfgHash{Status: "active"}, "hash", nil); err != nil {
		t.Fatalf("WriteCfg: %v", err)
	}
	fields := []string{
		"rate_limit_contract_version", "rate_limit_version",
		"apikey_rpm_limit", "apikey_tpm_limit", "apikey_concurrency_limit",
	}
	want := []any{"2", "1", "0", "0", "0"}
	if got := rdb.HMGet(ctx, keyCfg(79), fields...).Val(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Gateway runtime quota snapshot fields = %#v, want %#v", got, want)
	}
}

func TestWriteCfgStoresOnlyPublicObservabilityIDs(t *testing.T) {
	t.Parallel()

	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	client := NewClient(rdb, log.NewStdLogger(io.Discard))
	ctx := context.Background()

	_, err := client.WriteCfg(ctx, 91, CfgHash{
		Status:   "active",
		UserID:   "u_public",
		APIKeyID: "key_public",
	}, "public-id-hash", nil)
	if err != nil {
		t.Fatalf("WriteCfg: %v", err)
	}
	if values := rdb.HMGet(ctx, keyCfg(91), "user_id", "api_key_id").Val(); !reflect.DeepEqual(values, []any{"u_public", "key_public"}) {
		t.Fatalf("public observability IDs = %#v", values)
	}
}

func TestIncrSpendDoesNotOverwriteAPIKeyLifecycleStatus(t *testing.T) {
	t.Parallel()

	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	client := NewClient(rdb, log.NewStdLogger(io.Discard))
	ctx := context.Background()

	if _, err := client.WriteCfg(ctx, 80, CfgHash{
		Status: "active", DayLimitCents: 1,
	}, "spend-hash", nil); err != nil {
		t.Fatalf("seed config: %v", err)
	}
	now := time.Date(2026, 7, 23, 0, 0, 0, 0, time.UTC)
	client.IncrSpend(ctx, 80, 1, now)

	if got := rdb.HGet(ctx, keyCfg(80), "status").Val(); got != "active" {
		t.Fatalf("status after spend = %q, want active", got)
	}
	if got := rdb.HGet(ctx, KeySpendDay(80, now), SpendFieldCents).Val(); got != "1" {
		t.Fatalf("spent cents = %q, want 1", got)
	}
}

func TestTimezoneSpendKeysUsePlatformCivilDateAndIsolatedNamespace(t *testing.T) {
	t.Parallel()

	instant := time.Date(2026, 8, 3, 16, 30, 0, 0, time.UTC)
	shanghai, err := KeySpendDayInTimezone(80, instant, "Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	newYork, err := KeySpendDayInTimezone(80, instant, "America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	if shanghai != "rl:apikey:80:spend_tz:QXNpYS9TaGFuZ2hhaQ:2026-08-04" {
		t.Fatalf("Shanghai key = %q", shanghai)
	}
	if newYork != "rl:apikey:80:spend_tz:QW1lcmljYS9OZXdfWW9yaw:2026-08-03" {
		t.Fatalf("New York key = %q", newYork)
	}
	if shanghai == newYork {
		t.Fatal("different timezone projections reused one key")
	}
}

func TestIncrSpendInTimezoneDualWritesLegacyAndPlatformBuckets(t *testing.T) {
	t.Parallel()

	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	client := NewClient(rdb, log.NewStdLogger(io.Discard))
	ctx := context.Background()
	instant := time.Date(2026, 8, 3, 16, 30, 0, 0, time.UTC)

	if err := client.IncrSpendInTimezone(ctx, 80, 7, instant, "Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	localKey, _ := KeySpendDayInTimezone(80, instant, "Asia/Shanghai")
	for _, key := range []string{KeySpendDay(80, instant), localKey} {
		if got := rdb.HGet(ctx, key, SpendFieldCents).Val(); got != "7" {
			t.Fatalf("%s cents = %q, want 7", key, got)
		}
	}
}

func TestPlatformSpendProjectionActivationRejectsLateOlderVersion(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	client := NewClient(rdb, log.NewStdLogger(io.Discard))
	ctx := context.Background()
	if err := client.ActivateSpendProjection(ctx, SpendProjection{Timezone: "America/New_York", Version: 2}); err != nil {
		t.Fatal(err)
	}
	if err := client.ActivateSpendProjection(ctx, SpendProjection{Timezone: "Asia/Shanghai", Version: 1}); err == nil {
		t.Fatal("late older projection must be rejected")
	}
	projection, ok, err := client.LoadSpendProjection(ctx)
	if err != nil || !ok {
		t.Fatalf("load projection: ok=%v err=%v", ok, err)
	}
	if projection.Timezone != "America/New_York" || projection.Version != 2 {
		t.Fatalf("projection regressed: %+v", projection)
	}
	if got := mr.HGet(KeyPlatformSpendProjection(), PlatformSpendTimezoneField); got != "America/New_York" {
		t.Fatalf("stored timezone=%q", got)
	}
}

func TestWriteCfgRejectsLateOlderSpendProjection(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	client := NewClient(rdb, log.NewStdLogger(io.Discard))
	ctx := context.Background()
	if _, err := client.WriteCfg(ctx, 8, CfgHash{SpendTimezone: "America/New_York", SpendProjectionVersion: 2}, "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := client.WriteCfg(ctx, 8, CfgHash{SpendTimezone: "Asia/Shanghai", SpendProjectionVersion: 1}, "", nil); err != nil {
		t.Fatal(err)
	}
	if got := mr.HGet(keyCfg(8), SpendTimezoneField); got != "America/New_York" {
		t.Fatalf("late cfg regressed timezone to %q", got)
	}
	if got := mr.HGet(keyCfg(8), SpendProjectionVersionField); got != "2" {
		t.Fatalf("late cfg regressed projection version to %q", got)
	}
}

func TestSetSpendCentsAtLeastNeverRegressesConcurrentSnapshot(t *testing.T) {
	t.Parallel()

	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	client := NewClient(rdb, log.NewStdLogger(io.Discard))
	ctx := context.Background()
	now := time.Date(2026, 7, 23, 0, 0, 0, 0, time.UTC)

	rdb.HSet(ctx, KeySpendDay(81, now), SpendFieldCents, "999")
	client.SetSpendCentsAtLeast(ctx, 81, 125, now)
	client.SetSpendCentsAtLeast(ctx, 81, 124, now)

	if got := rdb.HGet(ctx, KeySpendDay(81, now), SpendFieldCents).Val(); got != "125" {
		t.Fatalf("spent cents regressed to %q, want 125", got)
	}
	if got := rdb.HGet(ctx, KeySpendDay(81, now), SpendFieldVersion).Val(); got != SpendVersionExact {
		t.Fatalf("spend version=%q, want %q", got, SpendVersionExact)
	}
}

func TestWriteCfgModelMetadataReplacementAndInvalidSnapshot(t *testing.T) {
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	client := NewClient(rdb, log.NewStdLogger(io.Discard))
	ctx := context.Background()
	cfg := CfgHash{
		Status: "active",
		ModelMetadata: map[string]ModelMetadata{
			"first": {OwnedBy: "OpenAI", PricingHeadline: json.RawMessage(`{"amount":123456789012345678.123456}`)},
		},
	}
	if _, err := client.WriteCfg(ctx, 90, cfg, "hash", nil); err != nil {
		t.Fatal(err)
	}
	raw := rdb.HGet(ctx, keyCfg(90), "model_metadata").Val()
	if !strings.Contains(raw, `123456789012345678.123456`) {
		t.Fatalf("metadata = %s", raw)
	}
	cfg.ModelMetadata = map[string]ModelMetadata{"second": {OwnedBy: "other"}}
	if _, err := client.WriteCfg(ctx, 90, cfg, "hash", nil); err != nil {
		t.Fatal(err)
	}
	raw = rdb.HGet(ctx, keyCfg(90), "model_metadata").Val()
	if strings.Contains(raw, "first") || !strings.Contains(raw, "second") {
		t.Fatalf("replacement = %s", raw)
	}
	before, err := rdb.HGetAll(ctx, keyCfg(90)).Result()
	if err != nil {
		t.Fatal(err)
	}
	cfg.ModelMetadata["second"] = ModelMetadata{PricingHeadline: json.RawMessage(`{invalid`)}
	if _, err := client.WriteCfg(ctx, 90, cfg, "hash", nil); err == nil {
		t.Fatal("invalid JSON accepted")
	}
	after, err := rdb.HGetAll(ctx, keyCfg(90)).Result()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("snapshot changed: before=%v after=%v", before, after)
	}
	cfg.ModelMetadata = nil
	if _, err := client.WriteCfg(ctx, 90, cfg, "hash", nil); err != nil {
		t.Fatal(err)
	}
	if got := rdb.HGet(ctx, keyCfg(90), "model_metadata").Val(); got != "{}" {
		t.Fatalf("cleared metadata = %s", got)
	}
}
