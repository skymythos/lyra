package data

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	pkgstripe "github.com/apigo-labs/gateway-control-plane/pkg/stripe"
)

// stripeCustomerGateway implements biz.CustomerGateway by calling
// POST /v1/customers via the shared Stripe client factory. The factory reads
// the secret_key from the live snapshot per call, so admin
// /system_configs/reload takes effect without a restart.
type stripeCustomerGateway struct {
	factory *StripeClientFactory
	log     *log.Helper
}

// NewStripeCustomerGateway builds the adapter. Composed in cmd/server
// alongside the topup / portal gateways.
func NewStripeCustomerGateway(factory *StripeClientFactory, logger log.Logger) biz.CustomerGateway {
	return &stripeCustomerGateway{factory: factory, log: log.NewHelper(logger)}
}

// CreateCustomer sends the request. workspace_id is encoded as ws_<base36> to
// match every other API boundary in the platform (idcodec conventions), so
// Stripe metadata is trivially cross-referenceable with logs / audit rows.
func (g *stripeCustomerGateway) CreateCustomer(ctx context.Context, in biz.CreateCustomerInput) (string, error) {
	cust, err := g.factory.Get().CreateCustomer(ctx, newStripeCustomerRequest(in))
	if err != nil {
		return "", normalizeStripeCustomerCreateError(err)
	}
	if cust == nil {
		return "", nil
	}
	return cust.ID, nil
}

func normalizeStripeCustomerCreateError(err error) error {
	var stripeErr *pkgstripe.APIError
	if errors.As(err, &stripeErr) && stripeErr.Code == "idempotency_key_in_use" {
		return fmt.Errorf("%w: %w", biz.ErrStripeCustomerCreateInProgress, err)
	}
	return err
}

func newStripeCustomerRequest(in biz.CreateCustomerInput) *pkgstripe.CreateCustomerRequest {
	workspaceUID := idcodec.Encode(idcodec.PrefixWorkspace, in.WorkspaceID)
	idempotencyKey := strings.TrimSpace(in.IdempotencyKey)
	if idempotencyKey == "" {
		idempotencyKey = "platform-customer-" + workspaceUID
	}
	return &pkgstripe.CreateCustomerRequest{
		IdempotencyKey:   idempotencyKey,
		Email:            strings.TrimSpace(in.Email),
		Name:             biz.StripeCustomerDisplayName(in.WorkspaceID, in.WorkspaceName, in.Kind),
		PreferredLocales: []string{"en"},
		Metadata: map[string]string{
			"workspace_id":   workspaceUID,
			"workspace_kind": strings.TrimSpace(in.Kind),
		},
	}
}

func (g *stripeCustomerGateway) UpdateCustomerProfile(ctx context.Context, customerID string, workspaceID int64, workspaceName, kind string) error {
	workspaceUID := idcodec.Encode(idcodec.PrefixWorkspace, workspaceID)
	_, err := g.factory.Get().UpdateCustomer(ctx, customerID, &pkgstripe.UpdateCustomerRequest{
		Name:             biz.StripeCustomerDisplayName(workspaceID, workspaceName, kind),
		PreferredLocales: []string{"en"},
		Metadata: map[string]string{
			"workspace_id":   workspaceUID,
			"workspace_kind": strings.TrimSpace(kind),
		},
	})
	return err
}
