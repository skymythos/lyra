package biz

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

type fakeTopupGateway struct {
	status         *TopupCheckoutStatus
	getErr         error
	getCalls       []string
	create         func(TopupCheckoutInput) (string, string, string, time.Time, error)
	canceled       []string
	invoice        *TopupInvoice
	createCustomer func(CreateCustomerInput) (string, error)
	refund         *TopupRefund
	refundErr      error
	chargeRefunds  []string
	createdRefund  *TopupRefund
	foundRefund    *TopupRefund
}

func (f *fakeTopupGateway) FindTopupRefundByRequest(_ context.Context, _, _ string) (*TopupRefund, error) {
	return f.foundRefund, nil
}

func (f *fakeTopupGateway) CreateTopupRefund(_ context.Context, paymentIntentID string, amount int64, requestID string) (*TopupRefund, error) {
	if f.createdRefund == nil {
		return nil, errors.New("refund not configured")
	}
	copy := *f.createdRefund
	if copy.PaymentIntentID != paymentIntentID || copy.AmountUsdCents != amount || copy.RequestID != requestID {
		return nil, errors.New("refund input mismatch")
	}
	return &copy, nil
}

func (f *fakeTopupGateway) GetTopupRefund(_ context.Context, _ string) (*TopupRefund, error) {
	return f.refund, f.refundErr
}

func (f *fakeTopupGateway) ListTopupRefundIDsByCharge(_ context.Context, _ string) ([]string, error) {
	return f.chargeRefunds, f.refundErr
}

func (f *fakeTopupGateway) CreateTopupCheckout(_ context.Context, in TopupCheckoutInput) (string, string, string, time.Time, error) {
	if f.create == nil {
		panic("not called")
	}
	return f.create(in)
}

func (f *fakeTopupGateway) CreateCustomer(_ context.Context, in CreateCustomerInput) (string, error) {
	if f.createCustomer == nil {
		panic("not called")
	}
	return f.createCustomer(in)
}

func TestTopupCheckoutCreatesLocalPaymentBeforeStripeSession(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.roles[[2]int64{7, 42}] = RoleOwner
	repo := &fakeBillingRepo{}
	gateway := &fakeTopupGateway{create: func(TopupCheckoutInput) (string, string, string, time.Time, error) {
		if repo.topupSession == nil {
			t.Fatal("Stripe gateway called before local topup payment was persisted")
		}
		return "", "secret", "cs_test_local_first", time.Now().Add(30 * time.Minute), nil
	}}
	uc := NewBillingUsecase(repo, ws, gateway, nil, log.NewStdLogger(io.Discard))

	result, err := uc.TopupCheckout(context.Background(), 7, TopupCheckoutInput{
		WorkspaceID: 42, AmountUsdCents: 1000, BillingEmail: "payer@example.com", UIMode: "custom",
	})
	if err != nil {
		t.Fatalf("TopupCheckout() error = %v", err)
	}
	if result.PaymentID == 0 || repo.topupSession.Status != "pending" {
		t.Fatalf("payment = %#v, stored status = %q", result, repo.topupSession.Status)
	}
}

func TestTopupCheckoutBindsWorkspaceStripeCustomer(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.roles[[2]int64{7, 42}] = RoleOwner
	repo := &fakeBillingRepo{existing: &PaymentMethod{WorkspaceID: 42, StripeCustomerID: "cus_workspace_42"}}
	gateway := &fakeTopupGateway{create: func(in TopupCheckoutInput) (string, string, string, time.Time, error) {
		if in.CustomerID != "cus_workspace_42" {
			t.Fatalf("CustomerID = %q", in.CustomerID)
		}
		return "", "secret", "cs_customer", time.Now().Add(time.Minute), nil
	}}
	uc := NewBillingUsecase(repo, ws, gateway, nil, log.NewStdLogger(io.Discard))
	if _, err := uc.TopupCheckout(context.Background(), 7, TopupCheckoutInput{WorkspaceID: 42, AmountUsdCents: 1000, BillingEmail: "payer@example.com"}); err != nil {
		t.Fatal(err)
	}
}

