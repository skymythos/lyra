package data

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	pkgstripe "github.com/apigo-labs/gateway-control-plane/pkg/stripe"
)

// StripeClientFactory returns a *pkgstripe.Client backed by the live snapshot.
// When the snapshot generation advances (via /admin/system_configs/reload) the
// cached client is rebuilt on next Get() so admins can rotate the Stripe
// secret key without a restart.
type StripeClientFactory struct {
	live *live.Live

	mu     sync.RWMutex
	gen    int64
	base   string
	secret string
	client *pkgstripe.Client
}

// NewStripeClient constructs the factory. Callers should call .Get() to obtain
// the current *pkgstripe.Client — not hold a long-lived reference.
func NewStripeClient(l *live.Live) *StripeClientFactory {
	return &StripeClientFactory{live: l}
}

// Get returns a Stripe client built from the current live snapshot. Cached
// across calls that share the same snapshot generation + credentials.
func (f *StripeClientFactory) Get() *pkgstripe.Client {
	base, secret, gen := f.snapshot()
	f.mu.RLock()
	if f.client != nil && f.gen == gen && f.base == base && f.secret == secret {
		c := f.client
		f.mu.RUnlock()
		return c
	}
	f.mu.RUnlock()

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.client != nil && f.gen == gen && f.base == base && f.secret == secret {
		return f.client
	}
	f.gen, f.base, f.secret = gen, base, secret
	f.client = pkgstripe.NewClient(base, secret)
	return f.client
}

func (f *StripeClientFactory) snapshot() (string, string, int64) {
	if f == nil || f.live == nil {
		return "https://api.stripe.com", "", 0
	}
	snap := f.live.Snapshot()
	if snap == nil {
		return "https://api.stripe.com", "", 0
	}
	base := snap.Stripe.BaseURL
	if base == "" {
		base = "https://api.stripe.com"
	}
	return base, snap.Stripe.SecretKey, snap.Generation
}

// stripeTopupGateway implements biz.TopupGateway using the Stripe client.
type stripeTopupGateway struct {
	factory *StripeClientFactory
	live    *live.Live
	log     *log.Helper
}

// NewStripeTopupGateway builds the topup checkout gateway.
func NewStripeTopupGateway(factory *StripeClientFactory, l *live.Live, logger log.Logger) biz.TopupGateway {
	return &stripeTopupGateway{factory: factory, live: l, log: log.NewHelper(logger)}
}

func (g *stripeTopupGateway) CreateTopupCheckout(ctx context.Context, in biz.TopupCheckoutInput) (string, string, string, time.Time, error) {
	frontend, expireMin := g.settings()
	wsUID := idcodec.Encode(idcodec.PrefixWorkspace, in.WorkspaceID)
	paymentUID := idcodec.Encode(idcodec.PrefixTopup, in.PaymentID)
	expiresAt := time.Now().Add(time.Duration(expireMin) * time.Minute)
	returnScope := "&workspace_id=" + wsUID
	successURL := frontend + "/console/billing?topup=success&payment_id=" + paymentUID + returnScope
	cancelURL := frontend + "/console/billing?topup=cancel&payment_id=" + paymentUID + returnScope
	returnURL := frontend + "/console/billing?payment_id=" + paymentUID + returnScope
	metadata := map[string]string{
		"kind":             "topup",
		"payment_id":       paymentUID,
		"workspace_id":     wsUID,
		"amount_usd_cents": strconv.FormatInt(in.AmountUsdCents, 10),
	}

	sess, err := g.factory.Get().CreateCheckoutSession(ctx, &pkgstripe.CreateCheckoutSessionRequest{
		Mode:                   "payment",
		UIMode:                 in.UIMode,
		Locale:                 "en",
		SuccessURL:             successURL,
		CancelURL:              cancelURL,
		ReturnURL:              returnURL,
		ClientReferenceID:      wsUID,
		CustomerID:             in.CustomerID,
		CustomerEmail:          in.BillingEmail,
		InvoiceCreationEnabled: true,
		InvoiceMetadata:        metadata,
		ExpiresAt:              expiresAt,
		Metadata:               metadata,
		LineItems: []pkgstripe.CheckoutLineItem{{
			Currency:   "usd",
			Name:       "Balance top-up",
			UnitAmount: in.AmountUsdCents,
			Quantity:   1,
		}},
	})
	if err != nil {
		var stripeErr *pkgstripe.APIError
		if errors.As(err, &stripeErr) {
			g.log.Errorw(
				"msg", "stripe_topup_checkout_failed",
				"status", stripeErr.StatusCode,
				"type", stripeErr.Type,
				"code", stripeErr.Code,
				"param", stripeErr.Param,
				"stripe_request_id", stripeErr.RequestID,
			)
			if stripeErr.Code == "resource_missing" && stripeErr.Param == "customer" {
				return "", "", "", time.Time{}, fmt.Errorf("%w: %w", biz.ErrStripeCustomerMissing, stripeErr)
			}
		}
		return "", "", "", time.Time{}, err
	}
	return sess.URL, sess.ClientSecret, sess.ID, expiresAt, nil
}

