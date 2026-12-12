package server

import (
	stdhttp "net/http"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	mw "github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/observability"
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	http "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
	"github.com/apigo-labs/gateway-control-plane/internal/zaplog"
	"github.com/gin-gonic/gin"
)

// WithSpendBudgetRoutes adds administrator allocations and read-only usage
// views to the authenticated public API.
func WithSpendBudgetRoutes(svc *service.SpendBudgetService) HTTPServersOption {
	return func(servers *HTTPServers) {
		if svc == nil || servers == nil || servers.publicAPI == nil {
			return
		}
		servers.publicAPI.GET("/member/spend_limits", svc.GetUser)
		servers.publicAPI.POST("/member/spend_limits", svc.UpdateUser)
		servers.publicAPI.GET("/apikey/spend_limits", svc.GetAPIKey)
	}
}

// NewPublicHTTPServer builds the public API server (/api/v1, /api/v1/chat, /v1
// relay). Domain routes are registered by the per-domain Register*Routes
// functions as each domain is implemented.
func NewPublicHTTPServer(c *conf.Server, runtime *live.Live, authConf *conf.Auth, authSvc *service.AuthService, platformSvc *service.PlatformService, platformScope *biz.IdentityUsecase, apiKeySvc *service.APIKeyService, projectSvc *service.ProjectService, catalogSvc *service.CatalogService, billingSvc *service.BillingService, usageSvc *service.UsageService, llmHealthSvc *service.LLMHealthService, logsSvc *service.LogsService, chatSvc *service.ChatService, routingSvc *service.RoutingService, auditSvc *service.AuditService, auditUC *biz.AuditUsecase, idem *service.IdempotencyGate, logger log.Logger) *http.Server {
	httpConf := resolvePublicHTTP(c)
	opts := baseServerOptions(logger, http.Filter(mw.RequestMetadataFilterWithTrustedProxies(httpConf.TrustedProxyCIDRs), mw.HTTPSecurityFilterWithPathLimits(mw.DefaultMaxRequestBodyBytes, map[string]int64{
		"/api/v1/chat/message/send": mw.ChatMaxRequestBodyBytes,
	}), mw.CORSFilterFunc(func() []string {
		if runtime == nil || runtime.Snapshot() == nil {
			return nil
		}
		return runtime.Snapshot().WebSecurity.AllowedOrigins
	})))
	opts = appendListenerOptions(opts, httpConf)
	srv := http.NewServer(opts...)
	applyHTTPTransportLimits(srv, logger, false)
	srv.Route("").GET("/healthz", func(ctx http.Context) error {
		return ctx.Result(200, map[string]string{"status": "ok"})
	})

	jwtSecret := ""
	if authConf != nil {
		jwtSecret = authConf.JWTSecret
	}

	// Public (no auth): auth/* and the model catalog.
	pub := srv.Route("/api/v1")
	pub.GET("/auth/bootstrap/status", authSvc.BootstrapStatus)
	pub.POST("/auth/bootstrap", authSvc.Bootstrap)
	pub.POST("/auth/login", authSvc.Login)
	pub.POST("/auth/refresh", authSvc.RefreshToken)
	pub.POST("/auth/logout", authSvc.Logout)

	// Public model catalog resolves authorized models with optional user authentication.
	priced := srv.Route("/api/v1", mw.OptionalJWTAuthFilter(jwtSecret, authSvc))
	registerPublicCatalogRoutes(pub, priced, catalogSvc)

	// Protected (JWT): account/*, platform/*, member/*, apikey/*, ...
	api := srv.Route("/api/v1", mw.JWTAuthFilter(jwtSecret, authSvc), mw.PlatformScopeFilter(platformScope), mw.AuditMutationFilter(auditUC))
	api.GET("/platform/context", platformSvc.Context)
	// Transitional readers use the server-resolved canonical scope.
	api.GET("/platform/settings", platformSvc.GetSettings)
	api.POST("/platform/settings", platformSvc.UpdateSettings)
	api.GET("/account/me", authSvc.GetMe)
	api.GET("/account/login_devices/list", authSvc.LoginDevices)
	api.POST("/account/update", authSvc.UpdateAccount)
	api.POST("/account/locale/update", authSvc.UpdateLocale)

	api.GET("/member/list", platformSvc.ListMembers)

	api.GET("/apikey/list", apiKeySvc.List)
	api.GET("/apikey/personal", apiKeySvc.Personal)
	api.GET("/apikey/get", apiKeySvc.Get)
	api.POST("/apikey/create", apiKeySvc.Create)
	api.POST("/apikey/reassign", apiKeySvc.Reassign)
	api.POST("/apikey/reveal", apiKeySvc.Reveal)
	api.POST("/apikey/update_limits", apiKeySvc.UpdateLimits)
	api.POST("/apikey/set_status", apiKeySvc.SetStatus)

	// Project management (admin) and the member-visible project list. Project
	// keys share the apikey/* surface above with scope_type='project'.
	api.GET("/project/list", projectSvc.List)
	api.POST("/project/create", idem.Wrap(projectSvc.Create))
	api.POST("/project/update", projectSvc.Update)
	api.POST("/project/set_status", projectSvc.SetStatus)
	api.POST("/project/member/bind", projectSvc.BindMember)
	api.POST("/project/member/unbind", projectSvc.UnbindMember)
	api.POST("/project/apikey/create", projectSvc.ProvisionKey)

	api.GET("/billing/records", billingSvc.Records)

	api.GET("/usage/summary", usageSvc.Summary)
	api.GET("/usage/trend", usageSvc.Trend)
	api.GET("/usage/split", usageSvc.Split)
	api.GET("/usage/model_metrics", usageSvc.ModelMetrics)
	api.GET("/usage/llm_health", llmHealthSvc.Get)
	api.GET("/usage/token_trend", llmHealthSvc.TokenTrend)
	api.GET("/usage/observability", llmHealthSvc.Observability)
	api.GET("/usage/guards", usageSvc.Guards)
	api.POST("/usage/guards/update", usageSvc.UpdateGuards)

	api.GET("/logs/list", logsSvc.List)
	api.GET("/logs/detail", logsSvc.Detail)

	// Password changes require the authenticated account.
	api.POST("/account/password/change", authSvc.ChangePassword)
	// Email changes re-verify the current password.
	api.POST("/account/email/change", authSvc.ChangeEmail)
	// Member account lifecycle.
	api.POST("/member/create", idem.Wrap(platformSvc.CreateMemberAccount))
	api.POST("/member/update", platformSvc.UpdateMember)
	api.POST("/member/remove", platformSvc.RemoveMember)
	// Routing policy (allowed_models + fallback, bound to api keys; compiled
	// into each bound key's rl:apikey:{id}:cfg HASH — no separate runtime snapshot).
	registerRoutingRoutes(api, routingSvc, idem)

	api.GET("/audit/list", auditSvc.List)
	api.GET("/audit/export", auditSvc.Export)

	// Chat (RPC-style, JWT auth).
	chat := srv.Route("/api/v1/chat", mw.JWTAuthFilter(jwtSecret, authSvc), mw.AuditMutationFilter(auditUC))
	chat.GET("/model/list", chatSvc.ListModels)
	chat.POST("/message/send", chatSvc.SendMessage)

	return srv
}

