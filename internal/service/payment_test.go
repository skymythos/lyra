package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type stripeWebhookBillingStub struct {
	posted    []string
	canceled  []string
	refunded  []string
	charges   []string
	cancelErr error
	refundErr error
}

func (s *stripeWebhookBillingStub) ReconcileTopupChargeRefund(_ context.Context, chargeID string) error {
	s.charges = append(s.charges, chargeID)
	return s.refundErr
}

func (s *stripeWebhookBillingStub) ReconcileTopupRefund(_ context.Context, refundID string) error {
	s.refunded = append(s.refunded, refundID)
	return s.refundErr
}

type stripeWebhookNotificationStub struct {
	calls int
}

func (s *stripeWebhookBillingStub) VerifyAndPostTopup(_ context.Context, sessionID string) error {
	s.posted = append(s.posted, sessionID)
	return nil
}

func (s *stripeWebhookBillingStub) CancelTopupFromProvider(_ context.Context, sessionID string) error {
	s.canceled = append(s.canceled, sessionID)
	return s.cancelErr
}

func (s *stripeWebhookNotificationStub) Emit(context.Context, string, string, string, string) error {
	s.calls++
	return nil
}

func TestStripeWebhookFailsClosedWithoutSecret(t *testing.T) {
	service := NewPaymentService(nil, nil, live.New(&live.Snapshot{}), log.DefaultLogger)
	status := invokeStripeWebhook(t, service, `{"id":"evt_full","object":"event","type":"customer.created","data":{"object":{"id":"cus_123"}}}`)
	if status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", status, http.StatusServiceUnavailable)
	}
}

func TestStripeWebhookRejectsOversizedBody(t *testing.T) {
	service := NewPaymentService(nil, nil, live.New(&live.Snapshot{
		Stripe: conf.Stripe{WebhookSecret: "whsec_test"},
	}), log.DefaultLogger)
	status := invokeStripeWebhook(t, service, strings.Repeat("x", (1<<20)+1))
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want %d", status, http.StatusRequestEntityTooLarge)
	}
}

func TestStripeWebhookRejectsInvalidSignature(t *testing.T) {
	service := NewPaymentService(nil, nil, live.New(&live.Snapshot{
		Stripe: conf.Stripe{WebhookSecret: "whsec_test"},
	}), log.DefaultLogger)
	server := transporthttp.NewServer()
	server.Route("/").POST("webhook", service.StripeWebhook)
	req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(`{}`))
	req.Header.Set("Stripe-Signature", "t=1,v1=invalid")
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusBadRequest)
	}
}

func TestStripeWebhookRejectsUnknownPayloadKind(t *testing.T) {
	service := NewPaymentService(nil, nil, live.New(&live.Snapshot{
		Stripe: conf.Stripe{
			WebhookSecret:     "whsec_full",
			ThinWebhookSecret: "whsec_thin",
		},
	}), log.DefaultLogger)
	status := invokeSignedStripeWebhook(t, service, `{"id":"evt_unknown","object":"unknown.event"}`, "whsec_full")
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", status, http.StatusBadRequest)
	}
}

func TestStripeWebhookUsesEventSpecificSigningSecret(t *testing.T) {
	service := NewPaymentService(nil, nil, live.New(&live.Snapshot{
		Stripe: conf.Stripe{
			WebhookSecret:     "whsec_full",
			ThinWebhookSecret: "whsec_thin",
		},
	}), log.DefaultLogger)
	snapshotBody := `{"id":"evt_full","object":"event","type":"customer.created","data":{"object":{"id":"cus_123"}}}`
	thinBody := `{"id":"evt_thin","object":"v2.core.event","type":"v1.customer.created","related_object":{"id":"cus_123","type":"customer"}}`
	snapshotWithoutData := `{"id":"evt_full","object":"event","type":"customer.created","related_object":{"id":"cus_123","type":"customer"}}`

	tests := []struct {
		name       string
		body       string
		secret     string
		wantStatus int
	}{
		{name: "snapshot accepts full secret", body: snapshotBody, secret: "whsec_full", wantStatus: http.StatusOK},
		{name: "snapshot rejects thin secret", body: snapshotBody, secret: "whsec_thin", wantStatus: http.StatusBadRequest},
		{name: "snapshot without data still rejects thin secret", body: snapshotWithoutData, secret: "whsec_thin", wantStatus: http.StatusBadRequest},
		{name: "thin accepts thin secret", body: thinBody, secret: "whsec_thin", wantStatus: http.StatusOK},
		{name: "thin rejects full secret", body: thinBody, secret: "whsec_full", wantStatus: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			status := invokeSignedStripeWebhook(t, service, tt.body, tt.secret)
			if status != tt.wantStatus {
				t.Fatalf("status = %d, want %d", status, tt.wantStatus)
			}
		})
	}
}

