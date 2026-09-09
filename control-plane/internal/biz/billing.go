package biz

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

// Wallet is the biz view of a workspace wallet (§5.1).
type Wallet struct {
	WorkspaceID                           int64
	BalanceUsdCents                       int64
	MonthSpendUsdCents                    int64
	BalanceUSD                            string
	RefundableBalanceUSD                  string
	MonthSpendUSD                         string
	CreditLimitUSD                        string
	CreditUsedUSD                         string
	AvailableUSD                          string
	BalanceAlertUsdCents                  int64
	BalanceAlertNotificationIntervalHours *int
	BalanceAlertNotificationMaxCount      *int
	Currency                              string
	BillingEmail                          string
	TaxID                                 string
}

const (
	DefaultBalanceAlertNotificationIntervalHours = 24
	DefaultBalanceAlertNotificationMaxCount      = 3
)

func (w *Wallet) EffectiveBalanceAlertNotificationIntervalHours() int {
	if w.BalanceAlertNotificationIntervalHours != nil {
		return *w.BalanceAlertNotificationIntervalHours
	}
	return DefaultBalanceAlertNotificationIntervalHours
}

func (w *Wallet) EffectiveBalanceAlertNotificationMaxCount() int {
	if w.BalanceAlertNotificationMaxCount != nil {
		return *w.BalanceAlertNotificationMaxCount
	}
	return DefaultBalanceAlertNotificationMaxCount
}

func (w *Wallet) BalanceAlertNotificationIntervalUsesPlatformDefault() bool {
	return w.BalanceAlertNotificationIntervalHours == nil
}

func (w *Wallet) BalanceAlertNotificationMaxCountUsesPlatformDefault() bool {
	return w.BalanceAlertNotificationMaxCount == nil
}

// Subscription is the biz view of a coding-plan subscription (§5.2).
type Subscription struct {
	WorkspaceID        int64
	Tier               string
	Status             string
	PaymentMode        string
	UpgradeMode        string
	MonthlyCreditLimit int64
	CreditsUsed        int64
	CreditsUsedExact   string
	CurrentPeriodStart time.Time
	CurrentPeriodEnd   time.Time
	CancelAtPeriodEnd  bool
}

// PaymentMethod is the biz view of workspace payment info (§5.3).
type PaymentMethod struct {
	WorkspaceID               int64
	StripeCustomerID          string
	StripeCustomerNameLabel   string
	StripeCustomerNameVersion int16
	CardBrand                 string
	CardLast4                 string
	ExpMonth                  int
	ExpYear                   int
	BillingEmail              string
	TaxID                     string
	Currency                  string
}

// BillingRecord is a transaction ledger row (§5.4).
type BillingRecord struct {
	ID              int64
	WorkspaceID     int64
	Time            time.Time
	Type            string
	AmountUsdCents  int64
	AmountUSD       string
	BalanceAfterUSD string
	BillingDay      string
	Timezone        string
	InvoiceID       string
	Status          string
	Note            string
	Source          string
	SourceRef       string
}

// TopupSession tracks a Stripe checkout for a balance top-up (§5.5/5.6).
type TopupSession struct {
	ID               int64
	WorkspaceID      int64
	StripeSessionID  string
	AmountUsdCents   int64
	RefundedUsdCents int64
	BillingEmail     string
	TaxID            string
	PONumber         string
	Status           string
	InvoiceID        string
	PostedAt         *time.Time
	ExpiresAt        *time.Time
	CanceledAt       *time.Time
	CreatedAt        time.Time
}

// TopupRefund is authoritative Stripe evidence for one refund. The amount is
// applied only after Stripe reports the refund as succeeded.
type TopupRefund struct {
	RefundID        string
	ChargeID        string
	PaymentIntentID string
	SessionID       string
	AmountUsdCents  int64
	Currency        string
	Status          string
	RequestID       string
}

// TopupRefundRequest is the Platform-owned state of an Admin initiated refund.
// Reserved and pending amounts have already been removed from the spendable wallet.
type TopupRefundRequest struct {
	RequestID              string
	WorkspaceID            int64
	PaymentID              int64
	AmountUsdCents         int64
	StripeRefundID         string
	Status                 string
	WalletBalanceBeforeUSD string
	WalletBalanceAfterUSD  string
	Reason                 string
	Existing               bool
}

// CreditLimitChange is the atomic result of changing a workspace soft credit
// limit. Wallet contains the post-update state used by trusted admin callers.
type CreditLimitChange struct {
	WorkspaceID int64
	BeforeUSD   string
	AfterUSD    string
	Wallet      *Wallet
}

// BalanceChange is the atomic result of applying a signed exact-USD delta to
// a workspace wallet. Wallet contains the post-update authoritative state.
type BalanceChange struct {
	WorkspaceID int64
	BeforeUSD   string
	AfterUSD    string
	Wallet      *Wallet
}

// BillingRepo is the persistence port for billing reads + wallet mutations.
type BillingRepo interface {
	GetWallet(ctx context.Context, workspaceID int64) (*Wallet, error)
	GetSubscription(ctx context.Context, workspaceID int64) (*Subscription, error)
	GetPaymentMethod(ctx context.Context, workspaceID int64) (*PaymentMethod, error)
	ListRecords(ctx context.Context, workspaceID int64, typ string, from, to *time.Time, offset, limit int) ([]*BillingRecord, int64, error)
	CurrentMonthSpendUsdCents(ctx context.Context, workspaceID int64, now time.Time) (int64, error)
	AvgDailySpendUsdCents(ctx context.Context, workspaceID int64, days int) (int64, error)
	// Topup sessions
	CreateTopupSession(ctx context.Context, s *TopupSession) error
	AttachTopupSession(ctx context.Context, paymentID int64, stripeSessionID string, expiresAt time.Time) error
	GetTopupSession(ctx context.Context, paymentID int64) (*TopupSession, error)
	GetTopupSessionByStripeID(ctx context.Context, stripeSessionID string) (*TopupSession, error)
	MarkTopupStatus(ctx context.Context, paymentID int64, fromStatuses []string, status string) (bool, error)
	CountPendingTopups(ctx context.Context, workspaceID int64, since time.Time) (int64, error)
	// PostTopup atomically marks the pending session posted, credits the
	// wallet, and writes a billing_record. Idempotent: a no-op if the session
	// is already posted. Returns false when there was nothing to post.
	PostTopup(ctx context.Context, paymentID, billingRecordID int64) (bool, error)
	// UpdateWalletContact writes billing_email / tax_id + balance_alert.
	UpdateWalletContact(ctx context.Context, workspaceID int64, fields map[string]any) (*Wallet, error)
	// GetInvoice returns an invoice by (workspace_id, stripe_invoice_id).
	GetInvoice(ctx context.Context, workspaceID int64, stripeInvoiceID string) (*Invoice, error)
	// UpsertPaymentMethod records the Stripe customer for a workspace. If a row
	// already exists (workspace_id PK), it is left untouched — see
	// StripeCustomerProvisioner for the invariant "first customer wins".
	UpsertPaymentMethod(ctx context.Context, workspaceID int64, stripeCustomerID string) error
}

