package data

import (
	"context"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	pkgstripe "github.com/apigo-labs/gateway-control-plane/pkg/stripe"
)

type stripePortalGateway struct {
	factory *StripeClientFactory
	live    *live.Live
	log     *log.Helper
}

// NewStripePortalGateway builds the Stripe customer portal adapter (§5.10).
// Reads BillingPortalConfigID + OAuth.FrontendBaseURL from the live snapshot
// so admin config reload takes effect immediately.
func NewStripePortalGateway(factory *StripeClientFactory, l *live.Live, logger log.Logger) biz.PortalGateway {
	return &stripePortalGateway{factory: factory, live: l, log: log.NewHelper(logger)}
}

func (g *stripePortalGateway) CreatePortalSession(ctx context.Context, customerID, returnURL string) (string, error) {
	frontend, configID := g.settings()
	if returnURL == "" {
		returnURL = frontend + "/console/billing"
	}
	sess, err := g.factory.Get().CreateBillingPortalSession(ctx, &pkgstripe.CreateBillingPortalSessionRequest{
		CustomerID:      customerID,
		ReturnURL:       returnURL,
		ConfigurationID: configID,
	})
	if err != nil {
		return "", err
	}
	return sess.URL, nil
}

func (g *stripePortalGateway) settings() (string, string) {
	if g.live == nil {
		return "", ""
	}
	snap := g.live.Snapshot()
	if snap == nil {
		return "", ""
	}
	return snap.OAuth.FrontendBaseURL, snap.Stripe.BillingPortalConfigID
}
