package server

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

func TestPublicServerRegistersUsageMetricTrendRoutes(t *testing.T) {
	bootstrap := &conf.Bootstrap{Server: &conf.Server{PublicHTTP: &conf.HTTP{}}}
	var (
		authSvc           *service.AuthService
		enterpriseSvc     *service.EnterpriseService
		workspaceSvc      *service.WorkspaceService
		apiKeySvc         *service.APIKeyService
		catalogSvc        *service.CatalogService
		billingSvc        *service.BillingService
		billingExportSvc  *service.BillingExportService
		topupStatementSvc *service.TopupStatementService
		usageSvc          *service.UsageService
		logsSvc           *service.LogsService
		chatSvc           *service.ChatService
		privacySvc        *service.PrivacyService
		routingSvc        *service.RoutingService
		notificationSvc   *service.NotificationService
		announcementSvc   *service.AnnouncementService
		newsSvc           *service.NewsService
		auditSvc          *service.AuditService
		legalDocumentSvc  *service.LegalDocumentService
		auditUC           *biz.AuditUsecase
	)
	srv := NewPublicHTTPServer(
		bootstrap.Server, live.New(live.SnapshotFromBootstrap(bootstrap)), &conf.Auth{},
		authSvc, enterpriseSvc, workspaceSvc, apiKeySvc,
		catalogSvc, billingSvc, billingExportSvc, topupStatementSvc, usageSvc,
		service.NewLLMHealthService(nil, nil), logsSvc, chatSvc, privacySvc, routingSvc,
		notificationSvc, announcementSvc, newsSvc, auditSvc, legalDocumentSvc, auditUC,
		service.NewIdempotencyGate(nil), log.DefaultLogger,
	)
	found := map[string]bool{}
	if err := srv.WalkRoute(func(route transporthttp.RouteInfo) error {
		found[route.Method+" "+route.Path] = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{
		"GET /api/v1/usage/token_trend",
	} {
		if !found[route] {
			t.Fatalf("%s is not registered", route)
		}
	}
}