// WithIntegration registers optional public OIDC and narrowly authenticated integration routes.
func WithIntegration(svc *service.IntegrationService) HTTPServersOption {
	return func(servers *HTTPServers) {
		public := servers.Public.Route("/api/v1")
		public.GET("/auth/oidc/config", svc.OIDCConfig)
		public.GET("/auth/oidc/login", svc.OIDCLogin)
		public.GET("/auth/oidc/callback", svc.OIDCCallback)
		public.GET("/integrations/capabilities", svc.Capabilities)
		public.GET("/integrations/members", svc.GetMember)
		public.POST("/integrations/members/ensure", svc.EnsureMember)
		public.POST("/integrations/credentials/ensure", svc.EnsureCredential)
		public.POST("/integrations/platform-credential/ensure", svc.EnsurePlatformCredential)
	}
}

func registerPublicCatalogRoutes(pub, priced *http.Router, catalogSvc *service.CatalogService) {
	priced.GET("/models/list", catalogSvc.List)
	priced.GET("/models/detail", catalogSvc.Detail)
	pub.GET("/models/performance", catalogSvc.Performance)
	pub.GET("/models/performance/summary", catalogSvc.PerformanceSummary)
	pub.GET("/models/performance/tokens", catalogSvc.PerformanceTokens)
	pub.GET("/models/performance/trends", catalogSvc.PerformanceTrends)
	pub.GET("/models/summary", catalogSvc.Summary)
	pub.GET("/models/families", catalogSvc.ListByFamily)
	pub.GET("/models/top", catalogSvc.Top)
	pub.POST("/models/by_api_key", catalogSvc.ByAPIKey)
}

