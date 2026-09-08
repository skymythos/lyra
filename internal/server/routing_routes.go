package server

import (
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

func registerRoutingRoutes(
	route *transporthttp.Router,
	svc *service.RoutingService,
	idem *service.IdempotencyGate,
) {
	route.GET("/routing/policy/list", svc.List)
	route.GET("/routing/policy/get", svc.Get)
	route.GET("/routing/policy/metrics", svc.Metrics)
	route.POST("/routing/policy/create", idem.Wrap(svc.Create))
	route.POST("/routing/policy/update", idem.Wrap(svc.Update))
	route.POST("/routing/policy/set_status", svc.SetStatus)
	route.POST("/routing/policy/delete", svc.Delete)
	route.POST("/routing/policy/bind", svc.Bind)
	route.POST("/routing/policy/unbind", svc.Unbind)
}