// CreditLimitRepo is the trusted administration extension for enterprise
// wallet soft-credit limits. Keeping it separate avoids broadening lightweight
// BillingRepo adapters that only serve the public billing surface.
type CreditLimitRepo interface {
	SetCreditLimit(ctx context.Context, workspaceID int64, exact, reason string) (*CreditLimitChange, error)
}

// BalanceAdminRepo is the trusted administration extension for manual wallet
// balance corrections. The repository owns the row lock and admission outbox.
type BalanceAdminRepo interface {
	AdjustBalance(ctx context.Context, workspaceID int64, delta, reason string) (*BalanceChange, error)
}

// StripeCustomerRecoveryRepo conditionally replaces a stale Stripe Customer
// binding. Keeping it optional avoids broadening the core BillingRepo contract
// used by read-only adapters and lightweight tests.
type StripeCustomerRecoveryRepo interface {
	ReplacePaymentMethodCustomer(ctx context.Context, workspaceID int64, expectedCustomerID, replacementCustomerID string) (bool, error)
}

type StripeCustomerProfileStateRepo interface {
	MarkStripeCustomerProfileSynced(ctx context.Context, workspaceID int64, customerID, workspaceName string, version int16) (bool, error)
}

// TopupInvoiceRepo is an optional extension implemented by the PostgreSQL
// billing repository. Keeping it separate preserves lightweight BillingRepo
// fakes while allowing invoice synchronization to remain best-effort.
type TopupInvoiceRepo interface {
	AttachTopupInvoice(ctx context.Context, paymentID int64, invoiceID string) error
	UpsertTopupInvoice(ctx context.Context, paymentID int64, invoice *Invoice) error
}

// Invoice is a Stripe invoice mirror (§2.4).
type Invoice struct {
	ID              int64
	WorkspaceID     int64
	StripeInvoiceID string
	AmountUsdCents  int64
	Status          string
	PDFURL          string
	HostedURL       string
	IssuedAt        time.Time
}

// PortalGateway abstracts the Stripe customer portal.
type PortalGateway interface {
	CreatePortalSession(ctx context.Context, customerID, returnURL string) (string, error)
}

// BillingUsecase serves the billing read surface + topup orchestration.
type BillingUsecase struct {
	repo   BillingRepo
	ws     *WorkspaceUsecase
	topups TopupGateway
	portal PortalGateway
	log    *log.Helper
}

// TopupGateway abstracts the Stripe checkout creation for balance top-ups.
type TopupGateway interface {
	CreateTopupCheckout(ctx context.Context, in TopupCheckoutInput) (checkoutURL, clientSecret, sessionID string, expiresAt time.Time, err error)
	GetTopupCheckout(ctx context.Context, sessionID string) (*TopupCheckoutStatus, error)
	CancelTopupCheckout(ctx context.Context, sessionID string) error
}

// TopupRefundGateway resolves a Stripe Refund back to its Checkout Session.
// It is optional so non-Stripe and lightweight test gateways stay narrow.
type TopupRefundGateway interface {
	GetTopupRefund(ctx context.Context, refundID string) (*TopupRefund, error)
}

type TopupRefundCreateGateway interface {
	CreateTopupRefund(ctx context.Context, paymentIntentID string, amountUsdCents int64, requestID string) (*TopupRefund, error)
}

type TopupRefundLookupGateway interface {
	FindTopupRefundByRequest(ctx context.Context, paymentIntentID, requestID string) (*TopupRefund, error)
}

type TopupChargeRefundGateway interface {
	ListTopupRefundIDsByCharge(ctx context.Context, chargeID string) ([]string, error)
}

// TopupRefundRepo atomically debits a posted top-up and writes its refund
// ledger row. Implementations must be idempotent by Stripe refund ID.
type TopupRefundRepo interface {
	ApplyTopupRefund(ctx context.Context, paymentID, billingRecordID int64, refund *TopupRefund) (bool, error)
}

type TopupRefundAdminRepo interface {
	ReserveTopupRefund(ctx context.Context, request *TopupRefundRequest) (*TopupRefundRequest, error)
	FailTopupRefund(ctx context.Context, requestID, failureCode string) (*TopupRefundRequest, error)
}

// ErrStripeCustomerMissing is returned by a payment adapter only when Stripe
// explicitly reports resource_missing for the customer request parameter.
var ErrStripeCustomerMissing = errors.New("Stripe customer is missing")

// ErrStripeCustomerCreateInProgress reports Stripe's transient conflict when
// another request is still executing under the same idempotency key.
var ErrStripeCustomerCreateInProgress = errors.New("Stripe customer creation is in progress")

// TopupInvoiceGateway retrieves the post-purchase Stripe Invoice generated by
// a payment-mode Checkout Session.
type TopupInvoiceGateway interface {
	GetTopupInvoice(ctx context.Context, invoiceID string) (*TopupInvoice, error)
}

type TopupInvoice struct {
	Invoice
	Metadata map[string]string
}

// TopupCheckoutStatus is the minimal Stripe state needed to reconcile a
// completed Checkout Session when webhook delivery is delayed or unavailable.
type TopupCheckoutStatus struct {
	SessionID       string
	CustomerID      string
	InvoiceID       string
	Status          string
	PaymentStatus   string
	Mode            string
	Currency        string
	AmountTotal     int64
	PaymentIntentID string
	Metadata        map[string]string
}

// ErrTopupVerificationFailed marks provider evidence that does not match the
// locally persisted payment. Callers must not credit the wallet for this case.
var ErrTopupVerificationFailed = errors.New("topup provider verification failed")

// ErrTopupRefundNotFound means the signed Stripe refund does not belong to a
// Platform top-up. Webhook callers acknowledge it without retrying forever.
var ErrTopupRefundNotFound = errors.New("topup refund not found")
var ErrTopupRefundRejected = errors.New("Stripe rejected topup refund")

// TopupCheckoutInput carries the top-up request to the payment gateway.
type TopupCheckoutInput struct {
	PaymentID      int64
	WorkspaceID    int64
	CustomerID     string
	AmountUsdCents int64
	BillingEmail   string
	TaxID          string
	PONumber       string
	UIMode         string // "hosted" (default) or "custom" (Payment Element)
}

// TopupCheckoutResult keeps the local payment identity separate from Stripe's
// provider session identity. Callers should persist and poll by PaymentID.
type TopupCheckoutResult struct {
	PaymentID       int64
	CheckoutURL     string
	ClientSecret    string
	StripeSessionID string
	ExpiresAt       time.Time
}