func TestTopupCheckoutReplacesMissingStripeCustomerAndRetriesOnce(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.roles[[2]int64{7, 42}] = RoleOwner
	repo := &fakeBillingRepo{existing: &PaymentMethod{WorkspaceID: 42, StripeCustomerID: "cus_stale"}}
	var checkoutCustomers []string
	gateway := &fakeTopupGateway{
		create: func(in TopupCheckoutInput) (string, string, string, time.Time, error) {
			checkoutCustomers = append(checkoutCustomers, in.CustomerID)
			if len(checkoutCustomers) == 1 {
				return "", "", "", time.Time{}, ErrStripeCustomerMissing
			}
			return "", "secret", "cs_recovered", time.Now().Add(time.Minute), nil
		},
		createCustomer: func(in CreateCustomerInput) (string, error) {
			if in.WorkspaceID != 42 || in.Email != "" || in.WorkspaceName != "" || in.Kind != WorkspaceTypeEnterprise {
				t.Fatalf("CreateCustomerInput = %#v", in)
			}
			if !strings.HasPrefix(in.IdempotencyKey, "platform-customer-recovery-ws_16-") || in.IdempotencyKey == "platform-customer-ws_16" {
				t.Fatalf("recovery idempotency key = %q", in.IdempotencyKey)
			}
			return "cus_fresh", nil
		},
	}

	result, err := NewBillingUsecase(repo, ws, gateway, nil, log.NewStdLogger(io.Discard)).TopupCheckout(
		context.Background(), 7, TopupCheckoutInput{WorkspaceID: 42, AmountUsdCents: 1000, BillingEmail: "payer@example.com"},
	)
	if err != nil {
		t.Fatalf("TopupCheckout() error = %v", err)
	}
	if result.StripeSessionID != "cs_recovered" {
		t.Fatalf("result = %#v", result)
	}
	if len(checkoutCustomers) != 2 || checkoutCustomers[0] != "cus_stale" || checkoutCustomers[1] != "cus_fresh" {
		t.Fatalf("checkout customers = %#v", checkoutCustomers)
	}
	if repo.existing == nil || repo.existing.StripeCustomerID != "cus_fresh" {
		t.Fatalf("payment method = %#v", repo.existing)
	}
}

func TestTopupCheckoutUsesConcurrentStripeCustomerRecoveryWinner(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.roles[[2]int64{7, 42}] = RoleOwner
	repo := &fakeBillingRepo{existing: &PaymentMethod{WorkspaceID: 42, StripeCustomerID: "cus_stale"}}
	var checkoutCustomers []string
	gateway := &fakeTopupGateway{
		create: func(in TopupCheckoutInput) (string, string, string, time.Time, error) {
			checkoutCustomers = append(checkoutCustomers, in.CustomerID)
			if len(checkoutCustomers) == 1 {
				return "", "", "", time.Time{}, ErrStripeCustomerMissing
			}
			return "", "secret", "cs_concurrent_recovery", time.Now().Add(time.Minute), nil
		},
		createCustomer: func(CreateCustomerInput) (string, error) {
			// Simulate another request completing while Stripe rejects this
			// overlapping attempt under the shared idempotency key.
			repo.existing.StripeCustomerID = "cus_winner"
			return "", ErrStripeCustomerCreateInProgress
		},
	}

	result, err := NewBillingUsecase(repo, ws, gateway, nil, log.NewStdLogger(io.Discard)).TopupCheckout(
		context.Background(), 7, TopupCheckoutInput{WorkspaceID: 42, AmountUsdCents: 1000, BillingEmail: "other@example.com"},
	)
	if err != nil {
		t.Fatalf("TopupCheckout() error = %v", err)
	}
	if result.StripeSessionID != "cs_concurrent_recovery" {
		t.Fatalf("result = %#v", result)
	}
	if len(checkoutCustomers) != 2 || checkoutCustomers[1] != "cus_winner" {
		t.Fatalf("checkout customers = %#v", checkoutCustomers)
	}
}

