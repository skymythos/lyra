package server

import (
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/observability"
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/transport/http"
)

// HTTPServers bundles the HTTP listeners the platform exposes.
type HTTPServers struct {
	Public        *http.Server
	Internal      *http.Server
	StripeWebhook *http.Server
}

// NewHTTPServers constructs the public, internal, and (optional) config-sync
// servers. Per-domain route registration is threaded in as domains come online.
func NewHTTPServers(
	confServer *conf.Server,
	runtime *live.Live,
	auth *conf.Auth,
	dataConf *conf.Data,
	metrics *observability.PlatformMetrics,
	authSvc *service.AuthService,
	enterpriseSvc *service.EnterpriseService,
	workspaceSvc *service.WorkspaceService,
	apiKeySvc *service.APIKeyService,
	catalogSvc *service.CatalogService,
	billingSvc *service.BillingService,
	billingExportSvc *service.BillingExportService,
	topupStatementSvc *service.TopupStatementService,
	usageSvc *service.UsageService,
	llmHealthSvc *service.LLMHealthService,
	logsSvc *service.LogsService,
	chatSvc *service.ChatService,
	modelToolBindingSvc *service.ModelToolBindingService,
	privacySvc *service.PrivacyService,
	routingSvc *service.RoutingService,
	notificationSvc *service.NotificationService,
	announcementSvc *service.AnnouncementService,
	newsSvc *service.NewsService,
	auditSvc *service.AuditService,
	auditUC *biz.AuditUsecase,
	idem *service.IdempotencyGate,
	gatewaySvc *service.GatewayService,
	paymentSvc *service.PaymentService,
	discountSvc *service.DiscountService,
	providerUpstreamSvc *service.ProviderUpstreamService,
	apikeyHydrateSvc *service.APIKeyHydrateService,
	systemConfigSvc *service.SystemConfigService,
	legalDocumentSvc *service.LegalDocumentService,
	legalNotificationSvc *service.LegalNotificationService,
	logger log.Logger,
) *HTTPServers {
	return &HTTPServers{
		Public:        NewPublicHTTPServer(confServer, runtime, auth, authSvc, enterpriseSvc, workspaceSvc, apiKeySvc, catalogSvc, billingSvc, billingExportSvc, topupStatementSvc, usageSvc, llmHealthSvc, logsSvc, chatSvc, privacySvc, routingSvc, notificationSvc, announcementSvc, newsSvc, auditSvc, legalDocumentSvc, auditUC, idem, logger),
		Internal:      NewInternalHTTPServer(confServer, auth, dataConf, metrics, gatewaySvc, enterpriseSvc, workspaceSvc, apiKeySvc, billingSvc, discountSvc, providerUpstreamSvc, apikeyHydrateSvc, modelToolBindingSvc, systemConfigSvc, chatSvc, notificationSvc, announcementSvc, newsSvc, legalDocumentSvc, legalNotificationSvc, paymentSvc, logger),
		StripeWebhook: NewStripeWebhookHTTPServer(confServer, paymentSvc, logger),
	}
}
