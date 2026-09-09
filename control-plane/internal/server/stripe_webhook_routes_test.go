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

func TestOpenSourceServerDoesNotRegisterPaymentFundingRoutes(t *testing.T) {
	bootstrap := &conf.Bootstrap{Server: &conf.Server{PublicHTTP: &conf.HTTP{}, InternalHTTP: &conf.HTTP{}, StripeWebhookHTTP: &conf.HTTP{Addr: "127.0.0.1:18890"}}}
	if webhook := NewStripeWebhookHTTPServer(bootstrap.Server, service.NewPaymentService(nil, nil, live.New(nil), log.DefaultLogger), log.DefaultLogger); webhook != nil {
		t.Fatal("open-source server must not start a Stripe webhook listener")
	}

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
		llmHealthSvc      *service.LLMHealthService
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
	public := NewPublicHTTPServer(bootstrap.Server, live.New(live.SnapshotFromBootstrap(bootstrap)), &conf.Auth{}, authSvc, enterpriseSvc, workspaceSvc, apiKeySvc, catalogSvc, billingSvc, billingExportSvc, topupStatementSvc, usageSvc, llmHealthSvc, logsSvc, chatSvc, privacySvc, routingSvc, notificationSvc, announcementSvc, newsSvc, auditSvc, legalDocumentSvc, auditUC, service.NewIdempotencyGate(nil), log.DefaultLogger)
	internal := newInternalHTTPServerForStripeRouteTest(bootstrap.Server)

	for _, srv := range []*transporthttp.Server{public, internal} {
		routes := map[string]bool{}
		if err := srv.WalkRoute(func(info transporthttp.RouteInfo) error {
			routes[info.Method+" "+info.Path] = true
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		for _, route := range []string{
			"GET /api/v1/billing/subscription",
			"GET /api/v1/billing/payment_method",
			"POST /api/v1/billing/topup/statement/export",
			"POST /api/v1/billing/topup/checkout",
			"GET /api/v1/billing/topup/confirm",
			"POST /api/v1/payments/create",
			"POST /api/v1/payments/cancel",
			"POST /inner/api/v1/payment/webhooks/stripe",
			"POST /inner/api/v1/admin/topups/refund/create",
		} {
			if routes[route] {
				t.Fatalf("open-source server still registers %s", route)
			}
		}
	}
}

func newInternalHTTPServerForStripeRouteTest(serverConf *conf.Server) *transporthttp.Server {
	return NewInternalHTTPServer(
		serverConf,
		nil, // authConf
		nil, // dataConf
		nil, // metrics
		nil, // gatewaySvc
		nil, // enterpriseSvc
		nil, // workspaceSvc
		nil, // apiKeySvc
		nil, // billingSvc
		nil, // discountSvc
		nil, // providerUpstreamSvc
		nil, // apikeyHydrateSvc
		nil, // modelToolBindingSvc
		nil, // systemConfigSvc
		nil, // chatSvc
		nil, // notificationSvc
		nil, // announcementSvc
		nil, // newsSvc
		nil, // legalDocumentSvc
		nil, // legalNotificationSvc
		nil, // paymentSvc
		log.DefaultLogger,
	)
}
