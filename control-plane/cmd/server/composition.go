package main

import (
	"fmt"
	consoleweb "github.com/apigo-labs/gateway-control-plane/console"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/data"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/observability"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/server"
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

import (
	_ "github.com/jackc/pgx/v5/stdlib"
)

// buildApp explicitly composes repositories, use cases, services, HTTP servers,
// and background workers without a dependency injection framework.
func buildApp(bootstrap *conf.Bootstrap, confServer *conf.Server, confData *conf.Data, auth *conf.Auth, stripe *conf.Stripe, mail *conf.Mail, liveLive *live.Live, manager *configcrypt.Manager, logger log.Logger, zapLogger *zap.Logger) (*App, func(), error) {
	platformMetrics := observability.NewPlatformMetrics()
	dataData, cleanup, err := data.NewData(confData, logger, zapLogger)
	if err != nil {
		return nil, nil, err
	}
	authRepo := data.NewAuthRepo(dataData, logger)
	sessionRepo := data.NewSessionRepo(dataData, logger)
	passwordResetRepo := data.NewPasswordResetRepo(dataData, manager, logger)
	closureRepo := data.NewClosureRepo(dataData, logger)
	emailCodeRepo := data.NewEmailCodeRepo(dataData)
	notificationOutboxRepo := data.NewNotificationOutboxRepo(dataData, logger)
	verificationMailer := data.NewOutboxVerificationMailer(notificationOutboxRepo, manager, logger)
	stripeClientFactory := data.NewStripeClient(liveLive)
	billingRepo := data.NewBillingRepo(dataData, logger)
	loginAccessPolicy := biz.NewLoginAccessPolicy(liveLive)
	mfaRepo := data.NewMFARepo(dataData, logger)
	authUsecase := biz.NewAuthUsecase(authRepo, sessionRepo, passwordResetRepo, closureRepo, emailCodeRepo, verificationMailer, nil, loginAccessPolicy, mfaRepo, auth, logger)
	oAuthRepo := data.NewOAuthRepo(dataData, logger)
	oAuthStateSigner := data.NewOAuthStateSigner(auth)
	v := data.NewOAuthClients(liveLive, logger)
	oAuthUsecase := biz.NewOAuthUsecase(authRepo, oAuthRepo, sessionRepo, authUsecase, oAuthStateSigner, v, nil, logger)
	client := data.NewAPIKeyCacheClient(dataData, logger)
	routingPolicyRepo := data.NewRoutingRepo(dataData, logger)
	modelCatalogSource := data.NewPersistentModelCatalogSource(liveLive, dataData, logger)
	catalogRepo := data.NewCatalogRepo(modelCatalogSource, logger)
	modelAccessRepo := data.NewModelAccessRepo(dataData, logger)
	modelToolBindingRepo := data.NewModelToolBindingRepo(dataData)
	modelAccessResolver := biz.NewModelAccessResolver(catalogRepo, modelAccessRepo, modelToolBindingRepo)
	apiKeyCacheWriter := data.NewAPIKeyCacheWriter(dataData, client, routingPolicyRepo, catalogRepo, modelAccessResolver, liveLive, logger)
	notificationCache := data.NewNotificationCache(dataData)
	workspaceRepo := data.NewWorkspaceRepo(dataData, apiKeyCacheWriter, manager, notificationCache, logger)
	workspaceACLCache := data.NewWorkspaceACLCache(dataData)
	inviteTokenSigner := data.NewInviteTokenSigner(auth)
	inviteMailer := data.NewOutboxInviteMailer(notificationOutboxRepo, manager, logger)
	workspaceUsecase := biz.NewWorkspaceUsecase(workspaceRepo, workspaceACLCache, inviteTokenSigner, inviteMailer, nil, logger)
	rateLimiter := data.NewRateLimiter(dataData)
	authService := service.NewAuthService(authUsecase, oAuthUsecase, workspaceUsecase, rateLimiter, liveLive, auth)
	enterpriseRepo := data.NewEnterpriseRepo(dataData, apiKeyCacheWriter, manager, logger)
	enterpriseMailer := data.NewOutboxEnterpriseMailer(notificationOutboxRepo, manager, logger)
	notificationChannelUsecase := biz.NewNotificationChannelUsecase(notificationOutboxRepo, notificationOutboxRepo, logger)
	enterpriseUsecase := biz.NewEnterpriseUsecase(enterpriseRepo, authRepo, workspaceRepo, emailCodeRepo, enterpriseMailer, authUsecase, nil, notificationChannelUsecase, logger)
	enterpriseService := service.NewEnterpriseService(enterpriseUsecase, auth)
	workspaceService := service.NewWorkspaceService(workspaceUsecase, authUsecase, auth)
	apiKeyRepo := data.NewAPIKeyRepo(dataData, apiKeyCacheWriter, manager, notificationCache, logger)
	apiKeySpendReader := data.NewAPIKeySpendReader(dataData)
	apiKeyUsecase := biz.NewAPIKeyUsecase(apiKeyRepo, workspaceUsecase, apiKeySpendReader, notificationChannelUsecase, logger)
	apiKeyService := service.NewAPIKeyService(apiKeyUsecase)
	prometheusLLMHealthMetrics := data.NewPrometheusLLMHealthMetrics(confData)
	catalogPerformanceRepo := data.NewCatalogPerformanceRepo(prometheusLLMHealthMetrics)
	catalogUsecase := biz.NewCatalogUsecase(catalogRepo, catalogPerformanceRepo, logger)
	discountRepo := data.NewDiscountRepo(dataData, logger)
	catalogService := service.NewCatalogService(catalogUsecase, modelAccessResolver, apiKeyRepo, workspaceRepo, billingRepo, discountRepo, rateLimiter)
	topupGateway := data.NewStripeTopupGateway(stripeClientFactory, liveLive, logger)
	portalGateway := data.NewStripePortalGateway(stripeClientFactory, liveLive, logger)
	billingUsecase := biz.NewBillingUsecase(billingRepo, workspaceUsecase, topupGateway, portalGateway, logger)
	billingService := service.NewBillingService(billingUsecase, liveLive)
	billingExportRepo := data.NewBillingExportRepo(dataData, logger)
	billingExportS3Storage, err := data.NewBillingExportS3Storage(liveLive)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	billingExportUsecase := biz.NewBillingExportUsecase(billingExportRepo, billingExportS3Storage, workspaceUsecase, logger)
	billingExportService := service.NewBillingExportService(billingExportUsecase)
	topupStatementRepo := data.NewTopupStatementRepo(dataData)
	topupStatementRenderer := data.NewTopupStatementRenderer()
	topupStatementUsecase := biz.NewTopupStatementUsecase(topupStatementRepo, topupStatementRenderer, workspaceUsecase, logger)
	topupStatementService := service.NewTopupStatementService(topupStatementUsecase)
	usageRepo := data.NewUsageRepo(dataData, logger)
	usageUsecase := biz.NewUsageUsecase(usageRepo, workspaceUsecase, prometheusLLMHealthMetrics, logger)
	guardsRepo := data.NewGuardsRepo(dataData, apiKeyCacheWriter, logger)
	guardsUsecase := biz.NewGuardsUsecase(guardsRepo, billingUsecase, workspaceUsecase, logger)
	usageService := service.NewUsageService(usageUsecase, guardsUsecase)
	llmHealthUsecase := biz.NewLLMHealthUsecase(prometheusLLMHealthMetrics, workspaceUsecase, logger)
	tokenTrendAPIKeyRepo := data.NewTokenTrendAPIKeyRepo(dataData)
	tokenTrendUsecase := biz.NewTokenTrendUsecase(prometheusLLMHealthMetrics, tokenTrendAPIKeyRepo, workspaceUsecase, logger)
	llmHealthService := service.NewLLMHealthService(llmHealthUsecase, tokenTrendUsecase)
	logsRepo := data.NewLogsRepo(dataData, logger)
	logsUsecase := biz.NewLogsUsecase(logsRepo, workspaceUsecase, logger)
	logsService := service.NewLogsService(logsUsecase)
	chatRelay := data.NewChatRelay(confData, liveLive, catalogRepo, logger)
	chatUsecase := biz.NewChatUsecase(workspaceUsecase, chatRelay, apiKeyUsecase, modelAccessResolver)
	chatService := service.NewChatService(chatUsecase, catalogUsecase, liveLive)
	modelToolBindingUsecase := biz.NewModelToolBindingUsecase(modelToolBindingRepo, catalogRepo, apiKeyCacheWriter)
	modelToolBindingService := service.NewModelToolBindingService(modelToolBindingUsecase)
	privacyRepo := data.NewPrivacyRepo(dataData, logger)
	exportPayloadRepo := data.NewExportPayloadRepo(dataData, logger)
	privacyUsecase := data.ProvidePrivacyUsecase(privacyRepo, exportPayloadRepo, workspaceUsecase, auth, logger)
	privacyService := service.NewPrivacyService(privacyUsecase)
	routingUsecase := biz.NewRoutingUsecase(routingPolicyRepo, workspaceUsecase, apiKeyCacheWriter, apiKeyRepo, catalogRepo, logger)
	prometheusRoutingMetrics := data.NewPrometheusRoutingMetrics(prometheusLLMHealthMetrics)
	routingMetricsUsecase := biz.NewRoutingMetricsUsecase(prometheusRoutingMetrics, routingPolicyRepo, workspaceUsecase, logger)
	routingService := service.NewRoutingService(routingUsecase, routingMetricsUsecase)
	notificationRepo := data.NewNotificationRepo(dataData, logger)
	notificationUsecase := biz.NewNotificationUsecase(notificationRepo, notificationCache, catalogUsecase, logger)
	notificationService := service.NewNotificationService(notificationUsecase)
	announcementRepo := data.NewAnnouncementRepo(dataData, manager)
	announcementUsecase := biz.NewAnnouncementUsecase(announcementRepo, catalogUsecase)
	announcementService := service.NewAnnouncementService(announcementUsecase)
	newsRepo := data.NewNewsRepo(dataData)
	newsUsecase := biz.NewNewsUsecase(newsRepo, catalogUsecase)
	newsService := service.NewNewsService(newsUsecase)
	auditRepo := data.NewAuditRepo(dataData, logger)
	auditUsecase := biz.NewAuditUsecase(auditRepo, workspaceUsecase, logger)
	auditService := service.NewAuditService(auditUsecase)
	store := data.NewIdempotencyStore(dataData)
	idempotencyGate := service.NewIdempotencyGate(store)
	gatewayRepo := data.NewGatewayRepo(dataData, logger)
	gatewayUsecase := biz.NewGatewayUsecase(gatewayRepo, apiKeyRepo, catalogUsecase, discountRepo, logger)
	gatewayService := service.NewGatewayService(gatewayUsecase)
	paymentService := service.ProvidePaymentService(billingUsecase, notificationChannelUsecase, liveLive, logger)
	discountUsecase := biz.NewDiscountUsecase(discountRepo, logger)
	discountService := service.NewDiscountService(discountUsecase)
	providerUpstreamRepo, err := data.NewProviderUpstreamRepo(dataData, manager, confData, logger)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	providerUpstreamUsecase := biz.NewProviderUpstreamUsecase(providerUpstreamRepo, apiKeyCacheWriter, confData, logger)
	providerUpstreamService := service.NewProviderUpstreamService(providerUpstreamUsecase)
	apiKeyHydrateService := service.NewAPIKeyHydrateService(apiKeyCacheWriter)
	systemConfigRepo := data.NewSystemConfigRepo(dataData, logger)
	systemConfigUsecase := biz.NewSystemConfigUsecase(systemConfigRepo, manager, liveLive, apiKeyCacheWriter, modelCatalogSource, logger)
	webSearchRuntimeProjector := data.NewWebSearchRuntimeProjector(dataData)
	webSearchRegistryUsecase := biz.NewWebSearchRegistryUsecase(systemConfigRepo, manager, webSearchRuntimeProjector)
	systemConfigService := service.NewSystemConfigService(systemConfigUsecase, webSearchRegistryUsecase, bootstrap)
	legalDocumentRepo := data.NewLegalDocumentRepo(dataData, logger)
	legalDocumentUsecase := biz.NewLegalDocumentUsecase(legalDocumentRepo)
	legalDocumentService := service.NewLegalDocumentService(legalDocumentUsecase)
	legalNotificationRepo := data.NewLegalNotificationRepo(dataData, manager, logger)
	legalNotificationUsecase := biz.NewLegalNotificationUsecase(legalNotificationRepo)
	legalNotificationService := service.NewLegalNotificationService(legalNotificationUsecase)
	workspaceSupplyRepo := data.NewWorkspaceSupplyRepo(dataData, manager)
	workspaceSupplyProjectionSource, ok := workspaceSupplyRepo.(biz.WorkspaceSupplyProjectionSource)
	if !ok {
		cleanup()
		return nil, nil, fmt.Errorf("workspace supply repository does not implement projection source")
	}
	apiKeyCacheWriter.SetWorkspaceSupplyProjectionSource(workspaceSupplyProjectionSource)
	workspaceSupplyUsecase := biz.NewWorkspaceSupplyUsecase(workspaceSupplyRepo, workspaceRepo, apiKeyCacheWriter, confData)
	workspaceSupplyService := service.NewWorkspaceSupplyService(workspaceSupplyUsecase)
	spendBudgetRepo := data.NewSpendBudgetRepo(dataData)
	spendBudgetUsecase := biz.NewSpendBudgetUsecase(spendBudgetRepo, workspaceRepo)
	spendBudgetService := service.NewSpendBudgetService(spendBudgetUsecase)
	spaFiles, err := consoleweb.FileSystem()
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	httpServers := server.NewHTTPServers(confServer, liveLive, auth, confData, platformMetrics, authService, enterpriseService, workspaceService, apiKeyService, catalogService, billingService, billingExportService, topupStatementService, usageService, llmHealthService, logsService, chatService, modelToolBindingService, privacyService, routingService, notificationService, announcementService, newsService, auditService, auditUsecase, idempotencyGate, gatewayService, paymentService, discountService, providerUpstreamService, apiKeyHydrateService, systemConfigService, legalDocumentService, legalNotificationService, logger,
		server.WithRouteRegistrar(func(public, gateway *gin.RouterGroup) {
			service.RegisterWorkspaceSupplyRoutes(public, gateway, workspaceSupplyService)
		}),
		server.WithSPA(spaFiles),
		server.WithSpendBudgetRoutes(spendBudgetService),
	)
	workerMembershipStore := data.NewWorkerMembershipStore(dataData)
	workerMembership := biz.NewWorkerMembership(workerMembershipStore, platformMetrics, logger)
	usageIngestRepo := data.NewUsageIngestRepo(dataData, apiKeyCacheWriter, logger)
	usageIngester := biz.NewUsageIngester(usageIngestRepo, logger)
	walletAdmissionSyncRepo := data.NewWalletAdmissionSyncRepo(dataData)
	walletAdmissionSyncWorker := biz.NewWalletAdmissionSyncWorker(walletAdmissionSyncRepo, apiKeyCacheWriter, logger)
	modelEntitlementProjectionRepo := data.NewModelEntitlementProjectionRepo(dataData)
	modelEntitlementProjectionWorker := biz.NewModelEntitlementProjectionWorker(modelEntitlementProjectionRepo, apiKeyCacheWriter, logger)
	gcRepo := data.NewGCRepo(dataData, logger)
	gcWorker := biz.NewGCWorker(gcRepo, logger)
	usageAggregatorRepo := data.NewUsageAggregatorRepo(dataData, logger)
	usageAggregator := biz.NewUsageAggregator(usageAggregatorRepo, workerMembership, logger)
	workspaceDailySettlementRepo := data.NewWorkspaceDailySettlementRepo(dataData)
	workspaceDailySettlementWorker := biz.NewWorkspaceDailySettlementWorker(workspaceDailySettlementRepo, workerMembership, logger)
	partitionRepo := data.NewPartitionRepo(dataData, logger)
	partitionManager := biz.NewPartitionManager(partitionRepo, logger)
	monthlyBudgetNotificationRepo := data.NewMonthlyBudgetNotificationRepo(dataData, manager)
	monthlyBudgetNotifier := biz.NewMonthlyBudgetNotifier(monthlyBudgetNotificationRepo, notificationCache, logger)
	exportWorker := biz.NewExportWorker(privacyRepo, logger)
	billingExportXLSXRenderer := data.NewBillingExportXLSXRenderer()
	billingExportWorker := biz.NewBillingExportWorker(billingExportRepo, billingExportS3Storage, billingExportXLSXRenderer, logger)
	catalogSyncWorker := biz.NewCatalogSyncWorker(modelCatalogSource, apiKeyCacheWriter, notificationChannelUsecase, logger)
	memberDefaultAPIKeyBackfillWorker := biz.NewMemberDefaultAPIKeyBackfillWorker(workspaceRepo, logger)
	apiKeyHydrateWorker := biz.NewAPIKeyHydrateWorker(apiKeyCacheWriter, logger)
	auditRetentionWorker := biz.NewAuditRetentionWorker(auditRepo, logger)
	systemConfigReloadWorker := biz.NewSystemConfigReloadWorker(systemConfigUsecase, webSearchRegistryUsecase, bootstrap, logger)
	legalNotificationWorker := biz.NewLegalNotificationWorker(legalNotificationRepo, notificationCache, logger)
	announcementDeliveryWorker := biz.NewAnnouncementDeliveryWorker(announcementRepo, notificationCache, logger)
	billingFinalizationRepo := data.NewBillingFinalizationRepo(dataData, logger)
	billingFinalizedUsecase := biz.NewBillingFinalizedUsecase(billingFinalizationRepo, apiKeyCacheWriter, logger)
	billingFinalizedConsumer := server.NewBillingFinalizedConsumer(confData, billingFinalizedUsecase, platformMetrics, logger)
	backgroundTasks := server.NewBackgroundTasks(workerMembership, usageIngester, walletAdmissionSyncWorker, modelEntitlementProjectionWorker, gcWorker, usageAggregator, workspaceDailySettlementWorker, partitionManager, nil, monthlyBudgetNotifier, nil, exportWorker, billingExportWorker, catalogSyncWorker, memberDefaultAPIKeyBackfillWorker, apiKeyHydrateWorker, nil, auditRetentionWorker, systemConfigReloadWorker, legalNotificationWorker, announcementDeliveryWorker, billingFinalizedConsumer)
	app := newApp(logger, httpServers, backgroundTasks)
	return app, func() {
		cleanup()
	}, nil
}
