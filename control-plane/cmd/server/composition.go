package main

import (
	"context"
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
	"os"
	"time"
)

import (
	_ "github.com/jackc/pgx/v5/stdlib"
)

// buildApp explicitly composes repositories, use cases, services, HTTP servers,
// without a dependency injection framework.
func buildApp(bootstrap *conf.Bootstrap, confServer *conf.Server, confData *conf.Data, auth *conf.Auth, liveLive *live.Live, manager *configcrypt.Manager, logger log.Logger, zapLogger *zap.Logger, supplyTemplates *conf.SupplyProviderTemplates, manufacturers *conf.ManufacturersCatalog) (*App, func(), error) {
	platformMetrics := observability.NewPlatformMetrics()
	dataData, cleanup, err := data.NewData(confData, logger, zapLogger)
	if err != nil {
		return nil, nil, err
	}
	authRepo := data.NewAuthRepo(dataData, logger)
	sessionRepo := data.NewSessionRepo(dataData, logger)
	billingRepo := data.NewBillingRepo(dataData, logger)
	loginAccessPolicy := biz.NewLoginAccessPolicy(liveLive)
	authUsecase := biz.NewAuthUsecase(authRepo, sessionRepo, loginAccessPolicy, auth, logger)
	client := data.NewAPIKeyCacheClient(dataData, logger)
	routingPolicyRepo := data.NewRoutingRepo(dataData, logger)
	modelCatalogSource := data.NewPersistentModelCatalogSource(liveLive, dataData, logger)
	catalogRepo := data.NewCatalogRepo(modelCatalogSource, logger)
	modelAccessRepo := data.NewModelAccessRepo(dataData, logger)
	modelToolBindingRepo := data.NewModelToolBindingRepo(dataData)
	modelAccessResolver := biz.NewModelAccessResolver(catalogRepo, modelAccessRepo, modelToolBindingRepo)
	apiKeyCacheWriter := data.NewAPIKeyCacheWriter(dataData, client, routingPolicyRepo, catalogRepo, modelAccessResolver, liveLive, logger)
	identityRepo := data.NewUserIdentityRepo(dataData)
	identityUsecase := biz.NewIdentityUsecase(identityRepo)
	platformRepo := data.NewPlatformRepo(dataData, apiKeyCacheWriter)
	platformUsecase := biz.NewPlatformUsecase(platformRepo, identityUsecase)
	rateLimiter := data.NewRateLimiter(dataData)
	authService := service.NewAuthService(authUsecase, rateLimiter)
	apiKeyRepo := data.NewAPIKeyRepo(dataData, apiKeyCacheWriter, manager, logger)
	apiKeySpendReader := data.NewAPIKeySpendReader(dataData)
	projectRepo := data.NewProjectRepo(dataData, apiKeyCacheWriter, logger)
	projectUsecase := biz.NewProjectUsecase(projectRepo, identityUsecase)
	apiKeyUsecase := biz.NewAPIKeyUsecase(apiKeyRepo, identityUsecase, apiKeySpendReader, projectRepo)
	apiKeyService := service.NewAPIKeyService(apiKeyUsecase)
	projectService := service.NewProjectService(projectUsecase)
	platformService := service.NewPlatformService(identityUsecase, platformUsecase)
	prometheusLLMHealthMetrics := data.NewPrometheusLLMHealthMetrics(confData)
	catalogPerformanceRepo := data.NewCatalogPerformanceRepo(prometheusLLMHealthMetrics)
	catalogUsecase := biz.NewCatalogUsecase(catalogRepo, catalogPerformanceRepo, logger)
	catalogService := service.NewCatalogService(catalogUsecase, modelAccessResolver, apiKeyRepo, identityUsecase, platformRepo, rateLimiter)
	billingUsecase := biz.NewBillingUsecase(billingRepo, identityUsecase)
	billingService := service.NewBillingService(billingUsecase)
	usageRepo := data.NewUsageRepo(dataData, logger)
	usageUsecase := biz.NewUsageUsecase(usageRepo, identityUsecase, prometheusLLMHealthMetrics, logger)
	guardsRepo := data.NewGuardsRepo(dataData, apiKeyCacheWriter, logger)
	guardsUsecase := biz.NewGuardsUsecase(guardsRepo, identityUsecase, logger)
	usageService := service.NewUsageService(usageUsecase, guardsUsecase)
	llmHealthUsecase := biz.NewLLMHealthUsecase(prometheusLLMHealthMetrics, identityUsecase, logger)
	tokenTrendAPIKeyRepo := data.NewTokenTrendAPIKeyRepo(dataData)
	tokenTrendUsecase := biz.NewTokenTrendUsecase(prometheusLLMHealthMetrics, tokenTrendAPIKeyRepo, identityUsecase, logger)
	observabilityScopeRepo := data.NewObservabilityScopeRepo(dataData)
	observabilityUsecase := biz.NewObservabilityUsecase(prometheusLLMHealthMetrics, observabilityScopeRepo, tokenTrendAPIKeyRepo, identityUsecase, logger)
	llmHealthService := service.NewLLMHealthService(llmHealthUsecase, tokenTrendUsecase, observabilityUsecase)
	logsRepo := data.NewLogsRepo(dataData, logger)
	logsUsecase := biz.NewLogsUsecase(logsRepo, identityUsecase, logger)
	logsService := service.NewLogsService(logsUsecase)
	modelToolBindingUsecase := biz.NewModelToolBindingUsecase(modelToolBindingRepo, catalogRepo, apiKeyCacheWriter)
	modelToolBindingService := service.NewModelToolBindingService(modelToolBindingUsecase)
	routingUsecase := biz.NewRoutingUsecase(routingPolicyRepo, identityUsecase, apiKeyCacheWriter, apiKeyRepo, catalogRepo, logger)
	prometheusRoutingMetrics := data.NewPrometheusRoutingMetrics(prometheusLLMHealthMetrics)
	routingMetricsUsecase := biz.NewRoutingMetricsUsecase(prometheusRoutingMetrics, routingPolicyRepo, identityUsecase, logger)
	routingService := service.NewRoutingService(routingUsecase, routingMetricsUsecase)
	auditRepo := data.NewAuditRepo(dataData, logger)
	auditUsecase := biz.NewAuditUsecase(auditRepo, identityUsecase, logger)
	auditService := service.NewAuditService(auditUsecase)
	store := data.NewIdempotencyStore(dataData)
	idempotencyGate := service.NewIdempotencyGate(store)
	gatewayRepo := data.NewGatewayRepo(dataData, apiKeyCacheWriter, logger)
	gatewayUsecase := biz.NewGatewayUsecase(gatewayRepo, apiKeyRepo, catalogUsecase, logger)
	gatewayService := service.NewGatewayService(gatewayUsecase)
	providerUpstreamRepo, err := data.NewProviderUpstreamRepo(dataData, manager, logger)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	providerUpstreamUsecase := biz.NewProviderUpstreamUsecase(providerUpstreamRepo, apiKeyCacheWriter, logger)
	providerUpstreamService := service.NewProviderUpstreamService(providerUpstreamUsecase)
	apiKeyHydrateService := service.NewAPIKeyHydrateService(apiKeyCacheWriter)
	systemConfigRepo := data.NewSystemConfigRepo(dataData, logger)
	systemConfigUsecase := biz.NewSystemConfigUsecase(systemConfigRepo, manager, liveLive, apiKeyCacheWriter, modelCatalogSource, logger)
	webSearchRuntimeProjector := data.NewWebSearchRuntimeProjector(dataData)
	webSearchRegistryUsecase := biz.NewWebSearchRegistryUsecase(systemConfigRepo, manager, webSearchRuntimeProjector)
	systemConfigService := service.NewSystemConfigService(systemConfigUsecase, webSearchRegistryUsecase, bootstrap)
	supplyRepo := data.NewSupplyRepo(dataData, manager, data.SupplyRepoOptions{DecisionProjectionEnabled: confData.SupplyDecisionProjectionEnabled})
	supplyProjectionSource, ok := supplyRepo.(biz.SupplyProjectionSource)
	if !ok {
		cleanup()
		return nil, nil, fmt.Errorf("workspace supply repository does not implement projection source")
	}
	apiKeyCacheWriter.SetSupplyProjectionSource(supplyProjectionSource)
	lyraRepo := data.NewLyraRepo(dataData)
	apiKeyCacheWriter.SetLyraRepository(lyraRepo)
	lyraUsecase := biz.NewLyraUsecase(lyraRepo, identityUsecase, apiKeyCacheWriter)
	lyraService := service.NewLyraService(lyraUsecase)
	chatSupplySelector, ok := supplyRepo.(biz.ChatSupplySelector)
	if !ok {
		cleanup()
		return nil, nil, fmt.Errorf("workspace supply repository does not implement chat supply selector")
	}
	chatRelay := data.NewChatRelay(confData, catalogRepo, chatSupplySelector, logger, data.ChatGatewayConfig{Lyra: lyraRepo, Runtime: liveLive})
	chatUsecase := biz.NewChatUsecase(identityUsecase, chatRelay, modelAccessResolver, apiKeyUsecase)
	chatService := service.NewChatService(chatUsecase, catalogUsecase, liveLive)
	supplyUsecase := biz.NewSupplyUsecase(supplyRepo, identityUsecase, apiKeyCacheWriter, biz.ManufacturerRulesFromConf(manufacturers))
	supplyService := service.NewSupplyService(supplyUsecase, supplyTemplates, manufacturers)
	spendBudgetRepo := data.NewSpendBudgetRepo(dataData)
	spendBudgetUsecase := biz.NewSpendBudgetUsecase(spendBudgetRepo, identityUsecase)
	spendBudgetService := service.NewSpendBudgetService(spendBudgetUsecase)
	spaFiles, err := consoleweb.FileSystem()
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	integrationOption, err := composeIntegration(dataData, apiKeyCacheWriter, authUsecase)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	httpServerOptions := []server.HTTPServersOption{
		integrationOption,
		server.WithRouteRegistrar(func(public, gateway *gin.RouterGroup) {
			service.RegisterSupplyRoutes(public, gateway, supplyService)
			service.RegisterLyraRoutes(public, lyraService)
			service.RegisterLyraGatewayRoutes(gateway, lyraService)
		}),
		server.WithLyraVersionRoute(lyraService, auth.InternalAPIToken),
		server.WithSPA(spaFiles),
		server.WithSpendBudgetRoutes(spendBudgetService),
	}
	// CONSOLE_DEV_PROXY points unmatched browser traffic at a local Vite dev
	// server so frontend edits hot-reload on the single public port; it is
	// appended last so its NoRoute fallback replaces the embedded SPA one.
	if consoleDevProxy := os.Getenv("CONSOLE_DEV_PROXY"); consoleDevProxy != "" {
		httpServerOptions = append(httpServerOptions, server.WithConsoleDevProxy(consoleDevProxy))
	}
	httpServers := server.NewHTTPServers(confServer, liveLive, auth, confData, platformMetrics, authService, platformService, identityUsecase, apiKeyService, projectService, catalogService, billingService, usageService, llmHealthService, logsService, chatService, modelToolBindingService, routingService, auditService, auditUsecase, idempotencyGate, gatewayService, providerUpstreamService, apiKeyHydrateService, systemConfigService, logger,
		httpServerOptions...)
	startupCtx, cancelStartup := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancelStartup()
	if err := modelCatalogSource.Refresh(startupCtx); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("initialize model catalog: %w", err)
	}
	// Repair project keys whose status predates the transactional sync so the
	// snapshot hydrate below builds from corrected rows.
	reconciledKeys, err := projectRepo.ReconcileKeyStatuses(startupCtx, time.Now().UTC())
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("reconcile project key statuses: %w", err)
	}
	if len(reconciledKeys) > 0 {
		log.NewHelper(logger).Infow("msg", "reconciled project key statuses with their projects", "count", len(reconciledKeys))
	}
	if _, err := apiKeyCacheWriter.HydrateAll(startupCtx); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("initialize API key cache: %w", err)
	}
	return newApp(logger, httpServers), cleanup, nil
}