func TestStripeCustomerRecoveryIdempotencyKeyIsStablePerMissingCustomer(t *testing.T) {
	first := stripeCustomerRecoveryIdempotencyKey(42, "cus_missing_a")
	if first != stripeCustomerRecoveryIdempotencyKey(42, "cus_missing_a") {
		t.Fatal("same missing Customer must reuse the recovery operation key")
	}
	if first == stripeCustomerRecoveryIdempotencyKey(42, "cus_missing_b") {
		t.Fatal("a later missing replacement Customer must use a new operation key")
	}
	if first == "platform-customer-ws_16" {
		t.Fatal("recovery must not reuse the initial provisioning key")
	}
}

func (f *fakeTopupGateway) GetTopupCheckout(_ context.Context, sessionID string) (*TopupCheckoutStatus, error) {
	f.getCalls = append(f.getCalls, sessionID)
	return f.status, f.getErr
}

func (f *fakeTopupGateway) CancelTopupCheckout(_ context.Context, sessionID string) error {
	f.canceled = append(f.canceled, sessionID)
	return nil
}

func (f *fakeTopupGateway) GetTopupInvoice(_ context.Context, _ string) (*TopupInvoice, error) {
	return f.invoice, nil
}

func TestTopupCheckoutMarksLocalPaymentFailedWhenStripeCreationFails(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.roles[[2]int64{7, 42}] = RoleOwner
	repo := &fakeBillingRepo{}
	gateway := &fakeTopupGateway{create: func(TopupCheckoutInput) (string, string, string, time.Time, error) {
		return "", "", "", time.Time{}, errors.New("stripe unavailable")
	}}
	uc := NewBillingUsecase(repo, ws, gateway, nil, log.NewStdLogger(io.Discard))

	_, err := uc.TopupCheckout(context.Background(), 7, TopupCheckoutInput{
		WorkspaceID: 42, AmountUsdCents: 1000, BillingEmail: "payer@example.com", UIMode: "custom",
	})
	if err == nil {
		t.Fatal("TopupCheckout() error = nil, want Stripe failure")
	}
	if repo.topupSession == nil || repo.topupSession.Status != "failed" {
		t.Fatalf("local payment = %#v, want failed", repo.topupSession)
	}
}

func TestTopupCancelExpiresStripeAndKeepsCanceledPayment(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.roles[[2]int64{7, 42}] = RoleOwner
	repo := &fakeBillingRepo{topupSession: &TopupSession{
		ID: 88, WorkspaceID: 42, StripeSessionID: "cs_test_cancel", Status: "pending",
	}}
	gateway := &fakeTopupGateway{status: &TopupCheckoutStatus{Status: "open", PaymentStatus: "unpaid"}}
	uc := NewBillingUsecase(repo, ws, gateway, nil, log.NewStdLogger(io.Discard))

	sess, err := uc.TopupCancel(context.Background(), 7, 42, idcodec.Encode(idcodec.PrefixTopup, 88))
	if err != nil {
		t.Fatalf("TopupCancel() error = %v", err)
	}
	if sess.Status != "canceled" {
		t.Fatalf("status = %q, want canceled", sess.Status)
	}
	if len(gateway.canceled) != 1 || gateway.canceled[0] != "cs_test_cancel" {
		t.Fatalf("expired Stripe sessions = %v", gateway.canceled)
	}
}

