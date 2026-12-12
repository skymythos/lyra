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
	Public           *http.Server
	Internal         *http.Server
	publicAPI        *gin.RouterGroup
	internalGateway  *gin.RouterGroup
	turnstileEnabled bool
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
	platformSvc *service.PlatformService,
	platformScope *biz.IdentityUsecase,
	apiKeySvc *service.APIKeyService,
	projectSvc *service.ProjectService,
	catalogSvc *service.CatalogService,
	billingSvc *service.BillingService,
	usageSvc *service.UsageService,
	llmHealthSvc *service.LLMHealthService,
	logsSvc *service.LogsService,
	chatSvc *service.ChatService,
	modelToolBindingSvc *service.ModelToolBindingService,
	routingSvc *service.RoutingService,
	auditSvc *service.AuditService,
	auditUC *biz.AuditUsecase,
	idem *service.IdempotencyGate,
	gatewaySvc *service.GatewayService,
	providerUpstreamSvc *service.ProviderUpstreamService,
	apikeyHydrateSvc *service.APIKeyHydrateService,
	systemConfigSvc *service.SystemConfigService,
	logger log.Logger,
	options ...HTTPServersOption) *HTTPServers {
	servers := &HTTPServers{
		Public:   NewPublicHTTPServer(confServer, runtime, auth, authSvc, platformSvc, platformScope, apiKeySvc, projectSvc, catalogSvc, billingSvc, usageSvc, llmHealthSvc, logsSvc, chatSvc, routingSvc, auditSvc, auditUC, idem, logger),
		Internal: NewInternalHTTPServer(confServer, auth, dataConf, metrics, gatewaySvc, platformSvc, apiKeySvc, billingSvc, providerUpstreamSvc, apikeyHydrateSvc, modelToolBindingSvc, systemConfigSvc, chatSvc, logger),
	}
	jwtSecret := ""
	if auth != nil {
		jwtSecret = auth.JWTSecret
	}
	if servers.Public != nil {
		servers.publicAPI = servers.Public.Engine.Group("/api/v1", http.GinMiddleware(mw.JWTAuthFilter(jwtSecret, authSvc)), http.GinMiddleware(mw.PlatformScopeFilter(platformScope)), http.GinMiddleware(mw.AuditMutationFilter(auditUC)))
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