// CreateCustomer lets the top-up adapter participate in the narrow stale
// customer recovery path without coupling the biz layer to Stripe types.
func (g *stripeTopupGateway) CreateCustomer(ctx context.Context, in biz.CreateCustomerInput) (string, error) {
	customer, err := g.factory.Get().CreateCustomer(ctx, newStripeCustomerRequest(in))
	if err != nil {
		return "", normalizeStripeCustomerCreateError(err)
	}
	if customer == nil {
		return "", nil
	}
	return strings.TrimSpace(customer.ID), nil
}

func (g *stripeTopupGateway) CancelTopupCheckout(ctx context.Context, sessionID string) error {
	_, err := g.factory.Get().ExpireCheckoutSession(ctx, sessionID)
	return err
}

func (g *stripeTopupGateway) GetTopupCheckout(ctx context.Context, sessionID string) (*biz.TopupCheckoutStatus, error) {
	sess, err := g.factory.Get().GetCheckoutSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return &biz.TopupCheckoutStatus{
		SessionID:       sess.ID,
		CustomerID:      sess.CustomerID,
		InvoiceID:       sess.InvoiceID,
		Status:          sess.Status,
		PaymentStatus:   sess.PaymentStatus,
		Mode:            sess.Mode,
		Currency:        sess.Currency,
		AmountTotal:     sess.AmountTotal,
		PaymentIntentID: sess.PaymentIntentID,
		Metadata:        sess.Metadata,
	}, nil
}

func (g *stripeTopupGateway) GetTopupInvoice(ctx context.Context, invoiceID string) (*biz.TopupInvoice, error) {
	invoice, err := g.factory.Get().GetInvoice(ctx, invoiceID)
	if err != nil {
		return nil, err
	}
	if invoice == nil {
		return nil, nil
	}
	issuedAt := time.Unix(invoice.StatusTransitions.PaidAt, 0).UTC()
	if invoice.StatusTransitions.PaidAt <= 0 {
		issuedAt = time.Now().UTC()
	}
	return &biz.TopupInvoice{Invoice: biz.Invoice{
		StripeInvoiceID: invoice.ID, AmountUsdCents: invoice.AmountPaid, Status: invoice.Status,
		PDFURL: invoice.InvoicePDFURL, HostedURL: invoice.HostedInvoiceURL, IssuedAt: issuedAt,
	}, Metadata: invoice.Metadata}, nil
}

