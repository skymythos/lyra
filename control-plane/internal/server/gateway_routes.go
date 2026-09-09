package server

import (
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

func registerInternalGatewayRoutes(
	route *transporthttp.Router,
	usage *service.GatewayService,
) {
	route.POST("/usage/report", usage.ReportUsage)
	route.POST("/usage/batchreport", usage.BatchReportUsage)
}