// NewBillingUsecase constructs the billing usecase. topups / portal may be nil.
func NewBillingUsecase(repo BillingRepo, ws *WorkspaceUsecase, topups TopupGateway, portal PortalGateway, logger log.Logger) *BillingUsecase {
	return &BillingUsecase{repo: repo, ws: ws, topups: topups, portal: portal, log: log.NewHelper(logger)}
}

// Balance returns wallet + estimated days left (§5.1).
func (uc *BillingUsecase) Balance(ctx context.Context, userID, workspaceID int64) (*Wallet, *int, error) {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return nil, nil, err
	}
	w, err := uc.repo.GetWallet(ctx, workspaceID)
	if err != nil {
		return nil, nil, err
	}
	if w == nil {
		return nil, nil, apierr.New(apierr.ResourceNotFound, "wallet not found")
	}
	if err := populateWalletCreditProjection(w); err != nil {
		return nil, nil, err
	}
	var daysLeft *int
	avg, err := uc.repo.AvgDailySpendUsdCents(ctx, workspaceID, 7)
	if err == nil && avg > 0 {
		d := estimatedDaysFromAvailableUSD(w.AvailableUSD, avg)
		daysLeft = &d
	}
	return w, daysLeft, nil
}

// GetCreditLimit returns the trusted, read-only soft-credit projection for an
// enterprise workspace.
func (uc *BillingUsecase) GetCreditLimit(ctx context.Context, workspaceID int64) (*Wallet, error) {
	enterprise, err := uc.ws.IsEnterprise(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if !enterprise {
		return nil, apierr.New(apierr.ValidationFailed, "credit limit is only available for enterprise workspaces")
	}
	w, err := uc.repo.GetWallet(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "wallet not found")
	}
	if err := populateWalletCreditProjection(w); err != nil {
		return nil, err
	}
	return w, nil
}

// SetCreditLimit changes an enterprise workspace's soft credit limit. It does
// not reserve in-flight usage, so already-admitted requests may settle beyond
// the configured limit.
func (uc *BillingUsecase) SetCreditLimit(ctx context.Context, workspaceID int64, exact, reason string) (*CreditLimitChange, error) {
	limit, err := money.ParseDecimal(exact)
	if err != nil || limit.Sign() < 0 || !limit.FitsNumeric(38, 18) {
		return nil, apierr.New(apierr.ValidationFailed, "credit_limit_usd must be a non-negative numeric(38,18)")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, apierr.New(apierr.ValidationFailed, "reason is required")
	}
	if len(reason) > 500 {
		return nil, apierr.New(apierr.ValidationFailed, "reason is too long")
	}
	enterprise, err := uc.ws.IsEnterprise(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if !enterprise {
		return nil, apierr.New(apierr.ValidationFailed, "credit limit is only available for enterprise workspaces")
	}
	repo, ok := uc.repo.(CreditLimitRepo)
	if !ok {
		return nil, apierr.New(apierr.InternalError, "credit limit repository unavailable")
	}
	change, err := repo.SetCreditLimit(ctx, workspaceID, limit.String(), reason)
	if err != nil {
		return nil, err
	}
	if change == nil || change.Wallet == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "wallet not found")
	}
	if err := populateWalletCreditProjection(change.Wallet); err != nil {
		return nil, err
	}
	change.AfterUSD = change.Wallet.CreditLimitUSD
	return change, nil
}

// AdjustBalance applies a signed exact-USD correction through the trusted
// administration repository. Authorization is enforced by tclaw-admin and
// the Platform internal-token boundary.
func (uc *BillingUsecase) AdjustBalance(ctx context.Context, workspaceID int64, deltaRaw, reason string) (*BalanceChange, error) {
	delta, err := money.ParseDecimal(deltaRaw)
	if err != nil || delta.Sign() == 0 || !delta.FitsNumeric(38, 18) {
		return nil, apierr.New(apierr.ValidationFailed, "delta_usd must be a non-zero numeric(38,18)")
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > 500 {
		return nil, apierr.New(apierr.ValidationFailed, "reason is too long")
	}
	repo, ok := uc.repo.(BalanceAdminRepo)
	if !ok {
		return nil, apierr.New(apierr.InternalError, "wallet balance repository unavailable")
	}
	change, err := repo.AdjustBalance(ctx, workspaceID, delta.String(), reason)
	if err != nil {
		return nil, err
	}
	if change == nil || change.Wallet == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "wallet not found")
	}
	if err := populateWalletCreditProjection(change.Wallet); err != nil {
		return nil, err
	}
	change.AfterUSD = change.Wallet.BalanceUSD
	return change, nil
}