func TestTopupCancelRejectsPaymentFromDifferentWorkspace(t *testing.T) {
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.roles[[2]int64{7, 43}] = RoleOwner
	repo := &fakeBillingRepo{topupSession: &TopupSession{ID: 88, WorkspaceID: 42, Status: "pending"}}
	uc := NewBillingUsecase(repo, ws, &fakeTopupGateway{}, nil, log.NewStdLogger(io.Discard))

	_, err := uc.TopupCancel(context.Background(), 7, 43, idcodec.Encode(idcodec.PrefixTopup, 88))
	if got := apierr.From(err).Code; got != apierr.ResourceNotFound {
		t.Fatalf("workspace mismatch error = %v, want ResourceNotFound", err)
	}
}

func TestTopupConfirmReconcilesPaidStripeSession(t *testing.T) {
	repo := &fakeBillingRepo{
		wallet: &Wallet{WorkspaceID: 42, BalanceUsdCents: 500},
		topupSession: &TopupSession{
			ID:              88,
			WorkspaceID:     42,
			StripeSessionID: "cs_test_paid",
			AmountUsdCents:  1000,
			Status:          "pending",
		},
	}
	gateway := &fakeTopupGateway{status: &TopupCheckoutStatus{
		SessionID: "cs_test_paid", Status: "complete", PaymentStatus: "paid",
		Mode: "payment", Currency: "usd", AmountTotal: 1000,
		Metadata: map[string]string{
			"kind": "topup", "payment_id": idcodec.Encode(idcodec.PrefixTopup, 88),
			"workspace_id": idcodec.Encode(idcodec.PrefixWorkspace, 42), "amount_usd_cents": "1000",
		},
	}}
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.roles[[2]int64{7, 42}] = RoleOwner
	uc := NewBillingUsecase(repo, ws, gateway, nil, log.NewStdLogger(io.Discard))

	sess, balance, err := uc.TopupConfirm(context.Background(), 7, 42, "cs_test_paid")
	if err != nil {
		t.Fatalf("TopupConfirm() error = %v", err)
	}
	if sess.Status != "posted" {
		t.Fatalf("status = %q, want posted", sess.Status)
	}
	if balance != 1500 {
		t.Fatalf("balance = %d, want 1500", balance)
	}
	if len(gateway.getCalls) != 1 || len(repo.postTopupCalls) != 1 {
		t.Fatalf("reconcile calls = gateway %v repo %v", gateway.getCalls, repo.postTopupCalls)
	}
}

func TestTopupConfirmRejectsPaidSessionWithAnotherWorkspaceMetadata(t *testing.T) {
	repo := &fakeBillingRepo{topupSession: &TopupSession{
		ID: 88, WorkspaceID: 42, StripeSessionID: "cs_wrong_workspace", AmountUsdCents: 1000, Status: "pending",
	}}
	gateway := &fakeTopupGateway{status: &TopupCheckoutStatus{
		SessionID: "cs_wrong_workspace", Status: "complete", PaymentStatus: "paid",
		Mode: "payment", Currency: "usd", AmountTotal: 1000,
		Metadata: map[string]string{
			"kind": "topup", "payment_id": idcodec.Encode(idcodec.PrefixTopup, 88),
			"workspace_id": idcodec.Encode(idcodec.PrefixWorkspace, 43), "amount_usd_cents": "1000",
		},
	}}
	ws, wsRepo := newTestWorkspaceUsecase()
	wsRepo.roles[[2]int64{7, 42}] = RoleOwner
	_, _, err := NewBillingUsecase(repo, ws, gateway, nil, log.NewStdLogger(io.Discard)).TopupConfirm(context.Background(), 7, 42, "cs_wrong_workspace")
	if !errors.Is(err, ErrTopupVerificationFailed) || len(repo.postTopupCalls) != 0 {
		t.Fatalf("error = %v, post calls = %v", err, repo.postTopupCalls)
	}
}

