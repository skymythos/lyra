package biz

import (
	"context"
	"fmt"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

// StripeCustomerProfileVersion versions the Stripe-facing name and locale
// contract. Bumping it makes the existing backfill worker retry every older
// Customer until the profile update succeeds.
const StripeCustomerProfileVersion int16 = 2

func StripeCustomerDisplayName(workspaceID int64, workspaceName, kind string) string {
	workspaceUID := idcodec.Encode(idcodec.PrefixWorkspace, workspaceID)
	workspaceName = strings.TrimSpace(workspaceName)
	if strings.TrimSpace(kind) == WorkspaceTypePersonal {
		workspaceName = "Personal Workspace"
	}
	if workspaceName == "" {
		return workspaceUID
	}
	return fmt.Sprintf("%s (%s)", workspaceName, workspaceUID)
}

// CustomerGateway abstracts the Stripe /v1/customers create call. Kept
// separate from TopupGateway so it can be swapped in tests without dragging
// in checkout-session behaviour.
type CustomerGateway interface {
	CreateCustomer(ctx context.Context, in CreateCustomerInput) (customerID string, err error)
}

type CustomerProfileUpdater interface {
	UpdateCustomerProfile(ctx context.Context, customerID string, workspaceID int64, workspaceName, kind string) error
}

// CreateCustomerInput is the biz-shaped request. The gateway is responsible
// for encoding WorkspaceID + Kind into Stripe metadata (see
// internal/data/stripe_customer.go).
type CreateCustomerInput struct {
	WorkspaceID    int64
	IdempotencyKey string
	Email          string
	WorkspaceName  string
	Kind           string // "personal" | "enterprise"
}

type stripeCustomerOperationResult struct {
	result     string
	reason     string
	customerID string
}

func stripeCustomerProduced(reason, customerID string) stripeCustomerOperationResult {
	return stripeCustomerOperationResult{result: "produced", reason: reason, customerID: strings.TrimSpace(customerID)}
}

func stripeCustomerNoop(reason, customerID string) stripeCustomerOperationResult {
	return stripeCustomerOperationResult{result: "noop", reason: reason, customerID: strings.TrimSpace(customerID)}
}

// StripeCustomerProvisioner ensures every workspace has a matching Stripe
// customer row in payment_methods. The invariant it upholds:
//
//	∀ workspace w. exists exactly one payment_methods row with
//	  workspace_id = w.id AND stripe_customer_id ≠ ''
//
// Ensure is called from every workspace-creation entrypoint (Register,
// OAuthCallback, EnterpriseUsecase.Activate, WorkspaceUsecase.Create) and
// from the StripeCustomerBackfillWorker for legacy rows. It is safe to call
// repeatedly for the same workspace — DB idempotency (payment_methods.
// workspace_id PK + ON CONFLICT DO NOTHING) guarantees "first customer wins".
//
// Failure policy: a Stripe outage MUST NOT block user registration. Ensure
// returns the failure for worker observability, while interactive creation
// call sites intentionally discard it; the backfill worker retries later.
//
// Kill switch: a nil *StripeCustomerProvisioner short-circuits Ensure to nil
// so the entire feature can be disabled by wiring a nil provider without
// changing call sites.
type StripeCustomerProvisioner struct {
	gw   CustomerGateway
	repo BillingRepo
	log  *log.Helper
}

// NewStripeCustomerProvisioner constructs the provisioner. gw and repo must
// be non-nil in production; tests pass fakes.
func NewStripeCustomerProvisioner(gw CustomerGateway, repo BillingRepo, logger log.Logger) *StripeCustomerProvisioner {
	return &StripeCustomerProvisioner{gw: gw, repo: repo, log: log.NewHelper(logger)}
}

// Ensure creates a Stripe customer for the workspace if one does not already
// exist, then records the customer id in payment_methods. Nil-safe.
func (p *StripeCustomerProvisioner) Ensure(ctx context.Context, workspaceID int64, ownerEmail, workspaceName, kind string) error {
	_, err := p.ensureWithResult(ctx, workspaceID, ownerEmail, workspaceName, kind)
	return err
}

func (p *StripeCustomerProvisioner) ensureWithResult(ctx context.Context, workspaceID int64, ownerEmail, workspaceName, kind string) (stripeCustomerOperationResult, error) {
	if p == nil {
		return stripeCustomerNoop("provisioner_disabled", ""), nil
	}
	if workspaceID <= 0 {
		return stripeCustomerNoop("invalid_workspace", ""), nil
	}

	// DB is the source of truth for "does this workspace already have a
	// customer?". If we skip here the gateway is never called for repeat
	// Ensure invocations — no double customers, no orphan Stripe rows.
	existing, err := p.repo.GetPaymentMethod(ctx, workspaceID)
	if err != nil {
		p.log.Warnw("msg", "stripe_customer_operation", "operation", "ensure", "result", "failed", "reason", "load_binding_failed", "workspace_id", workspaceID, "err", err)
		return stripeCustomerOperationResult{result: "failed", reason: "load_binding_failed"}, fmt.Errorf("load existing Stripe customer: %w", err)
	}
	if existing != nil && strings.TrimSpace(existing.StripeCustomerID) != "" {
		result := stripeCustomerNoop("binding_exists", existing.StripeCustomerID)
		p.log.Infow("msg", "stripe_customer_operation", "operation", "ensure", "result", result.result, "reason", result.reason,
			"workspace_id", workspaceID, "customer_id", result.customerID)
		return result, nil
	}

	customerID, err := p.gw.CreateCustomer(ctx, CreateCustomerInput{
		WorkspaceID:    workspaceID,
		IdempotencyKey: "platform-customer-" + idcodec.Encode(idcodec.PrefixWorkspace, workspaceID),
		Email:          strings.TrimSpace(ownerEmail),
		WorkspaceName:  strings.TrimSpace(workspaceName),
		Kind:           kind,
	})
	if err != nil {
		p.log.Warnw("msg", "stripe_customer_operation", "operation", "ensure", "result", "failed", "reason", "stripe_create_failed", "workspace_id", workspaceID, "err", err)
		return stripeCustomerOperationResult{result: "failed", reason: "stripe_create_failed"}, fmt.Errorf("create Stripe customer: %w", err)
	}
	if strings.TrimSpace(customerID) == "" {
		p.log.Warnw("msg", "stripe_customer_operation", "operation", "ensure", "result", "failed", "reason", "empty_customer_id", "workspace_id", workspaceID)
		return stripeCustomerOperationResult{result: "failed", reason: "empty_customer_id"}, fmt.Errorf("create Stripe customer: empty customer id")
	}

	if err := p.repo.UpsertPaymentMethod(ctx, workspaceID, customerID); err != nil {
		p.log.Warnw("msg", "stripe_customer_operation", "operation", "ensure", "result", "failed", "reason", "persist_binding_failed",
			"workspace_id", workspaceID, "customer_id", customerID, "err", err)
		return stripeCustomerOperationResult{result: "failed", reason: "persist_binding_failed", customerID: strings.TrimSpace(customerID)}, fmt.Errorf("persist Stripe customer binding: %w", err)
	}
	if err := p.markProfileSynced(ctx, "ensure", workspaceID, customerID, workspaceName); err != nil {
		return stripeCustomerOperationResult{result: "failed", reason: "persist_profile_state_failed", customerID: strings.TrimSpace(customerID)}, err
	}
	result := stripeCustomerProduced("customer_created", customerID)
	p.log.Infow("msg", "stripe_customer_operation", "operation", "ensure", "result", result.result, "reason", result.reason,
		"workspace_id", workspaceID, "customer_id", result.customerID, "kind", kind, "profile_version", StripeCustomerProfileVersion)
	return result, nil
}

// SyncProfile best-effort synchronizes an existing Stripe Customer's English
// display profile after a naming-contract or Workspace label change. Customer
// identity and binding remain unchanged.
func (p *StripeCustomerProvisioner) SyncProfile(ctx context.Context, workspaceID int64, workspaceName, kind string) error {
	_, err := p.syncProfileWithResult(ctx, workspaceID, workspaceName, kind)
	return err
}

func (p *StripeCustomerProvisioner) syncProfileWithResult(ctx context.Context, workspaceID int64, workspaceName, kind string) (stripeCustomerOperationResult, error) {
	if p == nil || workspaceID <= 0 {
		return stripeCustomerNoop("invalid_provisioner_or_workspace", ""), nil
	}
	updater, ok := p.gw.(CustomerProfileUpdater)
	if !ok {
		result := stripeCustomerNoop("profile_updater_unavailable", "")
		p.log.Infow("msg", "stripe_customer_operation", "operation", "profile_sync", "result", result.result, "reason", result.reason, "workspace_id", workspaceID)
		return result, nil
	}
	existing, err := p.repo.GetPaymentMethod(ctx, workspaceID)
	if err != nil {
		p.log.Warnw("msg", "stripe_customer_operation", "operation", "profile_sync", "result", "failed", "reason", "load_binding_failed", "workspace_id", workspaceID, "err", err)
		return stripeCustomerOperationResult{result: "failed", reason: "load_binding_failed"}, fmt.Errorf("load Stripe customer binding: %w", err)
	}
	if existing == nil || strings.TrimSpace(existing.StripeCustomerID) == "" {
		result := stripeCustomerNoop("binding_missing", "")
		p.log.Infow("msg", "stripe_customer_operation", "operation", "profile_sync", "result", result.result, "reason", result.reason, "workspace_id", workspaceID)
		return result, nil
	}
	if err := updater.UpdateCustomerProfile(ctx, existing.StripeCustomerID, workspaceID, strings.TrimSpace(workspaceName), strings.TrimSpace(kind)); err != nil {
		p.log.Warnw("msg", "stripe_customer_operation", "operation", "profile_sync", "result", "failed", "reason", "stripe_update_failed",
			"workspace_id", workspaceID, "customer_id", existing.StripeCustomerID, "err", err)
		return stripeCustomerOperationResult{result: "failed", reason: "stripe_update_failed", customerID: strings.TrimSpace(existing.StripeCustomerID)}, fmt.Errorf("update Stripe customer profile: %w", err)
	}
	if err := p.markProfileSynced(ctx, "profile_sync", workspaceID, existing.StripeCustomerID, workspaceName); err != nil {
		return stripeCustomerOperationResult{result: "failed", reason: "persist_profile_state_failed", customerID: strings.TrimSpace(existing.StripeCustomerID)}, err
	}
	result := stripeCustomerProduced("profile_synced", existing.StripeCustomerID)
	p.log.Infow("msg", "stripe_customer_operation", "operation", "profile_sync", "result", result.result, "reason", result.reason,
		"workspace_id", workspaceID, "customer_id", result.customerID, "kind", kind, "profile_version", StripeCustomerProfileVersion)
	return result, nil
}

func (p *StripeCustomerProvisioner) markProfileSynced(ctx context.Context, operation string, workspaceID int64, customerID, workspaceName string) error {
	stateRepo, ok := p.repo.(StripeCustomerProfileStateRepo)
	if !ok {
		return nil
	}
	updated, err := stateRepo.MarkStripeCustomerProfileSynced(
		ctx,
		workspaceID,
		strings.TrimSpace(customerID),
		strings.TrimSpace(workspaceName),
		StripeCustomerProfileVersion,
	)
	if err != nil {
		p.log.Warnw("msg", "stripe_customer_operation", "operation", operation, "result", "failed", "reason", "persist_profile_state_failed",
			"workspace_id", workspaceID, "customer_id", customerID, "err", err)
		return fmt.Errorf("persist Stripe customer profile state: %w", err)
	}
	if !updated {
		err := fmt.Errorf("persist Stripe customer profile state: binding changed")
		p.log.Warnw("msg", "stripe_customer_operation", "operation", operation, "result", "failed", "reason", "binding_changed",
			"workspace_id", workspaceID, "customer_id", customerID, "err", err)
		return err
	}
	return nil
}
