package server

import (
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	mw "github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/observability"
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	"github.com/apigo-labs/gateway-control-plane/internal/zaplog"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/middleware/logging"
	"github.com/go-kratos/kratos/v2/middleware/recovery"
	"github.com/go-kratos/kratos/v2/transport/http"
)

// NewPublicHTTPServer builds the public API server (/api/v1, /api/v1/chat, /v1
// relay). Domain routes are registered by the per-domain Register*Routes
// functions as each domain is implemented.
func NewPublicHTTPServer(c *conf.Server, runtime *live.Live, authConf *conf.Auth, authSvc *service.AuthService, enterpriseSvc *service.EnterpriseService, workspaceSvc *service.WorkspaceService, apiKeySvc *service.APIKeyService, catalogSvc *service.CatalogService, billingSvc *service.BillingService, billingExportSvc *service.BillingExportService, topupStatementSvc *service.TopupStatementService, usageSvc *service.UsageService, llmHealthSvc *service.LLMHealthService, logsSvc *service.LogsService, chatSvc *service.ChatService, privacySvc *service.PrivacyService, routingSvc *service.RoutingService, notificationSvc *service.NotificationService, announcementSvc *service.AnnouncementService, newsSvc *service.NewsService, auditSvc *service.AuditService, legalDocumentSvc *service.LegalDocumentService, auditUC *biz.AuditUsecase, idem *service.IdempotencyGate, logger log.Logger) *http.Server {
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
	pub.POST("/auth/register", authSvc.Register)
	pub.POST("/auth/register/send_code", authSvc.SendRegisterCode)
	pub.POST("/auth/enterprise/apply", enterpriseSvc.Apply)
	pub.POST("/auth/enterprise/send_code", enterpriseSvc.SendCode)
	pub.POST("/auth/enterprise/activate", enterpriseSvc.Activate)
	pub.POST("/auth/login", authSvc.Login)
	pub.POST("/auth/mfa/verify", authSvc.MFAVerify)
	pub.POST("/auth/refresh", authSvc.RefreshToken)
	pub.POST("/auth/logout", authSvc.Logout)

	// Public model catalog. list/detail personalise pricing for logged-in
	// workspace members (optional JWT); anonymous callers see official prices.
	priced := srv.Route("/api/v1", mw.OptionalJWTAuthFilter(jwtSecret, authSvc))
	registerPublicCatalogRoutes(pub, priced, catalogSvc)
	pub.GET("/announcement/list", announcementSvc.List)
	pub.GET("/announcement/get", announcementSvc.Get)
	registerPublicNewsRoutes(pub, newsSvc)
	registerPublicLegalDocumentRoutes(pub, legalDocumentSvc)

	// Public: accept invite (may be called before login).
	pub.POST("/member/accept_invite", workspaceSvc.AcceptInvite)

	// Protected (JWT): account/*, workspace/*, member/*, apikey/*, ...
	api := srv.Route("/api/v1", mw.JWTAuthFilter(jwtSecret, authSvc), mw.AuditMutationFilter(auditUC))
	api.GET("/account/me", authSvc.GetMe)
	api.GET("/account/login_devices/list", authSvc.LoginDevices)
	api.POST("/account/update", authSvc.UpdateAccount)
	api.POST("/account/locale/update", authSvc.UpdateLocale)

	api.GET("/workspace/list", workspaceSvc.List)
	api.GET("/workspace/get", workspaceSvc.Get)
	api.POST("/workspace/create", workspaceSvc.Create)
	api.POST("/workspace/update", workspaceSvc.Update)

	api.GET("/member/list", workspaceSvc.ListMembers)
	api.GET("/member/my_invites", workspaceSvc.ListMyInvites)
	api.GET("/member/my_invite/get", workspaceSvc.GetMyInvite)
	api.POST("/member/my_invite/reject", workspaceSvc.RejectMyInvite)

	api.GET("/apikey/list", apiKeySvc.List)
	api.GET("/apikey/get", apiKeySvc.Get)
	api.POST("/apikey/reveal", apiKeySvc.Reveal)
	api.POST("/apikey/create", idem.Wrap(apiKeySvc.Create))
	api.POST("/apikey/update_limits", apiKeySvc.UpdateLimits)
	api.POST("/apikey/set_status", apiKeySvc.SetStatus)
	api.POST("/apikey/rotate", idem.Wrap(apiKeySvc.Rotate))
	api.POST("/apikey/delete", apiKeySvc.Delete)

	api.GET("/billing/balance", billingSvc.Balance)
	api.GET("/billing/subscription", billingSvc.Subscription)
	api.GET("/billing/payment_method", billingSvc.PaymentMethod)
	api.GET("/billing/records", billingSvc.Records)
	api.POST("/billing/export/create", billingExportSvc.Create)
	api.POST("/billing/export/retry", idem.Wrap(billingExportSvc.Retry))
	api.POST("/billing/export/delete", idem.Wrap(billingExportSvc.Delete))
	api.GET("/billing/export/list", billingExportSvc.List)
	api.GET("/billing/export/download_url", billingExportSvc.DownloadURL)
	api.POST("/billing/topup/statement/export", topupStatementSvc.Export)
	api.POST("/billing/topup/checkout", idem.Wrap(billingSvc.TopupCheckout))
	api.GET("/billing/topup/confirm", billingSvc.TopupConfirm)
	api.POST("/payments/create", idem.Wrap(billingSvc.PaymentCreate))
	api.POST("/payments/cancel", idem.Wrap(billingSvc.TopupCancel))

	api.GET("/usage/summary", usageSvc.Summary)
	api.GET("/usage/trend", usageSvc.Trend)
	api.GET("/usage/split", usageSvc.Split)
	api.GET("/usage/model_metrics", usageSvc.ModelMetrics)
	api.GET("/usage/llm_health", llmHealthSvc.Get)
	api.GET("/usage/token_trend", llmHealthSvc.TokenTrend)
	api.GET("/usage/guards", usageSvc.Guards)
	api.POST("/usage/guards/update", usageSvc.UpdateGuards)

	api.GET("/logs/list", logsSvc.List)
	api.GET("/logs/detail", logsSvc.Detail)

	// Auth password + closure (§1.7-1.9, 1.12).
	pub.POST("/auth/password/forgot", authSvc.ForgotPassword)
	pub.POST("/auth/password/reset", authSvc.ResetPassword)
	api.POST("/account/password/change", authSvc.ChangePassword)
	api.POST("/account/password/setup/request", authSvc.RequestPasswordSetup)
	api.POST("/account/close", authSvc.CloseAccount)
	// OAuth (§1.5-1.6).
	pub.POST("/auth/oauth/start", authSvc.OAuthStart)
	pub.POST("/auth/oauth/callback", authSvc.OAuthCallback)
	api.POST("/account/oauth/link/start", authSvc.OAuthLinkStart)
	api.POST("/account/oauth/link/callback", authSvc.OAuthLinkCallback)
	api.POST("/account/oauth/unlink", authSvc.OAuthUnlink)
	api.POST("/account/mfa/totp/enroll/start", authSvc.MFAEnrollStart)
	api.POST("/account/mfa/totp/enroll/confirm", authSvc.MFAEnrollConfirm)
	api.POST("/account/mfa/totp/disable", authSvc.MFADisable)
	api.POST("/account/mfa/recovery_codes/regenerate", authSvc.MFARecoveryCodesRegenerate)
	// Member write ops (§3.2-3.5).
	api.POST("/member/invite", idem.Wrap(workspaceSvc.InviteMember))
	api.POST("/member/update", workspaceSvc.UpdateMember)
	api.POST("/member/remove", workspaceSvc.RemoveMember)
	api.POST("/member/resend_invite", workspaceSvc.ResendInvite)
	// Billing alert/contact/invoice/portal (§5.7-5.10).
	api.POST("/billing/alert/set", billingSvc.SetBalanceAlert)
	api.POST("/billing/contact/update", billingSvc.UpdateContact)
	api.GET("/billing/invoice/url", billingSvc.InvoiceURL)
	api.POST("/billing/portal/session", billingSvc.PortalSession)
	// Routing policy (allowed_models + fallback, bound to api keys; compiled
	// into each bound key's rl:apikey:{id}:cfg HASH — no workspace snapshot).
	registerRoutingRoutes(api, routingSvc, idem)
	// Privacy (§11).
	api.GET("/privacy/export/list", privacySvc.List)
	api.POST("/privacy/export/create", privacySvc.Create)
	api.GET("/privacy/export/download_url", privacySvc.DownloadURL)
	// Public signed download endpoint (URL carries HMAC).
	pub.GET("/privacy/export/download", privacySvc.Download)
	// Notifications (§12).
	api.GET("/notification/unread_count", notificationSvc.UnreadCount)
	api.GET("/notification/list", notificationSvc.List)
	api.POST("/notification/read", notificationSvc.Read)
	api.POST("/notification/read_all", notificationSvc.ReadAll)

	api.GET("/audit/list", auditSvc.List)
	api.GET("/audit/export", auditSvc.Export)
	api.GET("/audit/policy/get", auditSvc.GetPolicy)
	api.POST("/audit/policy/update", auditSvc.UpdatePolicy)

	// Chat (RPC-style, JWT auth).
	chat := srv.Route("/api/v1/chat", mw.JWTAuthFilter(jwtSecret, authSvc), mw.AuditMutationFilter(auditUC))
	chat.GET("/model/list", chatSvc.ListModels)
	chat.POST("/message/send", chatSvc.SendMessage)

	return srv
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

func registerPublicNewsRoutes(pub *http.Router, newsSvc *service.NewsService) {
	pub.GET("/news/list", newsSvc.List)
	pub.GET("/news/get", newsSvc.Get)
}

func registerInternalNewsRoutes(innerAdmin *http.Router, newsSvc *service.NewsService) {
	innerAdmin.POST("/news/list", newsSvc.AdminList)
	innerAdmin.POST("/news/get", newsSvc.AdminGet)
	innerAdmin.POST("/news/create", newsSvc.AdminCreate)
	innerAdmin.POST("/news/update", newsSvc.AdminUpdate)
	innerAdmin.POST("/news/publish", newsSvc.AdminPublish)
	innerAdmin.POST("/news/archive", newsSvc.AdminArchive)
}

// NewInternalHTTPServer builds the internal server: Gateway usage
// reporting/hydration and internal administration endpoints.
func NewInternalHTTPServer(c *conf.Server, authConf *conf.Auth, dataConf *conf.Data, metrics *observability.PlatformMetrics, gatewaySvc *service.GatewayService, enterpriseSvc *service.EnterpriseService, workspaceSvc *service.WorkspaceService, apiKeySvc *service.APIKeyService, billingSvc *service.BillingService, discountSvc *service.DiscountService, providerUpstreamSvc *service.ProviderUpstreamService, apikeyHydrateSvc *service.APIKeyHydrateService, modelToolBindingSvc *service.ModelToolBindingService, systemConfigSvc *service.SystemConfigService, chatSvc *service.ChatService, notificationSvc *service.NotificationService, announcementSvc *service.AnnouncementService, newsSvc *service.NewsService, legalDocumentSvc *service.LegalDocumentService, legalNotificationSvc *service.LegalNotificationService, paymentSvc *service.PaymentService, logger log.Logger) *http.Server {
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

	// Internal admin surface (enterprise application review), gated by the
	// internal API token.
	innerAdmin := srv.Route("/inner/api/v1/admin", mw.InternalAPITokenFilter(internalAPIToken))
	innerAdmin.POST("/enterprise/applications/list", enterpriseSvc.ListApplications)
	innerAdmin.POST("/enterprise/applications/approve", enterpriseSvc.Approve)
	innerAdmin.POST("/enterprise/applications/resend-approval-email", enterpriseSvc.ResendApprovalEmail)
	innerAdmin.POST("/enterprise/applications/reject", enterpriseSvc.Reject)
	// Workspace member lifecycle. These reuse the domain usecase so owner
	// protection, key revocation and ACL invalidation cannot be bypassed by the
	// operations console.
	innerAdmin.POST("/members/set_status", workspaceSvc.AdminSetMemberStatus)
	innerAdmin.POST("/members/remove", workspaceSvc.AdminRemoveMember)
	innerAdmin.POST("/apikeys/set_status", apiKeySvc.AdminSetStatus)
	innerAdmin.POST("/wallet/credit_limit/get", billingSvc.GetCreditLimit)
	innerAdmin.POST("/wallet/credit_limit/set", billingSvc.SetCreditLimit)
	innerAdmin.POST("/wallet/balance/adjust", billingSvc.AdjustBalance)
	innerAdmin.POST("/topups/refund/create", billingSvc.CreateAdminTopupRefund)
	// Per-workspace model pricing discounts (workspace-specific).
	innerAdmin.POST("/discounts/set", discountSvc.Set)
	innerAdmin.POST("/discounts/list", discountSvc.List)
	innerAdmin.POST("/discounts/delete", discountSvc.Delete)
	innerAdmin.POST("/model_tool_bindings/list", modelToolBindingSvc.List)
	innerAdmin.POST("/model_tool_bindings/set", modelToolBindingSvc.Set)
	// Provider upstreams (Anthropic/OpenAI/Google real base_url + api_key)
	// written into every apikey's :cfg by the apikeycache writer.
	innerAdmin.POST("/provider_upstreams/set", providerUpstreamSvc.Set)
	innerAdmin.POST("/provider_upstreams/list", providerUpstreamSvc.List)
	innerAdmin.POST("/notifications/broadcast", notificationSvc.AdminBroadcast)
	innerAdmin.POST("/announcements/publish", announcementSvc.AdminPublish)
	innerAdmin.POST("/announcements/list", announcementSvc.AdminList)
	registerInternalNewsRoutes(innerAdmin, newsSvc)
	// Notification channels are administered in tclaw-admin (it owns the
	// notification_channels table and the delivery dispatcher). Platform only
	// publishes events into event_outbox via NotificationEmitter — see
	// biz/notification_channel.go.

	// system_configs — runtime-mutable integration credentials.
	// Sensitive fields are AES-GCM encrypted in DB; `list`/`get` return them
	// masked. `reload` atomically swaps the in-memory live snapshot.
	innerAdmin.POST("/system_configs/set", systemConfigSvc.Set)
	innerAdmin.POST("/system_configs/get", systemConfigSvc.Get)
	innerAdmin.POST("/system_configs/list", systemConfigSvc.List)
	innerAdmin.POST("/system_configs/reload", systemConfigSvc.Reload)
	if chatSvc != nil {
		innerAdmin.GET("/chat/models", chatSvc.ListCatalogModels)
	}
	innerAdmin.POST("/legal/list", legalDocumentSvc.List)
	innerAdmin.POST("/legal/get", legalDocumentSvc.Get)
	innerAdmin.POST("/legal/draft/save", legalDocumentSvc.SaveDraft)
	innerAdmin.POST("/legal/publish", legalDocumentSvc.Publish)
	innerAdmin.POST("/legal/revisions/list", legalDocumentSvc.ListRevisions)
	innerAdmin.POST("/legal/rollback", legalDocumentSvc.Rollback)
	innerAdmin.GET("/legal-mail-broadcasts", legalNotificationSvc.List)
	innerAdmin.GET("/legal-mail-broadcasts/get", legalNotificationSvc.Get)

	// Backward compatibility for deployments that predate the dedicated
	// Stripe listener. An explicitly configured listener owns the route
	// exclusively; an omitted/blank address keeps the established 18889 path.
	if resolveStripeWebhookHTTP(c) == nil {
		srv.Route("/inner/api/v1").POST("/payment/webhooks/stripe", paymentSvc.StripeWebhook)
	}

	return srv
}

// NewStripeWebhookHTTPServer builds the only internet-facing listener outside
// the public API. It intentionally exposes exactly one signature-authenticated
// Stripe route and no internal admin or Gateway endpoints.
func NewStripeWebhookHTTPServer(c *conf.Server, paymentSvc *service.PaymentService, logger log.Logger) *http.Server {
	httpConf := resolveStripeWebhookHTTP(c)
	if httpConf == nil {
		return nil
	}
	opts := baseServerOptions(logger, http.Filter(mw.RequestMetadataFilterWithTrustedProxies(httpConf.TrustedProxyCIDRs), mw.HTTPSecurityFilter(mw.DefaultMaxRequestBodyBytes)))
	opts = appendListenerOptions(opts, httpConf)
	srv := http.NewServer(opts...)
	applyHTTPTransportLimits(srv, logger, true)

	srv.Route("").GET("/healthz", func(ctx http.Context) error {
		return ctx.Result(200, map[string]string{"status": "ok"})
	})
	srv.Route("/inner/api/v1").POST("/payment/webhooks/stripe", paymentSvc.StripeWebhook)
	return srv
}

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
		http.Middleware(
			recovery.Recovery(),
			logging.Server(logger),
		),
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

func resolveStripeWebhookHTTP(c *conf.Server) *conf.HTTP {
	if c == nil || c.StripeWebhookHTTP == nil || strings.TrimSpace(c.StripeWebhookHTTP.Addr) == "" {
		return nil
	}
	return c.StripeWebhookHTTP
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
