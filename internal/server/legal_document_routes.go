package server

import (
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	kratoshttp "github.com/go-kratos/kratos/v2/transport/http"
)

func registerPublicLegalDocumentRoutes(route *kratoshttp.Router, svc *service.LegalDocumentService) {
	route.GET("/legal/documents/version", svc.Version)
	route.GET("/legal/documents/current", svc.Current)
}
