package server

import (
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	mw "github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/observability"
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	"github.com/apigo-labs/gateway-control-plane/internal/transport/http"
	"github.com/gin-gonic/gin"
)

// HTTPServers bundles the HTTP listeners the platform exposes.
type HTTPServers struct {
	Public          *http.Server
	Internal        *http.Server
	StripeWebhook   *http.Server
	publicAPI       *gin.RouterGroup
	internalGateway *gin.RouterGroup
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
	options ...HTTPServersOption,
) *HTTPServers {
	servers := &HTTPServers{
		Public:        NewPublicHTTPServer(confServer, runtime, auth, authSvc, enterpriseSvc, workspaceSvc, apiKeySvc, catalogSvc, billingSvc, billingExportSvc, topupStatementSvc, usageSvc, llmHealthSvc, logsSvc, chatSvc, privacySvc, routingSvc, notificationSvc, announcementSvc, newsSvc, auditSvc, legalDocumentSvc, auditUC, idem, logger),
		Internal:      NewInternalHTTPServer(confServer, auth, dataConf, metrics, gatewaySvc, enterpriseSvc, workspaceSvc, apiKeySvc, billingSvc, discountSvc, providerUpstreamSvc, apikeyHydrateSvc, modelToolBindingSvc, systemConfigSvc, chatSvc, notificationSvc, announcementSvc, newsSvc, legalDocumentSvc, legalNotificationSvc, paymentSvc, logger),
		StripeWebhook: NewStripeWebhookHTTPServer(confServer, paymentSvc, logger),
	}
	jwtSecret := ""
	if auth != nil {
		jwtSecret = auth.JWTSecret
	}
	if servers.Public != nil {
		servers.publicAPI = servers.Public.Engine.Group("/api/v1", http.GinMiddleware(mw.JWTAuthFilter(jwtSecret, authSvc)), http.GinMiddleware(mw.AuditMutationFilter(auditUC)))
	}
	if servers.Internal != nil {
		gatewayTokenGetter := func() string {
			if dataConf == nil || dataConf.GatewayInternal == nil {
				return ""
			}
			return dataConf.GatewayInternal.CallbackToken
		}
		servers.internalGateway = servers.Internal.Engine.Group("/inner/api/v1", http.GinMiddleware(mw.GatewayMeteringTokenFilterFunc(gatewayTokenGetter)))
	}
	for _, option := range options {
		option(servers)
	}
	return servers
}
