package data

import (
	"context"
	"database/sql"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/zaplog"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/google/wire"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// ProviderSet is the data-layer dependency injection set.
// Repositories are registered here as each domain is implemented.
var ProviderSet = wire.NewSet(
	NewData,
	NewAuthRepo,
	NewSessionRepo,
	NewMFARepo,
	NewWorkspaceRepo,
	NewWorkspaceACLCache,
	NewAPIKeyRepo,
	NewAPIKeySpendReader,
	NewPersistentModelCatalogSource,
	NewCatalogRepo,
	NewModelAccessRepo,
	NewModelToolBindingRepo,
	NewModelEntitlementProjectionRepo,
	NewCatalogPerformanceRepo,
	NewDiscountRepo,
	NewProviderUpstreamRepo,
	NewSystemConfigRepo,
	NewWebSearchRuntimeProjector,
	NewLegalDocumentRepo,
	NewLegalNotificationRepo,
	NewAPIKeyCacheClient,
	NewAPIKeyCacheWriter,
	NewBillingRepo,
	NewWorkspaceDailySettlementRepo,
	NewBillingExportRepo,
	NewBillingExportS3Storage,
	NewBillingExportXLSXRenderer,
	NewTopupStatementRepo,
	NewTopupStatementRenderer,
	NewGatewayRepo,
	NewUsageIngestRepo,
	NewBillingFinalizationRepo,
	NewWalletAdmissionSyncRepo,
	NewStripeClient,
	NewStripeTopupGateway,
	NewStripeCustomerGateway,
	NewWorkspaceMissingCustomerScanner,
	NewUsageRepo,
	NewPrometheusLLMHealthMetrics,
	NewTokenTrendAPIKeyRepo,
	NewPrometheusRoutingMetrics,
	NewLogsRepo,
	NewChatRelay,
	NewPasswordResetRepo,
	NewEmailCodeRepo,
	NewClosureRepo,
	NewOutboxVerificationMailer,
	NewEnterpriseRepo,
	NewOutboxEnterpriseMailer,
	NewBalanceAlertMailer,
	NewInviteTokenSigner,
	NewOutboxInviteMailer,
	NewStripePortalGateway,
	NewPrivacyRepo,
	NewExportPayloadRepo,
	ProvidePrivacyUsecase,
	NewRoutingRepo,
	NewNotificationRepo,
	NewAnnouncementRepo,
	NewNewsRepo,
	NewNotificationCache,
	NewNotificationOutboxRepo,
	NewGuardsRepo,
	NewOAuthRepo,
	NewOAuthStateSigner,
	NewOAuthClients,
	NewRateLimiter,
	NewIdempotencyStore,
	NewGCRepo,
	NewUsageAggregatorRepo,
	NewPartitionRepo,
	NewNotifierRepo,
	NewMonthlyBudgetNotificationRepo,
	NewAuditRepo,
	NewWorkerMembershipStore,
	wire.Bind(new(biz.KeyLookupPort), new(biz.APIKeyRepo)),
	wire.Bind(new(biz.APIKeyContextLookup), new(biz.APIKeyRepo)),
	wire.Bind(new(biz.KeyRoleLookupPort), new(biz.WorkspaceRepo)),
	wire.Bind(new(biz.WorkspaceCatalogLookupPort), new(biz.WorkspaceRepo)),
	wire.Bind(new(biz.SubscriptionLookupPort), new(biz.BillingRepo)),
	wire.Bind(new(biz.DiscountLookupPort), new(biz.DiscountRepo)),
	wire.Bind(new(biz.BillingExportStorage), new(*BillingExportS3Storage)),
	wire.Bind(new(biz.BillingExportRenderer), new(*BillingExportXLSXRenderer)),
	wire.Bind(new(biz.TopupStatementRenderer), new(*TopupStatementRenderer)),
	wire.Bind(new(biz.ProviderUpstreamLookupPort), new(biz.ProviderUpstreamRepo)),
	wire.Bind(new(biz.APIKeyCacheWriter), new(*APIKeyCacheWriter)),
	wire.Bind(new(biz.WalletAdmissionRefresher), new(*APIKeyCacheWriter)),
	wire.Bind(new(biz.BillingSpendProjector), new(*APIKeyCacheWriter)),
	wire.Bind(new(biz.APIKeyConfigHydrator), new(*APIKeyCacheWriter)),
	wire.Bind(new(biz.WorkspaceAPIKeyRefresher), new(*APIKeyCacheWriter)),
	wire.Bind(new(biz.WebSearchRuntimeProjector), new(*WebSearchRuntimeProjector)),
	wire.Bind(new(biz.NotificationOutboxRepo), new(*notificationOutboxRepo)),
	wire.Bind(new(biz.OperationalNotificationOutboxRepo), new(*notificationOutboxRepo)),
	wire.Bind(new(biz.CatalogSyncer), new(*ModelCatalogSource)),
	wire.Bind(new(biz.LLMHealthMetricsPort), new(*PrometheusLLMHealthMetrics)),
	wire.Bind(new(biz.ModelHealthMetricsPort), new(*PrometheusLLMHealthMetrics)),
	wire.Bind(new(biz.CatalogPerformanceMetricsPort), new(*PrometheusLLMHealthMetrics)),
	wire.Bind(new(biz.TokenTrendMetricsPort), new(*PrometheusLLMHealthMetrics)),
	wire.Bind(new(biz.RoutingMetricsPort), new(*PrometheusRoutingMetrics)),
	wire.Bind(new(biz.WorkspacesMissingCustomerScanner), new(*workspaceMissingCustomerScanner)),
	wire.Bind(new(biz.BalanceAlertIssuanceRepo), new(*balanceAlertOutboxMailer)),
)

// Data holds the shared datastore handles.
//
//   - primary   : PostgreSQL primary pool (all OLTP writes + physical Usage INSERT)
//   - analytics : PostgreSQL analytics-replica pool (historical Usage, Logs,
//     Billing Records and Audit Log reads).
//     Falls back to the primary when no analytics DSN is configured
//     (single-instance dev/local mode).
//   - rdb       : Redis (sessions cache, abuse throttling, idempotency,
//     wallet admission, and usage hot cache).
type Data struct {
	primary   *gorm.DB
	analytics *gorm.DB
	rdb       redis.UniversalClient
}

func NewData(c *conf.Data, logger log.Logger, zapLogger *zap.Logger) (*Data, func(), error) {
	helper := log.NewHelper(logger)

	primary, err := gorm.Open(postgres.Open(c.Database.PrimaryDSN), &gorm.Config{
		Logger: zaplog.NewGORMLogger(zapLogger),
	})
	if err != nil {
		return nil, nil, err
	}
	if sqlPrimary, err := primary.DB(); err != nil {
		return nil, nil, err
	} else {
		configureSQLPool(sqlPrimary)
	}
	helper.Info("connected to postgres primary")

	analytics := primary
	if c.Database != nil && c.Database.AnalyticsDSN != "" {
		analyticsDB, err := gorm.Open(postgres.Open(c.Database.AnalyticsDSN), &gorm.Config{
			Logger: zaplog.NewGORMLogger(zapLogger),
		})
		if err != nil {
			helper.Warnw("msg", "postgres analytics replica connect failed, fallback to primary", "err", err)
		} else if sqlAnalyticsDB, err := analyticsDB.DB(); err != nil {
			helper.Warnw("msg", "postgres analytics replica sql db failed, fallback to primary", "err", err)
		} else if err := sqlAnalyticsDB.Ping(); err != nil {
			helper.Warnw("msg", "postgres analytics replica ping failed, fallback to primary", "err", err)
			_ = sqlAnalyticsDB.Close()
		} else {
			configureSQLPool(sqlAnalyticsDB)
			analytics = analyticsDB
			helper.Info("connected to postgres analytics replica")
		}
	}

	rdb := newRedisUniversalClient(c.Redis)
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		return nil, nil, err
	}
	helper.Infow("msg", "connected to redis", "tls", c.Redis != nil && c.Redis.TLS)

	data := &Data{
		primary:   primary,
		analytics: analytics,
		rdb:       rdb,
	}

	cleanup := func() {
		helper.Info("closing data resources")
		_ = rdb.Close()
		if sqlDB, err := primary.DB(); err == nil {
			_ = sqlDB.Close()
		}
		if analytics != nil && analytics != primary {
			if sqlAnalyticsDB, err := analytics.DB(); err == nil {
				_ = sqlAnalyticsDB.Close()
			}
		}
	}

	return data, cleanup, nil
}

func configureSQLPool(db *sql.DB) {
	db.SetMaxOpenConns(50)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(30 * time.Minute)
	db.SetConnMaxIdleTime(5 * time.Minute)
}

// primaryDB returns the OLTP primary connection (writes + transactional reads).
func (d *Data) primaryDB() *gorm.DB {
	return d.primary
}

// analyticsDB returns the analytics-replica connection for historical and
// analytical queries. Falls back to the primary when no replica is configured.
func (d *Data) analyticsDB() *gorm.DB {
	if d.analytics != nil {
		return d.analytics
	}
	return d.primary
}
