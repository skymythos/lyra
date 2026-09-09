package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
	pkgstripe "github.com/apigo-labs/gateway-control-plane/pkg/stripe"
)

// PaymentService handles the Stripe webhook (§5.5 posting loop).
type PaymentService struct {
	billing stripeWebhookBilling
	notify  biz.NotificationEmitter
	live    *live.Live
	log     *log.Helper
}

type stripeWebhookBilling interface {
	VerifyAndPostTopup(context.Context, string) error
	CancelTopupFromProvider(context.Context, string) error
	ReconcileTopupRefund(context.Context, string) error
	ReconcileTopupChargeRefund(context.Context, string) error
}

// NewPaymentService constructs the payment/webhook service. notify may be nil
// (e.g. tests without the notification pipeline wired). The webhook secrets are
// resolved from the live snapshot on every request so admin reload takes
// effect without a restart.
func NewPaymentService(billing stripeWebhookBilling, notify biz.NotificationEmitter, l *live.Live, logger log.Logger) *PaymentService {
	return &PaymentService{billing: billing, notify: notify, live: l, log: log.NewHelper(logger)}
}

// ProvidePaymentService constructs the payment service while
// NewPaymentService keeps the narrow interface used by focused handler tests.
func ProvidePaymentService(billing *biz.BillingUsecase, notify biz.NotificationEmitter, l *live.Live, logger log.Logger) *PaymentService {
	return NewPaymentService(billing, notify, l, logger)
}

func (s *PaymentService) webhookSecrets() (snapshot, thin string) {
	if s.live == nil {
		return "", ""
	}
	snap := s.live.Snapshot()
	if snap == nil {
		return "", ""
	}
	return strings.TrimSpace(snap.Stripe.WebhookSecret), strings.TrimSpace(snap.Stripe.ThinWebhookSecret)
}

