package data

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/redis/go-redis/v9"
)

const (
	GatewayWebSearchRuntimeKey        = "rl:gateway:websearch:cfg"
	GatewayWebSearchGenerationField   = "generation"
	GatewayWebSearchProvidersField    = "providers_json"
	GatewayWebSearchInvalidateChannel = "gateway:websearch:invalidate"
)

var projectWebSearchRegistryLua = redis.NewScript(`
local current = redis.call('HGET', KEYS[1], ARGV[2])
if current == ARGV[3] then
  local generation = redis.call('HGET', KEYS[1], ARGV[1])
  if not generation then return 0 end
  return tonumber(generation)
end
local generation = redis.call('HINCRBY', KEYS[1], ARGV[1], 1)
redis.call('HSET', KEYS[1], ARGV[2], ARGV[3])
redis.call('PUBLISH', ARGV[4], cjson.encode({generation=tostring(generation)}))
return generation
`)

// WebSearchRuntimeProjector is the Redis adapter for the global Gateway
// WebSearch registry seam.
type WebSearchRuntimeProjector struct {
	rdb redis.UniversalClient
}

func NewWebSearchRuntimeProjector(data *Data) *WebSearchRuntimeProjector {
	return &WebSearchRuntimeProjector{rdb: data.rdb}
}

func (p *WebSearchRuntimeProjector) ProjectWebSearchRegistry(ctx context.Context, registry biz.WebSearchRegistry) (int64, error) {
	if p == nil || p.rdb == nil {
		return 0, nil
	}
	providers, err := json.Marshal(registry.RuntimeProviders())
	if err != nil {
		return 0, fmt.Errorf("marshal websearch runtime providers: %w", err)
	}
	generation, err := projectWebSearchRegistryLua.Run(ctx, p.rdb, []string{GatewayWebSearchRuntimeKey},
		GatewayWebSearchGenerationField,
		GatewayWebSearchProvidersField, string(providers),
		GatewayWebSearchInvalidateChannel,
	).Int64()
	if err != nil {
		return 0, fmt.Errorf("project websearch runtime registry: %w", err)
	}
	return generation, nil
}

var _ biz.WebSearchRuntimeProjector = (*WebSearchRuntimeProjector)(nil)