func TestStripeWebhookFailsClosedForThinEventWithoutThinSecret(t *testing.T) {
	service := NewPaymentService(nil, nil, live.New(&live.Snapshot{
		Stripe: conf.Stripe{WebhookSecret: "whsec_full"},
	}), log.DefaultLogger)
	body := `{"id":"evt_thin","object":"v2.core.event","type":"v1.customer.created","related_object":{"id":"cus_123","type":"customer"}}`

	status := invokeSignedStripeWebhook(t, service, body, "whsec_full")
	if status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want %d", status, http.StatusServiceUnavailable)
	}
}

func TestStripeWebhookProcessesThinCheckoutEventsByRelatedObject(t *testing.T) {
	billing := &stripeWebhookBillingStub{}
	service := NewPaymentService(billing, nil, live.New(&live.Snapshot{
		Stripe: conf.Stripe{
			WebhookSecret:     "whsec_full",
			ThinWebhookSecret: "whsec_thin",
		},
	}), log.DefaultLogger)

	for _, eventType := range []string{"v1.checkout.session.completed", "v1.checkout.session.async_payment_succeeded"} {
		body := `{"id":"evt_thin","object":"v2.core.event","type":"` + eventType + `","related_object":{"id":"cs_paid","type":"checkout.session"}}`
		if status := invokeSignedStripeWebhook(t, service, body, "whsec_thin"); status != http.StatusOK {
			t.Fatalf("%s status = %d, want %d", eventType, status, http.StatusOK)
		}
	}
	expired := `{"id":"evt_expired","object":"v2.core.event","type":"v1.checkout.session.expired","related_object":{"id":"cs_expired","type":"checkout.session"}}`
	if status := invokeSignedStripeWebhook(t, service, expired, "whsec_thin"); status != http.StatusOK {
		t.Fatalf("expired status = %d, want %d", status, http.StatusOK)
	}

	if got := strings.Join(billing.posted, ","); got != "cs_paid,cs_paid" {
		t.Fatalf("posted sessions = %q", got)
	}
	if got := strings.Join(billing.canceled, ","); got != "cs_expired" {
		t.Fatalf("canceled sessions = %q", got)
	}
}

func TestStripeWebhookReconcilesSnapshotAndThinRefundEvents(t *testing.T) {
	billing := &stripeWebhookBillingStub{}
	service := NewPaymentService(billing, nil, live.New(&live.Snapshot{Stripe: conf.Stripe{
		WebhookSecret: "whsec_full", ThinWebhookSecret: "whsec_thin",
	}}), log.DefaultLogger)

	snapshot := `{"id":"evt_refund","object":"event","type":"refund.created","data":{"object":{"id":"re_snapshot","object":"refund","amount":425}}}`
	if status := invokeSignedStripeWebhook(t, service, snapshot, "whsec_full"); status != http.StatusOK {
		t.Fatalf("snapshot status = %d, want %d", status, http.StatusOK)
	}
	thin := `{"id":"evt_refund_thin","object":"v2.core.event","type":"v1.refund.updated","related_object":{"id":"re_thin","type":"refund"}}`
	if status := invokeSignedStripeWebhook(t, service, thin, "whsec_thin"); status != http.StatusOK {
		t.Fatalf("thin status = %d, want %d", status, http.StatusOK)
	}
	if got := strings.Join(billing.refunded, ","); got != "re_snapshot,re_thin" {
		t.Fatalf("refunds = %q", got)
	}
}