func TestVerifyAndPostTopupValidatesProviderEvidenceAndIsIdempotent(t *testing.T) {
	paymentID := int64(88)
	workspaceID := int64(42)
	repo := &fakeBillingRepo{
		topupSession: &TopupSession{
			ID: paymentID, WorkspaceID: workspaceID, StripeSessionID: "cs_test_verified",
			AmountUsdCents: 1000, Status: "pending",
		},
	}
	gateway := &fakeTopupGateway{status: &TopupCheckoutStatus{
		SessionID: "cs_test_verified", Status: "complete", PaymentStatus: "paid",
		Mode: "payment", Currency: "usd", AmountTotal: 1000,
		Metadata: map[string]string{
			"kind": "topup", "payment_id": idcodec.Encode(idcodec.PrefixTopup, paymentID),
			"workspace_id": idcodec.Encode(idcodec.PrefixWorkspace, workspaceID), "amount_usd_cents": "1000",
		},
	}}
	uc := NewBillingUsecase(repo, nil, gateway, nil, log.NewStdLogger(io.Discard))

	if err := uc.VerifyAndPostTopup(context.Background(), "cs_test_verified"); err != nil {
		t.Fatalf("VerifyAndPostTopup() first call error = %v", err)
	}
	if err := uc.VerifyAndPostTopup(context.Background(), "cs_test_verified"); err != nil {
		t.Fatalf("VerifyAndPostTopup() duplicate call error = %v", err)
	}
	if len(repo.postTopupCalls) != 1 {
		t.Fatalf("wallet post calls = %d, want 1", len(repo.postTopupCalls))
	}
}

func TestVerifyAndPostTopupMirrorsWorkspaceBoundInvoice(t *testing.T) {
	paymentID, workspaceID := int64(88), int64(42)
	repo := &fakeBillingRepo{existing: &PaymentMethod{WorkspaceID: workspaceID, StripeCustomerID: "cus_ws"}, topupSession: &TopupSession{ID: paymentID, WorkspaceID: workspaceID, StripeSessionID: "cs_invoice", AmountUsdCents: 1000, Status: "pending"}}
	metadata := map[string]string{"kind": "topup", "payment_id": idcodec.Encode(idcodec.PrefixTopup, paymentID), "workspace_id": idcodec.Encode(idcodec.PrefixWorkspace, workspaceID), "amount_usd_cents": "1000"}
	gateway := &fakeTopupGateway{status: &TopupCheckoutStatus{SessionID: "cs_invoice", CustomerID: "cus_ws", InvoiceID: "in_workspace", Status: "complete", PaymentStatus: "paid", Mode: "payment", Currency: "usd", AmountTotal: 1000, Metadata: metadata}, invoice: &TopupInvoice{Invoice: Invoice{StripeInvoiceID: "in_workspace", AmountUsdCents: 1000, Status: "paid", PDFURL: "https://stripe.test/invoice.pdf"}, Metadata: metadata}}
	uc := NewBillingUsecase(repo, nil, gateway, nil, log.NewStdLogger(io.Discard))
	if err := uc.VerifyAndPostTopup(context.Background(), "cs_invoice"); err != nil {
		t.Fatal(err)
	}
	if repo.topupSession.InvoiceID != "in_workspace" || repo.invoice == nil || repo.invoice.WorkspaceID != workspaceID {
		t.Fatalf("invoice linkage = session %#v invoice %#v", repo.topupSession, repo.invoice)
	}
}

func TestVerifyAndPostTopupRejectsAnotherWorkspaceCustomer(t *testing.T) {
	paymentID, workspaceID := int64(88), int64(42)
	repo := &fakeBillingRepo{existing: &PaymentMethod{WorkspaceID: workspaceID, StripeCustomerID: "cus_ws"}, topupSession: &TopupSession{ID: paymentID, WorkspaceID: workspaceID, StripeSessionID: "cs_wrong_customer", AmountUsdCents: 1000, Status: "pending"}}
	gateway := &fakeTopupGateway{status: &TopupCheckoutStatus{SessionID: "cs_wrong_customer", CustomerID: "cus_other", Status: "complete", PaymentStatus: "paid", Mode: "payment", Currency: "usd", AmountTotal: 1000, Metadata: map[string]string{"kind": "topup", "payment_id": idcodec.Encode(idcodec.PrefixTopup, paymentID), "workspace_id": idcodec.Encode(idcodec.PrefixWorkspace, workspaceID), "amount_usd_cents": "1000"}}}
	err := NewBillingUsecase(repo, nil, gateway, nil, log.NewStdLogger(io.Discard)).VerifyAndPostTopup(context.Background(), "cs_wrong_customer")
	if !errors.Is(err, ErrTopupVerificationFailed) || len(repo.postTopupCalls) != 0 {
		t.Fatalf("error = %v, post calls = %v", err, repo.postTopupCalls)
	}
}

