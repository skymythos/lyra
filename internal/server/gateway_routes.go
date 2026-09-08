package server

import (
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	kratoshttp "github.com/go-kratos/kratos/v2/transport/http"
)

func registerInternalGatewayRoutes(
	route *kratoshttp.Router,
	usage *service.GatewayService,
) {
	route.POST("/usage/report", usage.ReportUsage)
	route.POST("/usage/batchreport", usage.BatchReportUsage)
}
