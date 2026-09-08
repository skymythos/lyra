package biz

import (
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/google/wire"
)

// ProviderSet is the biz-layer dependency injection set.
// Domain usecases are registered here as they are implemented.
// See docs/context-kg for the architecture reference (API Spec v2).
var ProviderSet = wire.NewSet(
	NewAuthUsecase,
	NewLoginAccessPolicy,
	NewEnterpriseUsecase,
	NewWorkspaceUsecase,
	NewAPIKeyUsecase,
	NewCatalogUsecase,
	NewModelAccessResolver,
	NewModelToolBindingUsecase,
	NewModelEntitlementUsecase,
	NewModelEntitlementProjectionWorker,
	NewDiscountUsecase,
	NewProviderUpstreamUsecase,
	NewBillingUsecase,
	NewWorkspaceDailySettlementWorker,
	NewBillingExportUsecase,
	NewBillingExportWorker,
	NewTopupStatementUsecase,
	NewGatewayUsecase,
	NewBillingFinalizedUsecase,
	NewUsageIngester,
	NewWalletAdmissionSyncWorker,
	NewUsageUsecase,
	NewLLMHealthUsecase,
	NewTokenTrendUsecase,
	NewLogsUsecase,
	NewChatUsecase,
	NewRoutingUsecase,
	NewRoutingMetricsUsecase,
	NewNotificationUsecase,
	NewAnnouncementUsecase,
	NewNewsUsecase,
	NewAnnouncementDeliveryWorker,
	NewGuardsUsecase,
	NewOAuthUsecase,
	NewGCWorker,
	NewUsageAggregator,
	NewPartitionManager,
	NewBalanceAlertNotifier,
	NewMonthlyBudgetNotifier,
	NewSubscriptionExpiryNotifier,
	NewExportWorker,
	NewCatalogSyncWorker,
	NewAPIKeyHydrateWorker,
	NewMemberDefaultAPIKeyBackfillWorker,
	NewSystemConfigUsecase,
	NewWebSearchRegistryUsecase,
	NewSystemConfigReloadWorker,
	NewLegalDocumentUsecase,
	NewLegalNotificationUsecase,
	NewLegalNotificationWorker,
	NewStripeCustomerProvisioner,
	NewStripeCustomerBackfillWorker,
	NewNotificationChannelUsecase,
	NewAuditUsecase,
	NewAuditRetentionWorker,
	NewWorkerMembership,
	wire.Bind(new(NotificationEmitter), new(*NotificationChannelUsecase)),
	wire.Bind(new(OperationalNotificationEmitter), new(*NotificationChannelUsecase)),
	wire.Bind(new(ChatAPIKeyResolver), new(*APIKeyUsecase)),
	wire.Bind(new(ModelAuthorizer), new(*ModelAccessResolver)),
	wire.Bind(new(GatewayModelInventory), new(*ModelAccessResolver)),
	wire.Bind(new(GatewayModelCatalog), new(*CatalogUsecase)),
	wire.Bind(new(WorkspaceOwner), new(*WorkerMembership)),
)

// newID returns a fresh snowflake ID for a new aggregate row.
func newID() int64 { return idcodec.New() }