func TestVerifyAndPostTopupRejectsAmountMismatch(t *testing.T) {
	paymentID := int64(88)
	workspaceID := int64(42)
	repo := &fakeBillingRepo{topupSession: &TopupSession{
		ID: paymentID, WorkspaceID: workspaceID, StripeSessionID: "cs_test_mismatch",
		AmountUsdCents: 1000, Status: "pending",
	}}
	gateway := &fakeTopupGateway{status: &TopupCheckoutStatus{
		SessionID: "cs_test_mismatch", Status: "complete", PaymentStatus: "paid",
		Mode: "payment", Currency: "usd", AmountTotal: 2000,
		Metadata: map[string]string{
			"kind": "topup", "payment_id": idcodec.Encode(idcodec.PrefixTopup, paymentID),
			"workspace_id": idcodec.Encode(idcodec.PrefixWorkspace, workspaceID), "amount_usd_cents": "1000",
		},
	}}
	uc := NewBillingUsecase(repo, nil, gateway, nil, log.NewStdLogger(io.Discard))

	err := uc.VerifyAndPostTopup(context.Background(), "cs_test_mismatch")
	if !errors.Is(err, ErrTopupVerificationFailed) {
		t.Fatalf("VerifyAndPostTopup() error = %v, want verification failure", err)
	}
	if len(repo.postTopupCalls) != 0 {
		t.Fatalf("wallet post calls = %d, want 0", len(repo.postTopupCalls))
	}
}

func TestVerifyAndPostTopupPropagatesStripeOutageForRetry(t *testing.T) {
	repo := &fakeBillingRepo{}
	gateway := &fakeTopupGateway{getErr: errors.New("stripe unavailable")}
	uc := NewBillingUsecase(repo, nil, gateway, nil, log.NewStdLogger(io.Discard))

	err := uc.VerifyAndPostTopup(context.Background(), "cs_test_retry")
	if err == nil || errors.Is(err, ErrTopupVerificationFailed) {
		t.Fatalf("VerifyAndPostTopup() error = %v, want retryable provider error", err)
	}
}

func TestReconcileTopupRefundAppliesSucceededActualAmount(t *testing.T) {
	paymentID, workspaceID := int64(88), int64(42)
	repo := &fakeBillingRepo{topupSession: &TopupSession{
		ID: paymentID, WorkspaceID: workspaceID, StripeSessionID: "cs_refunded",
		AmountUsdCents: 1000, Status: "posted",
	}}
	gateway := &fakeTopupGateway{refund: &TopupRefund{
		RefundID: "re_actual", ChargeID: "ch_actual", PaymentIntentID: "pi_actual",
		SessionID: "cs_refunded", AmountUsdCents: 425, Currency: "usd", Status: "succeeded",
	}}
	uc := NewBillingUsecase(repo, nil, gateway, nil, log.NewStdLogger(io.Discard))

	if err := uc.ReconcileTopupRefund(context.Background(), "re_actual"); err != nil {
		t.Fatal(err)
	}
	if repo.appliedRefund == nil || repo.appliedRefund.AmountUsdCents != 425 || repo.appliedRefund.RefundID != "re_actual" {
		t.Fatalf("applied refund = %#v", repo.appliedRefund)
	}
}

