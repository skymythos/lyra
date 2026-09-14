package server

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

func TestPublicServerRegistersUsageMetricTrendRoutes(t *testing.T) {
	bootstrap := &conf.Bootstrap{Server: &conf.Server{PublicHTTP: &conf.HTTP{}}}
	srv := NewPublicHTTPServer(
		bootstrap.Server, live.New(live.SnapshotFromBootstrap(bootstrap)), &conf.Auth{},
		nil, nil, nil, nil, nil, nil, nil, nil,
		service.NewLLMHealthService(nil, nil), nil, nil, nil, nil, nil,
		service.NewIdempotencyGate(nil), log.DefaultLogger)
	found := map[string]bool{}
	if err := srv.WalkRoute(func(route transporthttp.RouteInfo) error {
		found[route.Method+" "+route.Path] = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{
		"GET /api/v1/usage/token_trend",
		"GET /api/v1/usage/observability",
	} {
		if !found[route] {
			t.Fatalf("%s is not registered", route)
		}
	}
}
