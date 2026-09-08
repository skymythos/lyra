package server

import (
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/observability"
	"github.com/google/wire"
)

var ProviderSet = wire.NewSet(
	observability.NewPlatformMetrics,
	wire.Bind(new(biz.BackgroundWorkerObserver), new(*observability.PlatformMetrics)),
	NewHTTPServers,
	NewBillingFinalizedConsumer,
	NewBackgroundTasks,
)