func TestReconcileTopupRefundIgnoresNonSucceededState(t *testing.T) {
	repo := &fakeBillingRepo{}
	gateway := &fakeTopupGateway{refund: &TopupRefund{RefundID: "re_pending", Status: "pending"}}
	uc := NewBillingUsecase(repo, nil, gateway, nil, log.NewStdLogger(io.Discard))

	if err := uc.ReconcileTopupRefund(context.Background(), "re_pending"); err != nil {
		t.Fatal(err)
	}
	if repo.appliedRefund != nil {
		t.Fatalf("pending refund was applied: %#v", repo.appliedRefund)
	}
}

func TestCreateAdminTopupRefundReservesBeforeStripeAndDoesNotDoubleDebit(t *testing.T) {
	repo := &fakeBillingRepo{topupSession: &TopupSession{ID: 88, WorkspaceID: 42, StripeSessionID: "cs_refund", AmountUsdCents: 1000, Status: "posted"}}
	gateway := &fakeTopupGateway{
		status:        &TopupCheckoutStatus{SessionID: "cs_refund", Status: "complete", PaymentStatus: "paid", Mode: "payment", Currency: "usd", AmountTotal: 1000, PaymentIntentID: "pi_refund", Metadata: map[string]string{"kind": "topup", "payment_id": idcodec.Encode(idcodec.PrefixTopup, 88), "workspace_id": idcodec.Encode(idcodec.PrefixWorkspace, 42), "amount_usd_cents": "1000"}},
		createdRefund: &TopupRefund{RefundID: "re_admin", ChargeID: "ch_admin", PaymentIntentID: "pi_refund", AmountUsdCents: 425, Currency: "usd", Status: "succeeded", RequestID: "refund-request-123456"},
	}
	uc := NewBillingUsecase(repo, nil, gateway, nil, log.NewStdLogger(io.Discard))
	result, err := uc.CreateAdminTopupRefund(context.Background(), 42, 88, 425, "refund-request-123456", "重复充值")
	if err != nil {
		t.Fatal(err)
	}
	if repo.reservedRefund == nil || repo.appliedRefund == nil {
		t.Fatalf("reserve=%#v apply=%#v", repo.reservedRefund, repo.appliedRefund)
	}
	if result.Status != "succeeded" || result.StripeRefundID != "re_admin" {
		t.Fatalf("result=%#v", result)
	}
}

func TestCreateAdminTopupRefundFindsProviderRefundBeforeRetryingOldKey(t *testing.T) {
	repo := &fakeBillingRepo{topupSession: &TopupSession{ID: 88, WorkspaceID: 42, StripeSessionID: "cs_refund", AmountUsdCents: 1000, Status: "posted"}, reserveExisting: true}
	gateway := &fakeTopupGateway{status: &TopupCheckoutStatus{SessionID: "cs_refund", Status: "complete", PaymentStatus: "paid", Mode: "payment", Currency: "usd", AmountTotal: 1000, PaymentIntentID: "pi_refund", Metadata: map[string]string{"kind": "topup", "payment_id": idcodec.Encode(idcodec.PrefixTopup, 88), "workspace_id": idcodec.Encode(idcodec.PrefixWorkspace, 42), "amount_usd_cents": "1000"}}, foundRefund: &TopupRefund{RefundID: "re_existing", ChargeID: "ch_existing", PaymentIntentID: "pi_refund", AmountUsdCents: 425, Currency: "usd", Status: "succeeded"}}
	result, err := NewBillingUsecase(repo, nil, gateway, nil, log.NewStdLogger(io.Discard)).CreateAdminTopupRefund(context.Background(), 42, 88, 425, "refund-request-123456", "重复充值")
	if err != nil {
		t.Fatal(err)
	}
	if result.StripeRefundID != "re_existing" || repo.appliedRefund == nil {
		t.Fatalf("result=%#v applied=%#v", result, repo.appliedRefund)
	}
}