func (g *stripeTopupGateway) GetTopupRefund(ctx context.Context, refundID string) (*biz.TopupRefund, error) {
	refund, err := g.factory.Get().GetRefund(ctx, refundID)
	if err != nil {
		return nil, err
	}
	if refund == nil {
		return nil, nil
	}
	result := &biz.TopupRefund{
		RefundID: refund.ID, ChargeID: refund.ChargeID, PaymentIntentID: refund.PaymentIntentID,
		AmountUsdCents: refund.Amount, Currency: refund.Currency, Status: refund.Status,
		RequestID: refund.Metadata["platform_refund_request_id"],
	}
	sessions, err := g.factory.Get().ListCheckoutSessionsByPaymentIntent(ctx, refund.PaymentIntentID)
	if err != nil {
		return nil, err
	}
	if sessions == nil {
		return nil, nil
	}
	if sessions.HasMore {
		return nil, fmt.Errorf("payment intent %s maps to more than two checkout sessions", refund.PaymentIntentID)
	}
	for i := range sessions.Data {
		session := &sessions.Data[i]
		if session.PaymentIntentID != refund.PaymentIntentID || session.Metadata["kind"] != "topup" {
			continue
		}
		if result.SessionID != "" {
			return nil, fmt.Errorf("payment intent %s maps to multiple topup sessions", refund.PaymentIntentID)
		}
		result.SessionID = session.ID
	}
	if result.SessionID == "" {
		return nil, nil
	}
	return result, nil
}

func (g *stripeTopupGateway) CreateTopupRefund(ctx context.Context, paymentIntentID string, amountUsdCents int64, requestID string) (*biz.TopupRefund, error) {
	refund, err := g.factory.Get().CreateRefund(ctx, &pkgstripe.CreateRefundRequest{
		PaymentIntentID: paymentIntentID,
		Amount:          amountUsdCents,
		Reason:          "requested_by_customer",
		IdempotencyKey:  "platform-topup-refund-" + requestID,
		Metadata:        map[string]string{"platform_refund_request_id": requestID},
	})
	if err != nil {
		var apiErr *pkgstripe.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode >= 400 && apiErr.StatusCode < 500 {
			return nil, fmt.Errorf("%w: %w", biz.ErrTopupRefundRejected, err)
		}
		return nil, err
	}
	return &biz.TopupRefund{RefundID: refund.ID, ChargeID: refund.ChargeID, PaymentIntentID: refund.PaymentIntentID, AmountUsdCents: refund.Amount, Currency: refund.Currency, Status: refund.Status, RequestID: requestID}, nil
}

func (g *stripeTopupGateway) FindTopupRefundByRequest(ctx context.Context, paymentIntentID, requestID string) (*biz.TopupRefund, error) {
	refunds, err := g.factory.Get().ListRefundsByPaymentIntent(ctx, paymentIntentID)
	if err != nil {
		return nil, err
	}
	for i := range refunds {
		refund := &refunds[i]
		if refund.Metadata["platform_refund_request_id"] != requestID {
			continue
		}
		return &biz.TopupRefund{RefundID: refund.ID, ChargeID: refund.ChargeID, PaymentIntentID: refund.PaymentIntentID, AmountUsdCents: refund.Amount, Currency: refund.Currency, Status: refund.Status, RequestID: requestID}, nil
	}
	return nil, nil
}

func (g *stripeTopupGateway) ListTopupRefundIDsByCharge(ctx context.Context, chargeID string) ([]string, error) {
	refunds, err := g.factory.Get().ListRefundsByCharge(ctx, chargeID)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(refunds))
	for i := range refunds {
		if id := strings.TrimSpace(refunds[i].ID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (g *stripeTopupGateway) settings() (string, int) {
	frontend := ""
	expireMin := 30
	if g.live != nil {
		if snap := g.live.Snapshot(); snap != nil {
			frontend = snap.OAuth.FrontendBaseURL
			if snap.Stripe.CheckoutSessionExpireMinutes > 0 {
				expireMin = snap.Stripe.CheckoutSessionExpireMinutes
			}
		}
	}
	return frontend, expireMin
}

// _ keeps conf.Stripe imported for signatures elsewhere that may still be adapted.
var _ = conf.Stripe{}