// CreateAdminTopupRefund reserves spendable wallet balance before asking
// Stripe to refund the PaymentIntent. A repeated request ID always reuses the
// same local reservation and Stripe idempotency key.
func (uc *BillingUsecase) CreateAdminTopupRefund(ctx context.Context, workspaceID, paymentID int64, amountUsdCents int64, requestID, reason string) (*TopupRefundRequest, error) {
	requestID, reason = strings.TrimSpace(requestID), strings.TrimSpace(reason)
	if len(requestID) < 16 || len(requestID) > 64 || strings.IndexFunc(requestID, func(r rune) bool {
		return !(r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z')
	}) >= 0 {
		return nil, apierr.New(apierr.ValidationFailed, "request_id must be 16-64 URL-safe characters")
	}
	if amountUsdCents <= 0 {
		return nil, apierr.New(apierr.ValidationFailed, "amount_usd_cents must be positive")
	}
	if reason == "" || len(reason) > 500 {
		return nil, apierr.New(apierr.ValidationFailed, "reason is required and must not exceed 500 characters")
	}
	sess, err := uc.repo.GetTopupSession(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	if sess == nil || sess.WorkspaceID != workspaceID {
		return nil, apierr.New(apierr.ResourceNotFound, "topup session not found")
	}
	if sess.Status != "posted" || strings.TrimSpace(sess.StripeSessionID) == "" {
		return nil, apierr.New(apierr.ValidationFailed, "topup session is not refundable")
	}
	if uc.topups == nil {
		return nil, apierr.New(apierr.StripeCheckoutFailed, "payment gateway not configured")
	}
	remote, err := uc.topups.GetTopupCheckout(ctx, sess.StripeSessionID)
	if err != nil {
		return nil, apierr.New(apierr.StripeCheckoutFailed, "load checkout failed").WithCause(err)
	}
	if err := uc.verifyTopupCheckoutEvidence(ctx, sess, remote); err != nil || strings.TrimSpace(remote.PaymentIntentID) == "" {
		return nil, apierr.New(apierr.ValidationFailed, "topup Stripe evidence is not refundable")
	}
	repo, ok := uc.repo.(TopupRefundAdminRepo)
	if !ok {
		return nil, apierr.New(apierr.InternalError, "topup refund repository unavailable")
	}
	request, err := repo.ReserveTopupRefund(ctx, &TopupRefundRequest{RequestID: requestID, WorkspaceID: workspaceID, PaymentID: paymentID, AmountUsdCents: amountUsdCents, Reason: reason})
	if err != nil {
		return nil, err
	}
	if request.Status == "succeeded" || request.Status == "failed" || request.Status == "canceled" {
		return request, nil
	}
	if request.Existing {
		lookup, ok := uc.topups.(TopupRefundLookupGateway)
		if !ok {
			return nil, apierr.New(apierr.InternalError, "Stripe refund lookup unavailable")
		}
		existing, err := lookup.FindTopupRefundByRequest(ctx, remote.PaymentIntentID, requestID)
		if err != nil {
			return nil, apierr.New(apierr.StripeCheckoutFailed, "lookup existing refund failed").WithCause(err)
		}
		if existing != nil {
			existing.SessionID, existing.RequestID = sess.StripeSessionID, requestID
			refundRepo, ok := uc.repo.(TopupRefundRepo)
			if !ok {
				return nil, apierr.New(apierr.InternalError, "topup refund reconciliation unavailable")
			}
			if _, err := refundRepo.ApplyTopupRefund(ctx, paymentID, newID(), existing); err != nil {
				return nil, err
			}
			request.StripeRefundID, request.Status = existing.RefundID, strings.ToLower(existing.Status)
			return request, nil
		}
	}
	gateway, ok := uc.topups.(TopupRefundCreateGateway)
	if !ok {
		return nil, apierr.New(apierr.InternalError, "Stripe refund gateway unavailable")
	}
	refund, err := gateway.CreateTopupRefund(ctx, remote.PaymentIntentID, amountUsdCents, requestID)
	if err != nil {
		if errors.Is(err, ErrTopupRefundRejected) {
			_, _ = repo.FailTopupRefund(ctx, requestID, "stripe_rejected")
		}
		return nil, apierr.New(apierr.StripeCheckoutFailed, "create refund failed").WithCause(err)
	}
	refund.SessionID = sess.StripeSessionID
	refund.RequestID = requestID
	refundRepo, ok := uc.repo.(TopupRefundRepo)
	if !ok {
		return nil, apierr.New(apierr.InternalError, "topup refund reconciliation unavailable")
	}
	if _, err := refundRepo.ApplyTopupRefund(ctx, paymentID, newID(), refund); err != nil {
		return nil, err
	}
	request.StripeRefundID, request.Status = refund.RefundID, strings.ToLower(refund.Status)
	return request, nil
}

func populateWalletCreditProjection(w *Wallet) error {
	balanceText := w.BalanceUSD
	if strings.TrimSpace(balanceText) == "" {
		balanceText = money.DecimalFromCoefficient(w.BalanceUsdCents, 2).String()
	}
	balance, err := money.ParseDecimal(balanceText)
	if err != nil {
		return apierr.New(apierr.InternalError, "invalid wallet balance").WithCause(err)
	}
	limitText := w.CreditLimitUSD
	if strings.TrimSpace(limitText) == "" {
		limitText = "0"
	}
	limit, err := money.ParseDecimal(limitText)
	if err != nil {
		return apierr.New(apierr.InternalError, "invalid wallet credit limit").WithCause(err)
	}
	available, err := money.DecimalFromRat(new(big.Rat).Add(balance.Rat(), limit.Rat()))
	if err != nil {
		return apierr.New(apierr.InternalError, "invalid wallet available credit").WithCause(err)
	}
	used := money.ZeroDecimal()
	if balance.Sign() < 0 {
		used, err = money.DecimalFromRat(new(big.Rat).Neg(balance.Rat()))
		if err != nil {
			return apierr.New(apierr.InternalError, "invalid wallet used credit").WithCause(err)
		}
	}
	w.CreditLimitUSD = limit.String()
	w.CreditUsedUSD = used.String()
	w.AvailableUSD = available.String()
	return nil
}

func estimatedDaysFromAvailableUSD(availableUSD string, avgDailySpendUsdCents int64) int {
	if avgDailySpendUsdCents <= 0 {
		return 0
	}
	available, err := money.ParseDecimal(availableUSD)
	if err != nil || available.Sign() <= 0 {
		return 0
	}
	days := new(big.Rat).Quo(
		new(big.Rat).Mul(available.Rat(), big.NewRat(100, 1)),
		big.NewRat(avgDailySpendUsdCents, 1),
	)
	wholeDays := new(big.Int).Quo(days.Num(), days.Denom())
	if !wholeDays.IsInt64() {
		return int(^uint(0) >> 1)
	}
	value := wholeDays.Int64()
	maxInt := int64(^uint(0) >> 1)
	if value > maxInt {
		return int(maxInt)
	}
	return int(value)
}

// GetSubscription returns the workspace subscription, or nil if paygo-only (§5.2).
func (uc *BillingUsecase) GetSubscription(ctx context.Context, userID, workspaceID int64) (*Subscription, error) {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	return uc.repo.GetSubscription(ctx, workspaceID)
}

// GetPaymentMethod returns payment/billing info (§5.3).
func (uc *BillingUsecase) GetPaymentMethod(ctx context.Context, userID, workspaceID int64) (*PaymentMethod, error) {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	return uc.repo.GetPaymentMethod(ctx, workspaceID)
}

// ListRecords returns billing transactions (§5.4).
func (uc *BillingUsecase) ListRecords(ctx context.Context, userID, workspaceID int64, typ string, from, to *time.Time, offset, limit int) ([]*BillingRecord, int64, error) {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return nil, 0, err
	}
	return uc.repo.ListRecords(ctx, workspaceID, typ, from, to, offset, limit)
}

// TopupCheckout starts a Stripe checkout for a balance top-up (§5.5).
func (uc *BillingUsecase) TopupCheckout(ctx context.Context, userID int64, in TopupCheckoutInput) (*TopupCheckoutResult, error) {
	if err := uc.ws.RequireTopupAdmin(ctx, userID, in.WorkspaceID); err != nil {
		return nil, err
	}
	if in.AmountUsdCents < 1000 || in.AmountUsdCents > 5000000 {
		return nil, apierr.New(apierr.ValidationFailed, "amount out of range").
			WithDetails(map[string]any{"min": 10})
	}
	// Rate limit: at most 3 pending sessions per workspace in 5 minutes.
	pending, err := uc.repo.CountPendingTopups(ctx, in.WorkspaceID, time.Now().Add(-5*time.Minute))
	if err != nil {
		return nil, err
	}
	if pending >= 3 {
		return nil, apierr.New(apierr.RateLimited, "too many pending checkouts")
	}
	if uc.topups == nil {
		return nil, apierr.New(apierr.StripeCheckoutFailed, "payment gateway not configured")
	}
	if paymentMethod, err := uc.repo.GetPaymentMethod(ctx, in.WorkspaceID); err != nil {
		return nil, err
	} else if paymentMethod != nil {
		in.CustomerID = strings.TrimSpace(paymentMethod.StripeCustomerID)
	}
	paymentID := newID()
	createdAt := time.Now()
	if err := uc.repo.CreateTopupSession(ctx, &TopupSession{
		ID:             paymentID,
		WorkspaceID:    in.WorkspaceID,
		AmountUsdCents: in.AmountUsdCents,
		BillingEmail:   in.BillingEmail,
		TaxID:          in.TaxID,
		PONumber:       in.PONumber,
		Status:         "creating",
		CreatedAt:      createdAt,
	}); err != nil {
		return nil, err
	}
	in.PaymentID = paymentID
	url, clientSecret, sessionID, expiresAt, err := uc.topups.CreateTopupCheckout(ctx, in)
	if err != nil && in.CustomerID != "" && errors.Is(err, ErrStripeCustomerMissing) {
		if recovered, recoverErr := uc.recoverMissingStripeCustomer(ctx, userID, in); recoverErr == nil {
			in = recovered
			url, clientSecret, sessionID, expiresAt, err = uc.topups.CreateTopupCheckout(ctx, in)
		} else {
			err = recoverErr
		}
	}
	if err != nil {
		_, _ = uc.repo.MarkTopupStatus(ctx, paymentID, []string{"creating"}, "failed")
		return nil, apierr.New(apierr.StripeCheckoutFailed, "create checkout failed").WithCause(err)
	}
	if err := uc.repo.AttachTopupSession(ctx, paymentID, sessionID, expiresAt); err != nil {
		_ = uc.topups.CancelTopupCheckout(ctx, sessionID)
		_, _ = uc.repo.MarkTopupStatus(ctx, paymentID, []string{"creating"}, "failed")
		return nil, err
	}
	return &TopupCheckoutResult{
		PaymentID: paymentID, CheckoutURL: url, ClientSecret: clientSecret,
		StripeSessionID: sessionID, ExpiresAt: expiresAt,
	}, nil
}

func (uc *BillingUsecase) recoverMissingStripeCustomer(ctx context.Context, userID int64, in TopupCheckoutInput) (TopupCheckoutInput, error) {
	customers, customerOK := uc.topups.(CustomerGateway)
	bindings, bindingOK := uc.repo.(StripeCustomerRecoveryRepo)
	if !customerOK || !bindingOK {
		return in, fmt.Errorf("recover missing Stripe customer: recovery adapter unavailable")
	}
	workspace, err := uc.ws.Get(ctx, userID, in.WorkspaceID)
	if err != nil {
		return in, fmt.Errorf("recover missing Stripe customer: load workspace: %w", err)
	}
	createInput := CreateCustomerInput{
		WorkspaceID:    in.WorkspaceID,
		IdempotencyKey: stripeCustomerRecoveryIdempotencyKey(in.WorkspaceID, in.CustomerID),
		// The recovery operation key is shared by concurrent Topups. Keep every
		// Stripe parameter stable as well; the profile backfill worker will
		// restore the current label/locale after the binding is replaced.
		Email:         "",
		WorkspaceName: "",
		Kind:          workspace.Type,
	}
	replacementID, err := customers.CreateCustomer(ctx, createInput)
	for attempt, delay := 0, 25*time.Millisecond; errors.Is(err, ErrStripeCustomerCreateInProgress) && attempt < 6; attempt++ {
		current, changed, loadErr := uc.currentStripeCustomerReplacement(ctx, in.WorkspaceID, in.CustomerID)
		if loadErr != nil {
			return in, fmt.Errorf("recover missing Stripe customer: reload concurrent binding: %w", loadErr)
		}
		if changed {
			replacementID, err = current, nil
			break
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return in, ctx.Err()
		case <-timer.C:
		}
		replacementID, err = customers.CreateCustomer(ctx, createInput)
		if delay < 400*time.Millisecond {
			delay *= 2
		}
	}
	if err != nil {
		current, changed, loadErr := uc.currentStripeCustomerReplacement(ctx, in.WorkspaceID, in.CustomerID)
		if loadErr != nil {
			return in, fmt.Errorf("recover missing Stripe customer: reload failed creation: %w", loadErr)
		}
		if !changed {
			return in, fmt.Errorf("recover missing Stripe customer: create replacement: %w", err)
		}
		replacementID = current
	}
	replacementID = strings.TrimSpace(replacementID)
	if replacementID == "" {
		return in, fmt.Errorf("recover missing Stripe customer: empty replacement id")
	}
	replaced, err := bindings.ReplacePaymentMethodCustomer(ctx, in.WorkspaceID, in.CustomerID, replacementID)
	if err != nil {
		return in, fmt.Errorf("recover missing Stripe customer: persist replacement: %w", err)
	}
	if !replaced {
		current, loadErr := uc.repo.GetPaymentMethod(ctx, in.WorkspaceID)
		if loadErr != nil {
			return in, fmt.Errorf("recover missing Stripe customer: reload binding: %w", loadErr)
		}
		if current == nil || strings.TrimSpace(current.StripeCustomerID) == "" || current.StripeCustomerID == in.CustomerID {
			return in, fmt.Errorf("recover missing Stripe customer: binding changed unexpectedly")
		}
		replacementID = strings.TrimSpace(current.StripeCustomerID)
	}
	uc.log.Infow("msg", "stripe_customer_binding_recovered", "workspace_id", in.WorkspaceID)
	in.CustomerID = replacementID
	return in, nil
}

func (uc *BillingUsecase) currentStripeCustomerReplacement(ctx context.Context, workspaceID int64, missingCustomerID string) (string, bool, error) {
	current, err := uc.repo.GetPaymentMethod(ctx, workspaceID)
	if err != nil {
		return "", false, err
	}
	if current == nil {
		return "", false, nil
	}
	customerID := strings.TrimSpace(current.StripeCustomerID)
	return customerID, customerID != "" && customerID != strings.TrimSpace(missingCustomerID), nil
}

func stripeCustomerRecoveryIdempotencyKey(workspaceID int64, missingCustomerID string) string {
	digest := sha256.Sum256([]byte(strings.TrimSpace(missingCustomerID)))
	return fmt.Sprintf("platform-customer-recovery-%s-%x", idcodec.Encode(idcodec.PrefixWorkspace, workspaceID), digest[:8])
}

// TopupConfirm returns the current status of a checkout session (§5.6).
func (uc *BillingUsecase) TopupConfirm(ctx context.Context, userID, workspaceID int64, paymentRef string) (*TopupSession, int64, error) {
	sess, err := uc.resolveTopup(ctx, paymentRef)
	if err != nil {
		return nil, 0, err
	}
	if sess == nil {
		return nil, 0, apierr.New(apierr.ResourceNotFound, "session not found")
	}
	if sess.WorkspaceID != workspaceID {
		return nil, 0, apierr.New(apierr.ResourceNotFound, "session not found")
	}
	if err := uc.ws.RequireTopupAdmin(ctx, userID, sess.WorkspaceID); err != nil {
		return nil, 0, err
	}
	if sess.Status == "pending" && uc.topups != nil && sess.StripeSessionID != "" {
		remote, remoteErr := uc.topups.GetTopupCheckout(ctx, sess.StripeSessionID)
		switch {
		case remoteErr != nil:
			uc.log.Warnw("msg", "reconcile topup checkout failed", "payment_id", sess.ID, "session", sess.StripeSessionID, "err", remoteErr)
		case remote != nil && remote.Status == "complete" && remote.PaymentStatus == "paid":
			if verifyErr := uc.verifyTopupCheckoutEvidence(ctx, sess, remote); verifyErr != nil {
				return nil, 0, verifyErr
			}
			uc.attachTopupInvoiceRef(ctx, sess.ID, remote.InvoiceID)
			if _, postErr := uc.repo.PostTopup(ctx, sess.ID, newID()); postErr != nil {
				return nil, 0, postErr
			}
			sess, err = uc.repo.GetTopupSession(ctx, sess.ID)
			if err != nil {
				return nil, 0, err
			}
			uc.syncTopupInvoice(ctx, sess, remote.InvoiceID)
		case remote != nil && remote.Status == "expired":
			_, err = uc.repo.MarkTopupStatus(ctx, sess.ID, []string{"pending"}, "canceled")
			if err == nil {
				sess, err = uc.repo.GetTopupSession(ctx, sess.ID)
			}
			if err != nil {
				return nil, 0, err
			}
		}
	}
	var balanceAfter int64
	if w, werr := uc.repo.GetWallet(ctx, sess.WorkspaceID); werr == nil && w != nil {
		balanceAfter = w.BalanceUsdCents
	}
	return sess, balanceAfter, nil
}

// TopupCancel expires the remote Checkout Session before moving the local
// payment to canceled. Paid sessions are posted instead of canceled.
func (uc *BillingUsecase) TopupCancel(ctx context.Context, userID, workspaceID int64, paymentRef string) (*TopupSession, error) {
	sess, err := uc.resolveTopup(ctx, paymentRef)
	if err != nil || sess == nil {
		if err != nil {
			return nil, err
		}
		return nil, apierr.New(apierr.ResourceNotFound, "payment not found")
	}
	if sess.WorkspaceID != workspaceID {
		return nil, apierr.New(apierr.ResourceNotFound, "payment not found")
	}
	if err := uc.ws.RequireTopupAdmin(ctx, userID, sess.WorkspaceID); err != nil {
		return nil, err
	}
	if sess.Status != "creating" && sess.Status != "pending" {
		return sess, nil
	}
	if sess.Status == "pending" && sess.StripeSessionID != "" && uc.topups != nil {
		remote, getErr := uc.topups.GetTopupCheckout(ctx, sess.StripeSessionID)
		if getErr == nil && remote != nil && remote.Status == "complete" && remote.PaymentStatus == "paid" {
			if verifyErr := uc.verifyTopupCheckoutEvidence(ctx, sess, remote); verifyErr != nil {
				return nil, verifyErr
			}
			uc.attachTopupInvoiceRef(ctx, sess.ID, remote.InvoiceID)
			if _, err := uc.repo.PostTopup(ctx, sess.ID, newID()); err != nil {
				return nil, err
			}
			return uc.repo.GetTopupSession(ctx, sess.ID)
		}
		if err := uc.topups.CancelTopupCheckout(ctx, sess.StripeSessionID); err != nil {
			return nil, err
		}
	}
	if _, err := uc.repo.MarkTopupStatus(ctx, sess.ID, []string{"creating", "pending"}, "canceled"); err != nil {
		return nil, err
	}
	return uc.repo.GetTopupSession(ctx, sess.ID)
}

// PostTopup credits the wallet for a completed Stripe checkout session. The
// webhook prefers local payment_id metadata and falls back to Stripe ID for
// legacy sessions. Idempotent.
func (uc *BillingUsecase) PostTopup(ctx context.Context, paymentRef string) error {
	sess, err := uc.resolveTopup(ctx, paymentRef)
	if err != nil {
		return err
	}
	if sess == nil {
		return apierr.New(apierr.ResourceNotFound, "payment not found")
	}
	_, err = uc.repo.PostTopup(ctx, sess.ID, newID())
	return err
}

// VerifyAndPostTopup re-fetches the Checkout Session from Stripe and verifies
// its state, amount and ownership against the locally persisted payment before
// performing the idempotent wallet credit. Webhook payload fields are never
// treated as settlement evidence.
func (uc *BillingUsecase) VerifyAndPostTopup(ctx context.Context, stripeSessionID string) error {
	stripeSessionID = strings.TrimSpace(stripeSessionID)
	if stripeSessionID == "" || uc.topups == nil {
		return fmt.Errorf("%w: checkout session unavailable", ErrTopupVerificationFailed)
	}
	remote, err := uc.topups.GetTopupCheckout(ctx, stripeSessionID)
	if err != nil {
		return fmt.Errorf("fetch Stripe checkout session: %w", err)
	}
	if remote == nil || remote.SessionID != stripeSessionID || remote.Status != "complete" || remote.PaymentStatus != "paid" || remote.Mode != "payment" || !strings.EqualFold(remote.Currency, "usd") {
		return fmt.Errorf("%w: checkout session state mismatch", ErrTopupVerificationFailed)
	}
	if remote.Metadata["kind"] != "topup" {
		return fmt.Errorf("%w: checkout kind mismatch", ErrTopupVerificationFailed)
	}
	paymentRef := remote.Metadata["payment_id"]
	sess, err := uc.resolveTopup(ctx, paymentRef)
	if err != nil {
		return fmt.Errorf("%w: invalid payment reference", ErrTopupVerificationFailed)
	}
	if sess == nil {
		return fmt.Errorf("%w: payment not found", ErrTopupVerificationFailed)
	}
	if err := uc.verifyTopupCheckoutEvidence(ctx, sess, remote); err != nil {
		return err
	}
	uc.attachTopupInvoiceRef(ctx, sess.ID, remote.InvoiceID)
	_, err = uc.repo.PostTopup(ctx, sess.ID, newID())
	if err == nil {
		uc.syncTopupInvoice(ctx, sess, remote.InvoiceID)
	}
	return err
}

// ReconcileTopupRefund retrieves current Stripe refund state, verifies the
// original Checkout Session through the normal posting path, then applies the
// provider state exactly once.
func (uc *BillingUsecase) ReconcileTopupRefund(ctx context.Context, refundID string) error {
	refunds, ok := uc.topups.(TopupRefundGateway)
	if !ok || refunds == nil {
		return fmt.Errorf("Stripe refund gateway unavailable")
	}
	repo, ok := uc.repo.(TopupRefundRepo)
	if !ok || repo == nil {
		return fmt.Errorf("topup refund repository unavailable")
	}
	refundID = strings.TrimSpace(refundID)
	if refundID == "" {
		return fmt.Errorf("%w: empty refund id", ErrTopupVerificationFailed)
	}
	refund, err := refunds.GetTopupRefund(ctx, refundID)
	if err != nil {
		return fmt.Errorf("fetch Stripe refund: %w", err)
	}
	if refund == nil {
		return ErrTopupRefundNotFound
	}
	if !strings.EqualFold(refund.Status, "succeeded") && strings.TrimSpace(refund.RequestID) == "" {
		return nil
	}
	if refund.RefundID != refundID || strings.TrimSpace(refund.ChargeID) == "" || strings.TrimSpace(refund.PaymentIntentID) == "" || strings.TrimSpace(refund.SessionID) == "" || refund.AmountUsdCents <= 0 || !strings.EqualFold(refund.Currency, "usd") {
		return fmt.Errorf("%w: refund evidence mismatch", ErrTopupVerificationFailed)
	}
	sess, err := uc.repo.GetTopupSessionByStripeID(ctx, refund.SessionID)
	if err != nil {
		return err
	}
	if sess == nil {
		return ErrTopupRefundNotFound
	}
	if refund.AmountUsdCents > sess.AmountUsdCents {
		return fmt.Errorf("%w: refund exceeds topup", ErrTopupVerificationFailed)
	}
	if strings.EqualFold(refund.Status, "succeeded") && sess.Status != "posted" {
		if err := uc.VerifyAndPostTopup(ctx, refund.SessionID); err != nil {
			return err
		}
	}
	_, err = repo.ApplyTopupRefund(ctx, sess.ID, newID(), refund)
	return err
}

// ReconcileTopupChargeRefund expands charge.refunded into individual Refund
// IDs and reuses the canonical per-refund reconciliation path.
func (uc *BillingUsecase) ReconcileTopupChargeRefund(ctx context.Context, chargeID string) error {
	charges, ok := uc.topups.(TopupChargeRefundGateway)
	if !ok || charges == nil {
		return fmt.Errorf("Stripe charge refund gateway unavailable")
	}
	chargeID = strings.TrimSpace(chargeID)
	if chargeID == "" {
		return fmt.Errorf("%w: empty charge id", ErrTopupVerificationFailed)
	}
	refundIDs, err := charges.ListTopupRefundIDsByCharge(ctx, chargeID)
	if err != nil {
		return fmt.Errorf("list Stripe charge refunds: %w", err)
	}
	if len(refundIDs) == 0 {
		return ErrTopupRefundNotFound
	}
	found := false
	for _, refundID := range refundIDs {
		err := uc.ReconcileTopupRefund(ctx, refundID)
		if errors.Is(err, ErrTopupRefundNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		found = true
	}
	if !found {
		return ErrTopupRefundNotFound
	}
	return nil
}

func (uc *BillingUsecase) verifyTopupCheckoutEvidence(ctx context.Context, sess *TopupSession, remote *TopupCheckoutStatus) error {
	if sess == nil || remote == nil || remote.SessionID != sess.StripeSessionID || remote.Status != "complete" || remote.PaymentStatus != "paid" || remote.Mode != "payment" || !strings.EqualFold(remote.Currency, "usd") || remote.Metadata["kind"] != "topup" {
		return fmt.Errorf("%w: checkout session state mismatch", ErrTopupVerificationFailed)
	}
	expectedPaymentRef := idcodec.Encode(idcodec.PrefixTopup, sess.ID)
	expectedWorkspaceRef := idcodec.Encode(idcodec.PrefixWorkspace, sess.WorkspaceID)
	metadataAmount, amountErr := strconv.ParseInt(remote.Metadata["amount_usd_cents"], 10, 64)
	if amountErr != nil || remote.Metadata["payment_id"] != expectedPaymentRef || remote.Metadata["workspace_id"] != expectedWorkspaceRef || (sess.Status != "pending" && sess.Status != "posted") || metadataAmount != sess.AmountUsdCents || remote.AmountTotal != sess.AmountUsdCents {
		return fmt.Errorf("%w: checkout payment details mismatch", ErrTopupVerificationFailed)
	}
	paymentMethod, err := uc.repo.GetPaymentMethod(ctx, sess.WorkspaceID)
	if err != nil {
		return err
	}
	if paymentMethod != nil && strings.TrimSpace(paymentMethod.StripeCustomerID) != "" && remote.CustomerID != paymentMethod.StripeCustomerID {
		return fmt.Errorf("%w: checkout customer mismatch", ErrTopupVerificationFailed)
	}
	return nil
}

func (uc *BillingUsecase) attachTopupInvoiceRef(ctx context.Context, paymentID int64, invoiceID string) {
	invoiceID = strings.TrimSpace(invoiceID)
	repo, ok := uc.repo.(TopupInvoiceRepo)
	if !ok || invoiceID == "" {
		return
	}
	if err := repo.AttachTopupInvoice(ctx, paymentID, invoiceID); err != nil {
		uc.log.Warnw("msg", "attach topup invoice reference failed", "payment_id", paymentID, "invoice_id", invoiceID, "err", err)
	}
}

func (uc *BillingUsecase) syncTopupInvoice(ctx context.Context, sess *TopupSession, invoiceID string) {
	gateway, gatewayOK := uc.topups.(TopupInvoiceGateway)
	repo, repoOK := uc.repo.(TopupInvoiceRepo)
	invoiceID = strings.TrimSpace(invoiceID)
	if !gatewayOK || !repoOK || sess == nil || invoiceID == "" {
		return
	}
	remote, err := gateway.GetTopupInvoice(ctx, invoiceID)
	if err != nil || remote == nil {
		uc.log.Warnw("msg", "fetch topup invoice failed", "payment_id", sess.ID, "invoice_id", invoiceID, "err", err)
		return
	}
	expectedWorkspace := idcodec.Encode(idcodec.PrefixWorkspace, sess.WorkspaceID)
	expectedPayment := idcodec.Encode(idcodec.PrefixTopup, sess.ID)
	if remote.StripeInvoiceID != invoiceID || remote.Metadata["kind"] != "topup" || remote.Metadata["workspace_id"] != expectedWorkspace || remote.Metadata["payment_id"] != expectedPayment || remote.AmountUsdCents != sess.AmountUsdCents {
		uc.log.Warnw("msg", "topup invoice evidence mismatch", "payment_id", sess.ID, "invoice_id", invoiceID)
		return
	}
	remote.ID = newID()
	remote.WorkspaceID = sess.WorkspaceID
	if err := repo.UpsertTopupInvoice(ctx, sess.ID, &remote.Invoice); err != nil {
		uc.log.Warnw("msg", "mirror topup invoice failed", "payment_id", sess.ID, "invoice_id", invoiceID, "err", err)
	}
}

// CancelTopupFromProvider converges checkout.session.expired onto the same
// local terminal state without requiring user authentication.
func (uc *BillingUsecase) CancelTopupFromProvider(ctx context.Context, paymentRef string) error {
	sess, err := uc.resolveTopup(ctx, paymentRef)
	if err != nil {
		return err
	}
	if sess == nil {
		return apierr.New(apierr.ResourceNotFound, "payment not found")
	}
	_, err = uc.repo.MarkTopupStatus(ctx, sess.ID, []string{"creating", "pending"}, "canceled")
	return err
}

func (uc *BillingUsecase) resolveTopup(ctx context.Context, paymentRef string) (*TopupSession, error) {
	if strings.HasPrefix(paymentRef, "ts_") {
		id, err := idcodec.Decode(idcodec.PrefixTopup, paymentRef)
		if err != nil {
			return nil, apierr.New(apierr.ValidationFailed, "invalid payment_id")
		}
		return uc.repo.GetTopupSession(ctx, id)
	}
	return uc.repo.GetTopupSessionByStripeID(ctx, paymentRef)
}

type SetBalanceAlertInput struct {
	AlertUsdCents                int64
	NotificationIntervalHours    *int
	SetNotificationIntervalHours bool
	NotificationMaxCount         *int
	SetNotificationMaxCount      bool
}

// SetBalanceAlert updates the wallet threshold and optional notification cadence (§5.7).
func (uc *BillingUsecase) SetBalanceAlert(ctx context.Context, userID, workspaceID int64, in SetBalanceAlertInput) (*Wallet, error) {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	if in.AlertUsdCents < 0 || in.AlertUsdCents > 100_000_00 {
		return nil, apierr.New(apierr.ValidationFailed, "balance_alert_usd must be between 0 and 100000")
	}
	fields := map[string]any{"balance_alert_usd_cents": in.AlertUsdCents}
	if in.SetNotificationIntervalHours {
		if in.NotificationIntervalHours != nil &&
			(*in.NotificationIntervalHours < 1 || *in.NotificationIntervalHours > 168) {
			return nil, apierr.New(apierr.ValidationFailed, "balance_alert_notification_interval_hours must be between 1 and 168")
		}
		fields["balance_alert_notification_interval_hours"] = in.NotificationIntervalHours
	}
	if in.SetNotificationMaxCount {
		if in.NotificationMaxCount != nil &&
			(*in.NotificationMaxCount < 1 || *in.NotificationMaxCount > 30) {
			return nil, apierr.New(apierr.ValidationFailed, "balance_alert_notification_max_count must be between 1 and 30")
		}
		fields["balance_alert_notification_max_count"] = in.NotificationMaxCount
	}
	w, err := uc.repo.UpdateWalletContact(ctx, workspaceID, fields)
	if err != nil || w == nil {
		return w, err
	}
	if err := populateWalletCreditProjection(w); err != nil {
		return nil, err
	}
	return w, nil
}

// UpdateContactInput is the billing/contact/update request (§5.8).
type UpdateContactInput struct {
	BillingEmail *string
	TaxID        *string
}

// UpdateContact writes billing_email / tax_id on the wallet (§5.8).
func (uc *BillingUsecase) UpdateContact(ctx context.Context, userID, workspaceID int64, in UpdateContactInput) (*Wallet, error) {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	fields := map[string]any{}
	if in.BillingEmail != nil {
		email := strings.TrimSpace(*in.BillingEmail)
		if email == "" || !emailRe.MatchString(email) {
			return nil, apierr.New(apierr.ValidationFailed, "invalid billing_email")
		}
		fields["billing_email"] = email
	}
	if in.TaxID != nil {
		fields["tax_id"] = strings.TrimSpace(*in.TaxID)
	}
	if len(fields) == 0 {
		return uc.repo.GetWallet(ctx, workspaceID)
	}
	return uc.repo.UpdateWalletContact(ctx, workspaceID, fields)
}

// InvoiceURL returns the hosted invoice URL (§5.9). Returns 40404 when the
// invoice is unknown.
func (uc *BillingUsecase) InvoiceURL(ctx context.Context, userID, workspaceID int64, invoiceID string) (*Invoice, error) {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return nil, err
	}
	inv, err := uc.repo.GetInvoice(ctx, workspaceID, invoiceID)
	if err != nil {
		return nil, err
	}
	if inv == nil {
		gateway, gatewayOK := uc.topups.(TopupInvoiceGateway)
		repo, repoOK := uc.repo.(TopupInvoiceRepo)
		if !gatewayOK || !repoOK {
			return nil, apierr.New(apierr.InvoiceNotFound, "invoice not found")
		}
		remote, remoteErr := gateway.GetTopupInvoice(ctx, invoiceID)
		if remoteErr != nil || remote == nil || remote.StripeInvoiceID != invoiceID || remote.Metadata["kind"] != "topup" || remote.Metadata["workspace_id"] != idcodec.Encode(idcodec.PrefixWorkspace, workspaceID) {
			return nil, apierr.New(apierr.InvoiceNotFound, "invoice not found")
		}
		paymentID, decodeErr := idcodec.Decode(idcodec.PrefixTopup, remote.Metadata["payment_id"])
		if decodeErr != nil {
			return nil, apierr.New(apierr.InvoiceNotFound, "invoice not found")
		}
		sess, loadErr := uc.repo.GetTopupSession(ctx, paymentID)
		if loadErr != nil || sess == nil || sess.WorkspaceID != workspaceID || sess.Status != "posted" || remote.AmountUsdCents != sess.AmountUsdCents {
			return nil, apierr.New(apierr.InvoiceNotFound, "invoice not found")
		}
		remote.ID, remote.WorkspaceID = newID(), workspaceID
		if err := repo.UpsertTopupInvoice(ctx, paymentID, &remote.Invoice); err != nil {
			return nil, err
		}
		inv = &remote.Invoice
	}
	return inv, nil
}

// PortalSession creates a Stripe customer portal session (§5.10).
func (uc *BillingUsecase) PortalSession(ctx context.Context, userID, workspaceID int64, returnURL string) (string, error) {
	if _, err := uc.ws.requireManager(ctx, userID, workspaceID); err != nil {
		return "", err
	}
	pm, err := uc.repo.GetPaymentMethod(ctx, workspaceID)
	if err != nil {
		return "", err
	}
	if pm == nil || pm.StripeCustomerID == "" {
		return "", apierr.New(apierr.ResourceNotFound, "no stripe customer bound").
			WithDetails(map[string]any{"reason": "no_stripe_customer"})
	}
	if uc.portal == nil {
		return "", apierr.New(apierr.InternalError, "portal gateway not configured")
	}
	url, err := uc.portal.CreatePortalSession(ctx, pm.StripeCustomerID, returnURL)
	if err != nil {
		return "", apierr.New(apierr.InternalError, "create portal session").WithCause(err)
	}
	return url, nil
}