// NewInternalHTTPServer builds the internal server: Gateway usage
// reporting/hydration and internal administration endpoints.
func NewInternalHTTPServer(c *conf.Server, authConf *conf.Auth, dataConf *conf.Data, metrics *observability.PlatformMetrics, gatewaySvc *service.GatewayService, platformSvc *service.PlatformService, apiKeySvc *service.APIKeyService, billingSvc *service.BillingService, providerUpstreamSvc *service.ProviderUpstreamService, apikeyHydrateSvc *service.APIKeyHydrateService, modelToolBindingSvc *service.ModelToolBindingService, systemConfigSvc *service.SystemConfigService, chatSvc *service.ChatService, logger log.Logger) *http.Server {
	httpConf := resolveInternalHTTP(c)
	if httpConf == nil {
		return nil
	}
	gatewayTokenGetter := func() string {
		if dataConf == nil || dataConf.GatewayInternal == nil {
			return ""
		}
		return dataConf.GatewayInternal.CallbackToken
	}
	internalAPIToken := ""
	if authConf != nil {
		internalAPIToken = authConf.InternalAPIToken
	}
	opts := baseServerOptions(logger, http.Filter(mw.RequestMetadataFilterWithTrustedProxies(httpConf.TrustedProxyCIDRs), mw.HTTPSecurityFilter(mw.DefaultMaxRequestBodyBytes)))
	opts = appendListenerOptions(opts, httpConf)
	srv := http.NewServer(opts...)
	applyHTTPTransportLimits(srv, logger, true)
	registerInternalMetricsRoute(srv, metrics)

	innerGateway := srv.Route("/inner/api/v1/gateway", mw.GatewayMeteringTokenFilterFunc(gatewayTokenGetter))
	registerInternalGatewayRoutes(innerGateway, gatewaySvc)

	// apikey/hydrate — cold-start fallback used by tclaw-gateway (v1 §4).
	// Same gateway_token filter as usage/report; different path prefix so it
	// stays outside the /gateway/* namespace.
	innerAPIKey := srv.Route("/inner/api/v1/apikey", mw.GatewayMeteringTokenFilterFunc(gatewayTokenGetter))
	innerAPIKey.POST("/hydrate", apikeyHydrateSvc.Hydrate)

	// Internal administration surface, gated by the internal API token.
	innerAdmin := srv.Route("/inner/api/v1/admin", mw.InternalAPITokenFilter(internalAPIToken))
	// User access lifecycle. These reuse the domain usecase so administrator
	// protection, key revocation and ACL invalidation cannot be bypassed by the
	// operations console.
	innerAdmin.POST("/apikeys/set_status", apiKeySvc.AdminSetStatus)
	innerAdmin.POST("/model_tool_bindings/list", modelToolBindingSvc.List)
	innerAdmin.POST("/model_tool_bindings/set", modelToolBindingSvc.Set)
	// Provider upstreams (Anthropic/OpenAI/Google real base_url + api_key)
	// written into every apikey's :cfg by the apikeycache writer.
	innerAdmin.POST("/provider_upstreams/set", providerUpstreamSvc.Set)
	innerAdmin.POST("/provider_upstreams/list", providerUpstreamSvc.List)

	// system_configs exposes online policy and file-managed settings.
	// Sensitive fields are AES-GCM encrypted in DB; `list`/`get` return them
	// masked. `reload` atomically swaps the in-memory live snapshot.
	innerAdmin.POST("/system_configs/set", systemConfigSvc.Set)
	innerAdmin.POST("/system_configs/get", systemConfigSvc.Get)
	innerAdmin.POST("/system_configs/list", systemConfigSvc.List)
	innerAdmin.POST("/system_configs/reload", systemConfigSvc.Reload)
	if chatSvc != nil {
		innerAdmin.GET("/chat/models", chatSvc.ListCatalogModels)
	}

	return srv
}