func TestStripeWebhookReconcilesRefundedCharge(t *testing.T) {
	billing := &stripeWebhookBillingStub{}
	service := NewPaymentService(billing, nil, live.New(&live.Snapshot{Stripe: conf.Stripe{
		WebhookSecret: "whsec_full", ThinWebhookSecret: "whsec_thin",
	}}), log.DefaultLogger)

	snapshot := `{"id":"evt_charge","object":"event","type":"charge.refunded","data":{"object":{"id":"ch_snapshot","object":"charge"}}}`
	if status := invokeSignedStripeWebhook(t, service, snapshot, "whsec_full"); status != http.StatusOK {
		t.Fatalf("snapshot status = %d", status)
	}
	thin := `{"id":"evt_charge_thin","object":"v2.core.event","type":"v1.charge.refunded","related_object":{"id":"ch_thin","type":"charge"}}`
	if status := invokeSignedStripeWebhook(t, service, thin, "whsec_thin"); status != http.StatusOK {
		t.Fatalf("thin status = %d", status)
	}
	if got := strings.Join(billing.charges, ","); got != "ch_snapshot,ch_thin" {
		t.Fatalf("charges = %q", got)
	}
}

func TestStripeWebhookRejectsThinCheckoutWithoutCheckoutSessionReference(t *testing.T) {
	service := NewPaymentService(&stripeWebhookBillingStub{}, nil, live.New(&live.Snapshot{
		Stripe: conf.Stripe{ThinWebhookSecret: "whsec_thin"},
	}), log.DefaultLogger)
	body := `{"id":"evt_thin","object":"v2.core.event","type":"v1.checkout.session.completed","related_object":{"id":"pi_123","type":"payment_intent"}}`

	status := invokeSignedStripeWebhook(t, service, body, "whsec_thin")
	if status != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", status, http.StatusBadRequest)
	}
}

func TestStripeWebhookAcknowledgesUnknownThinExpiredCheckoutSession(t *testing.T) {
	billing := &stripeWebhookBillingStub{
		cancelErr: apierr.New(apierr.ResourceNotFound, "payment not found"),
	}
	service := NewPaymentService(billing, nil, live.New(&live.Snapshot{
		Stripe: conf.Stripe{ThinWebhookSecret: "whsec_thin"},
	}), log.DefaultLogger)
	body := `{"id":"evt_expired","object":"v2.core.event","type":"v1.checkout.session.expired","related_object":{"id":"cs_external","type":"checkout.session"}}`

	status := invokeSignedStripeWebhook(t, service, body, "whsec_thin")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d", status, http.StatusOK)
	}
	if got := strings.Join(billing.canceled, ","); got != "cs_external" {
		t.Fatalf("canceled sessions = %q", got)
	}
}

func TestStripeWebhookDoesNotProjectThinInvoiceIntoPartialFullEvent(t *testing.T) {
	notify := &stripeWebhookNotificationStub{}
	service := NewPaymentService(nil, notify, live.New(&live.Snapshot{
		Stripe: conf.Stripe{ThinWebhookSecret: "whsec_thin"},
	}), log.DefaultLogger)
	body := `{"id":"evt_invoice","object":"v2.core.event","type":"v1.invoice.payment_failed","related_object":{"id":"in_123","type":"invoice"}}`

	status := invokeSignedStripeWebhook(t, service, body, "whsec_thin")
	if status != http.StatusOK {
		t.Fatalf("status = %d, want %d", status, http.StatusOK)
	}
	if notify.calls != 0 {
		t.Fatalf("notification calls = %d, want 0", notify.calls)
	}
}

func invokeStripeWebhook(t *testing.T, service *PaymentService, body string) int {
	t.Helper()
	server := transporthttp.NewServer()
	server.Route("/").POST("webhook", service.StripeWebhook)
	req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(body))
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	return recorder.Code
}

func invokeSignedStripeWebhook(t *testing.T, service *PaymentService, body, secret string) int {
	t.Helper()
	server := transporthttp.NewServer()
	server.Route("/").POST("webhook", service.StripeWebhook)
	req := httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(body))
	req.Header.Set("Stripe-Signature", stripeWebhookSignature(secret, []byte(body), time.Now()))
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, req)
	return recorder.Code
}

func stripeWebhookSignature(secret string, body []byte, now time.Time) string {
	timestamp := strconv.FormatInt(now.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(timestamp + "." + string(body)))
	return "t=" + timestamp + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}