// StripeWebhook handles POST /inner/api/v1/payment/webhooks/stripe. It verifies
// the signature and, for checkout.session.completed events tagged as a topup,
// credits the wallet (idempotently). Succeeded refund.created/refund.updated
// events debit the actual Stripe refund amount. invoice.payment_failed fires
// an external notification for the operator.
func (s *PaymentService) StripeWebhook(ctx transporthttp.Context) error {
	req := ctx.Request()
	req.Body = http.MaxBytesReader(ctx.Response(), req.Body, 1<<20)
	body, err := io.ReadAll(req.Body)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return ctx.Result(http.StatusRequestEntityTooLarge, map[string]any{"error": "request body too large"})
		}
		return ctx.Result(http.StatusBadRequest, map[string]any{"error": "read body"})
	}
	var envelope struct {
		Object string `json:"object"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return ctx.Result(http.StatusBadRequest, map[string]any{"error": "parse event"})
	}
	objectType := strings.TrimSpace(envelope.Object)
	isThin := false
	switch objectType {
	case "event":
	case "v2.core.event":
		isThin = true
	default:
		return ctx.Result(http.StatusBadRequest, map[string]any{"error": "unsupported event payload"})
	}
	snapshotSecret, thinSecret := s.webhookSecrets()
	secret := snapshotSecret
	if isThin {
		secret = thinSecret
	}
	if secret == "" {
		s.log.Error("msg", "Stripe webhook secret is not configured", "event_payload", stripeEventPayload(isThin))
		return ctx.Result(http.StatusServiceUnavailable, map[string]any{"error": "webhook unavailable"})
	}
	if verr := pkgstripe.VerifyWebhookSignature(secret, req.Header.Get(pkgstripe.HeaderWebhookSignature), body, time.Now()); verr != nil {
		return ctx.Result(http.StatusBadRequest, map[string]any{"error": "invalid signature"})
	}
	event, err := pkgstripe.ParseEvent(body)
	if err != nil {
		return ctx.Result(http.StatusBadRequest, map[string]any{"error": "parse event"})
	}
	eventType := stripeCanonicalEventType(event, isThin)
	switch eventType {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded":
		sessionID, serr := stripeCheckoutSessionID(event, isThin)
		if serr != nil {
			return ctx.Result(http.StatusBadRequest, map[string]any{"error": "invalid checkout session"})
		}
		if perr := s.billing.VerifyAndPostTopup(ctx, sessionID); perr != nil {
			s.log.Warnw("msg", "verify and post topup failed", "session", sessionID, "err", perr)
			if errors.Is(perr, biz.ErrTopupVerificationFailed) {
				return ctx.Result(http.StatusBadRequest, map[string]any{"error": "invalid checkout session"})
			}
			return ctx.Result(http.StatusInternalServerError, map[string]any{"error": "post topup"})
		}
	case "checkout.session.expired":
		if isThin {
			sessionID, serr := stripeCheckoutSessionID(event, true)
			if serr != nil {
				return ctx.Result(http.StatusBadRequest, map[string]any{"error": "invalid checkout session"})
			}
			if cerr := s.billing.CancelTopupFromProvider(ctx, sessionID); cerr != nil {
				var appErr *apierr.AppError
				if errors.As(cerr, &appErr) && appErr.Code == apierr.ResourceNotFound {
					s.log.Infow("msg", "ignore expired checkout session without local topup", "session", sessionID)
					break
				}
				s.log.Warnw("msg", "cancel expired topup failed", "session", sessionID, "err", cerr)
				return ctx.Result(http.StatusInternalServerError, map[string]any{"error": "cancel topup"})
			}
			break
		}
		var sess struct {
			ID       string            `json:"id"`
			Metadata map[string]string `json:"metadata"`
		}
		if err := json.Unmarshal(event.Data.Object, &sess); err == nil && sess.ID != "" && sess.Metadata["kind"] == "topup" {
			paymentRef := sess.Metadata["payment_id"]
			if paymentRef == "" {
				paymentRef = sess.ID
			}
			if cerr := s.billing.CancelTopupFromProvider(ctx, paymentRef); cerr != nil {
				s.log.Warnw("msg", "cancel expired topup failed", "session", sess.ID, "err", cerr)
				return ctx.Result(500, map[string]any{"error": "cancel topup"})
			}
		}
	case "refund.created", "refund.updated", "refund.failed":
		refundID, rerr := stripeRelatedObjectID(event, isThin, "refund")
		if rerr != nil {
			return ctx.Result(http.StatusBadRequest, map[string]any{"error": "invalid refund"})
		}
		if rerr := s.billing.ReconcileTopupRefund(ctx, refundID); rerr != nil {
			if errors.Is(rerr, biz.ErrTopupRefundNotFound) {
				s.log.Infow("msg", "ignore Stripe refund without local topup", "refund", refundID)
				break
			}
			s.log.Warnw("msg", "reconcile topup refund failed", "refund", refundID, "err", rerr)
			if errors.Is(rerr, biz.ErrTopupVerificationFailed) {
				return ctx.Result(http.StatusBadRequest, map[string]any{"error": "invalid refund"})
			}
			return ctx.Result(http.StatusInternalServerError, map[string]any{"error": "apply refund"})
		}
	case "charge.refunded":
		chargeID, rerr := stripeRelatedObjectID(event, isThin, "charge")
		if rerr != nil {
			return ctx.Result(http.StatusBadRequest, map[string]any{"error": "invalid refunded charge"})
		}
		if rerr := s.billing.ReconcileTopupChargeRefund(ctx, chargeID); rerr != nil {
			if errors.Is(rerr, biz.ErrTopupRefundNotFound) {
				s.log.Infow("msg", "ignore Stripe refunded charge without local topup", "charge", chargeID)
				break
			}
			s.log.Warnw("msg", "reconcile topup charge refunds failed", "charge", chargeID, "err", rerr)
			if errors.Is(rerr, biz.ErrTopupVerificationFailed) {
				return ctx.Result(http.StatusBadRequest, map[string]any{"error": "invalid refunded charge"})
			}
			return ctx.Result(http.StatusInternalServerError, map[string]any{"error": "apply charge refunds"})
		}
	case "invoice.payment_failed":
		s.handlePaymentFailed(ctx, event.Data.Object)
	}
	return ctx.Result(200, map[string]any{"received": true})
}

func stripeRelatedObjectID(event *pkgstripe.Event, thin bool, objectType string) (string, error) {
	if event == nil {
		return "", errors.New("event is required")
	}
	if thin {
		if event.RelatedObject == nil || strings.TrimSpace(event.RelatedObject.Type) != objectType || strings.TrimSpace(event.RelatedObject.ID) == "" {
			return "", errors.New("related object mismatch")
		}
		return strings.TrimSpace(event.RelatedObject.ID), nil
	}
	var object struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(event.Data.Object, &object); err != nil || strings.TrimSpace(object.ID) == "" {
		return "", errors.New("snapshot object mismatch")
	}
	return strings.TrimSpace(object.ID), nil
}

func stripeEventPayload(thin bool) string {
	if thin {
		return "thin"
	}
	return "snapshot"
}

func stripeCanonicalEventType(event *pkgstripe.Event, thin bool) string {
	if event == nil {
		return ""
	}
	eventType := strings.TrimSpace(event.Type)
	if thin {
		switch eventType {
		case "v1.checkout.session.completed",
			"v1.checkout.session.async_payment_succeeded",
			"v1.checkout.session.expired",
			"v1.refund.created",
			"v1.refund.updated",
			"v1.charge.refunded":
			return strings.TrimPrefix(eventType, "v1.")
		}
	}
	return eventType
}

func stripeCheckoutSessionID(event *pkgstripe.Event, thin bool) (string, error) {
	if event == nil {
		return "", errors.New("event is required")
	}
	if thin {
		if event.RelatedObject == nil ||
			strings.TrimSpace(event.RelatedObject.Type) != "checkout.session" ||
			strings.TrimSpace(event.RelatedObject.ID) == "" {
			return "", errors.New("thin event has no checkout session reference")
		}
		return strings.TrimSpace(event.RelatedObject.ID), nil
	}
	var sess struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(event.Data.Object, &sess); err != nil || strings.TrimSpace(sess.ID) == "" {
		return "", errors.New("snapshot event has no checkout session")
	}
	return strings.TrimSpace(sess.ID), nil
}

// handlePaymentFailed emits an external notification. Best-effort — we log and
// swallow any emit error so Stripe doesn't retry the webhook for our sake.
func (s *PaymentService) handlePaymentFailed(ctx transporthttp.Context, object json.RawMessage) {
	if s.notify == nil {
		return
	}
	var inv struct {
		ID                 string `json:"id"`
		Customer           string `json:"customer"`
		CustomerEmail      string `json:"customer_email"`
		AmountDue          int64  `json:"amount_due"`
		Currency           string `json:"currency"`
		AttemptCount       int    `json:"attempt_count"`
		NextPaymentAttempt *int64 `json:"next_payment_attempt"`
		HostedInvoiceURL   string `json:"hosted_invoice_url"`
	}
	if err := json.Unmarshal(object, &inv); err != nil {
		s.log.Warnw("msg", "unmarshal payment_failed invoice", "err", err)
		return
	}
	title := "Stripe 支付失败"
	body := fmt.Sprintf("- Invoice：%s\n- 客户：%s\n- 金额：%s %.2f\n- 第 %d 次尝试",
		inv.ID, valueOr(inv.CustomerEmail, inv.Customer),
		formatCurrency(inv.Currency), float64(inv.AmountDue)/100.0,
		inv.AttemptCount,
	)
	if inv.HostedInvoiceURL != "" {
		body += "\n- 账单页：" + inv.HostedInvoiceURL
	}
	if err := s.notify.Emit(ctx, biz.NotifyKindPaymentFailed, inv.ID, title, body); err != nil {
		s.log.Warnw("msg", "notify payment_failed", "invoice", inv.ID, "err", err)
	}
}

func valueOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func formatCurrency(c string) string {
	if c == "" {
		return "USD"
	}
	// Stripe returns lowercase; uppercase for display.
	up := ""
	for _, r := range c {
		if r >= 'a' && r <= 'z' {
			r -= 'a' - 'A'
		}
		up += string(r)
	}
	return up
}