// not accept customer payments or Stripe webhooks.

func registerInternalMetricsRoute(srv *http.Server, metrics *observability.PlatformMetrics) {
	if srv == nil || metrics == nil {
		return
	}
	handler := metrics.Handler()
	srv.Route("").GET("/metrics", func(ctx http.Context) error {
		handler.ServeHTTP(ctx.Response(), ctx.Request())
		return nil
	})
}

func baseServerOptions(logger log.Logger, filter http.ServerOption) []http.ServerOption {
	return []http.ServerOption{
		http.Logger(logger),
		filter,
	}
}

func appendListenerOptions(opts []http.ServerOption, httpConf *conf.HTTP) []http.ServerOption {
	if httpConf == nil {
		return opts
	}
	if httpConf.Network != "" {
		opts = append(opts, http.Network(httpConf.Network))
	}
	if httpConf.Addr != "" {
		opts = append(opts, http.Address(httpConf.Addr))
	}
	if httpConf.Timeout != "" {
		if d, err := time.ParseDuration(httpConf.Timeout); err == nil {
			opts = append(opts, http.Timeout(d))
		}
	}
	return opts
}

func resolvePublicHTTP(c *conf.Server) *conf.HTTP {
	if c == nil {
		return nil
	}
	return c.PublicHTTP
}

func resolveInternalHTTP(c *conf.Server) *conf.HTTP {
	if c == nil {
		return nil
	}
	return c.InternalHTTP
}

func applyHTTPTransportLimits(srv *http.Server, logger log.Logger, internal bool) {
	if srv == nil || srv.Server == nil {
		return
	}
	srv.Server.ErrorLog = zaplog.NewStandardLogger(logger, log.LevelError, "http_server_error")
	srv.Server.ReadHeaderTimeout = 5 * time.Second
	srv.Server.ReadTimeout = 30 * time.Second
	srv.Server.IdleTimeout = 60 * time.Second
	srv.Server.MaxHeaderBytes = 32 << 10
	// Public chat uses SSE and must not be terminated by a global write timer.
	if internal {
		srv.Server.WriteTimeout = 30 * time.Second
	} else {
		srv.Server.WriteTimeout = 0
	}
}

func WithConsoleConfig(cfg conf.Console) HTTPServersOption {
	public := struct {
		SiteURL          string `json:"site_url"`
		TurnstileSiteKey string `json:"turnstile_site_key"`
	}{
		SiteURL:          cfg.SiteURL,
		TurnstileSiteKey: cfg.TurnstileSiteKey,
	}
	return func(servers *HTTPServers) {
		if servers == nil || servers.Public == nil {
			return
		}
		servers.turnstileEnabled = cfg.TurnstileSiteKey != ""
		servers.Public.Engine.GET("/api/v1/console/config", func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			c.JSON(stdhttp.StatusOK, public)
		})
	}
}
