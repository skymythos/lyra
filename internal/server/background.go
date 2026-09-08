package server

import (
	"context"
	"errors"
	"reflect"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

// BackgroundWorker is any long-running task with a lifecycle bound to the app.
// Domain workers (usage_ingester, stripe_webhook_processor, gc jobs, ...) are
// registered as they are implemented.
type BackgroundWorker interface {
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
}

// BackgroundTasks orchestrates the ordered startup and reverse-ordered shutdown
// of registered workers. Startup is fail-fast: if a worker fails to start, the
// already-started ones are stopped in reverse order.
type BackgroundTasks struct {
	workers []BackgroundWorker
	started []BackgroundWorker
}

// NewBackgroundTasks builds the task set and registers all app-level workers.
// Order matters for startup — later workers may depend on earlier ones. Stop
// runs in reverse order.
func NewBackgroundTasks(
	membership *biz.WorkerMembership,
	ingester *biz.UsageIngester,
	walletAdmission *biz.WalletAdmissionSyncWorker,
	modelEntitlements *biz.ModelEntitlementProjectionWorker,
	gc *biz.GCWorker,
	agg *biz.UsageAggregator,
	dailySettlements *biz.WorkspaceDailySettlementWorker,
	partitions *biz.PartitionManager,
	balance *biz.BalanceAlertNotifier,
	monthlyBudget *biz.MonthlyBudgetNotifier,
	subExpiry *biz.SubscriptionExpiryNotifier,
	exportWorker *biz.ExportWorker,
	billingExportWorker *biz.BillingExportWorker,
	catalogSync *biz.CatalogSyncWorker,
	memberDefaultKeys *biz.MemberDefaultAPIKeyBackfillWorker,
	apikeyHydrate *biz.APIKeyHydrateWorker,
	customerBackfill *biz.StripeCustomerBackfillWorker,
	auditRetention *biz.AuditRetentionWorker,
	systemConfigReload *biz.SystemConfigReloadWorker,
	legalNotifications *biz.LegalNotificationWorker,
	announcementDeliveries *biz.AnnouncementDeliveryWorker,
	billingFinalized *BillingFinalizedConsumer,
) *BackgroundTasks {
	t := &BackgroundTasks{}
	t.Register(membership)         // establish the shared owner view before Workspace-scoped workers
	t.Register(catalogSync)        // warm the in-memory model catalog first
	t.Register(systemConfigReload) // converge runtime config on every replica
	t.Register(memberDefaultKeys)  // repair historical memberships before key cache hydration
	t.Register(apikeyHydrate)      // warm API-key Redis cache
	t.Register(customerBackfill)   // backfill any workspaces missing a Stripe customer
	t.Register(partitions)         // create partitions first so ingester writes land in child tables
	t.Register(ingester)
	t.Register(walletAdmission)
	t.Register(modelEntitlements)
	t.Register(agg)
	t.Register(dailySettlements)
	t.Register(balance)
	t.Register(monthlyBudget)
	t.Register(subExpiry)
	t.Register(exportWorker)
	t.Register(billingExportWorker)
	t.Register(billingFinalized)
	t.Register(legalNotifications)
	t.Register(announcementDeliveries)
	// External bot notifications are delivered by tclaw-admin's dispatcher
	// (it owns notification_channels and consumes event_outbox). Platform is
	// publisher-only, so no dispatcher worker is registered here.
	t.Register(auditRetention)
	t.Register(gc) // GC last — it's the safety net
	return t
}

// Register adds a worker to the lifecycle set. Call before Start.
func (t *BackgroundTasks) Register(w BackgroundWorker) {
	if t == nil || w == nil {
		return
	}
	// An optional *Worker converted to BackgroundWorker is a non-nil
	// interface even when the underlying pointer is nil.
	value := reflect.ValueOf(w)
	if value.Kind() == reflect.Pointer && value.IsNil() {
		return
	}
	t.workers = append(t.workers, w)
}

func (t *BackgroundTasks) Start(ctx context.Context) error {
	if t == nil {
		return nil
	}
	for _, w := range t.workers {
		if err := w.Start(ctx); err != nil {
			t.stopStarted(context.Background())
			return err
		}
		t.started = append(t.started, w)
	}
	return nil
}

func (t *BackgroundTasks) Stop(ctx context.Context) error {
	if t == nil {
		return nil
	}
	var errs []string
	for i := len(t.started) - 1; i >= 0; i-- {
		if err := t.started[i].Stop(ctx); shouldReportBackgroundStopErr(err) {
			errs = append(errs, err.Error())
		}
	}
	t.started = nil
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}

func (t *BackgroundTasks) stopStarted(ctx context.Context) {
	for i := len(t.started) - 1; i >= 0; i-- {
		_ = t.started[i].Stop(ctx)
	}
	t.started = nil
}

func shouldReportBackgroundStopErr(err error) bool {
	return err != nil && !errors.Is(err, context.Canceled)
}
