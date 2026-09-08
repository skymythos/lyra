package data

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/redis/go-redis/v9"
)

func TestWebSearchRuntimeProjectionIsGenerationFencedAndChangeDriven(t *testing.T) {
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	projector := NewWebSearchRuntimeProjector(&Data{rdb: rdb})
	ctx := context.Background()
	pubsub := rdb.Subscribe(ctx, GatewayWebSearchInvalidateChannel)
	t.Cleanup(func() { _ = pubsub.Close() })
	if _, err := pubsub.Receive(ctx); err != nil {
		t.Fatal(err)
	}
	registry := biz.WebSearchRegistry{SchemaVersion: biz.WebSearchRegistrySchemaVersion, Providers: map[string]biz.WebSearchProviderConfig{
		biz.WebSearchProviderExa: {Enabled: true, BaseURL: "https://api.exa.ai", APIKey: "secret", TimeoutMS: 10000, Priority: 10},
	}}

	generation, err := projector.ProjectWebSearchRegistry(ctx, registry)
	if err != nil || generation != 1 {
		t.Fatalf("first projection = (%d, %v)", generation, err)
	}
	message, err := pubsub.ReceiveMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var invalidation map[string]string
	if err := json.Unmarshal([]byte(message.Payload), &invalidation); err != nil || invalidation["generation"] != "1" {
		t.Fatalf("invalidation=%#v err=%v", invalidation, err)
	}
	fields := rdb.HGetAll(ctx, GatewayWebSearchRuntimeKey).Val()
	if fields[GatewayWebSearchGenerationField] != "1" || fields[GatewayWebSearchProvidersField] == "" {
		t.Fatalf("runtime fields=%#v", fields)
	}

	generation, err = projector.ProjectWebSearchRegistry(ctx, registry)
	if err != nil || generation != 1 {
		t.Fatalf("unchanged projection = (%d, %v)", generation, err)
	}
	if _, err := pubsub.ReceiveTimeout(ctx, 10*time.Millisecond); err == nil {
		t.Fatal("unchanged registry published an invalidation")
	}

	provider := registry.Providers[biz.WebSearchProviderExa]
	provider.Enabled = false
	registry.Providers[biz.WebSearchProviderExa] = provider
	generation, err = projector.ProjectWebSearchRegistry(ctx, registry)
	if err != nil || generation != 2 {
		t.Fatalf("updated projection = (%d, %v)", generation, err)
	}
	message, err = pubsub.ReceiveMessage(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(message.Payload), &invalidation); err != nil || invalidation["generation"] != "2" {
		t.Fatalf("updated invalidation=%#v err=%v", invalidation, err)
	}
	var projected []biz.WebSearchRuntimeProvider
	if err := json.Unmarshal([]byte(rdb.HGet(ctx, GatewayWebSearchRuntimeKey, GatewayWebSearchProvidersField).Val()), &projected); err != nil || len(projected) != 0 {
		t.Fatalf("disabled provider remained in runtime projection: %#v err=%v", projected, err)
	}
}
