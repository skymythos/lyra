package server

import (
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

func registerPublicLegalDocumentRoutes(route *transporthttp.Router, svc *service.LegalDocumentService) {
	route.GET("/legal/documents/version", svc.Version)
	route.GET("/legal/documents/current", svc.Current)
}
