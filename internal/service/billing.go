package service

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// BillingService exposes the billing read + topup handlers (§5.1-5.6).
type BillingService struct {
	uc   *biz.BillingUsecase
	live *live.Live
}

// NewBillingService constructs the billing service.
func NewBillingService(uc *biz.BillingUsecase, l *live.Live) *BillingService {
	return &BillingService{uc: uc, live: l}
}

// Balance handles GET /api/v1/billing/balance (§5.1).
func (s *BillingService) Balance(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	w, daysLeft, err := s.uc.Balance(ctx, userID, wsID)
	if err != nil {
		return fail(ctx, err)
	}
	ctx.Response().Header().Set("X-Data-Freshness", "30s")
	return success(ctx, walletBalanceView(w.WorkspaceID, w, daysLeft))
}

type creditLimitGetRequest struct {
	WorkspaceID string `json:"workspace_id"`
}

type creditLimitSetRequest struct {
	WorkspaceID    string `json:"workspace_id"`
	CreditLimitUSD string `json:"credit_limit_usd"`
	Reason         string `json:"reason"`
}

type balanceAdjustRequest struct {
	WorkspaceID string `json:"workspace_id"`
	DeltaUSD    string `json:"delta_usd"`
	Reason      string `json:"reason"`
}

type adminTopupRefundRequest struct {
	WorkspaceID    string `json:"workspace_id"`
	TopupSessionID string `json:"topup_session_id"`
	AmountUsdCents int64  `json:"amount_usd_cents"`
	RequestID      string `json:"request_id"`
	Reason         string `json:"reason"`
}

// GetCreditLimit handles POST /inner/api/v1/admin/wallet/credit_limit/get.
func (s *BillingService) GetCreditLimit(ctx transporthttp.Context) error {
	var req creditLimitGetRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, err := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if err != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	wallet, err := s.uc.GetCreditLimit(ctx, wsID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, creditLimitAdminView(req.WorkspaceID, wallet))
}

// SetCreditLimit handles POST /inner/api/v1/admin/wallet/credit_limit/set.
func (s *BillingService) SetCreditLimit(ctx transporthttp.Context) error {
	var req creditLimitSetRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, err := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if err != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	change, err := s.uc.SetCreditLimit(ctx, wsID, req.CreditLimitUSD, req.Reason)
	if err != nil {
		return fail(ctx, err)
	}
	view := creditLimitAdminView(req.WorkspaceID, change.Wallet)
	view["previous_credit_limit_usd"] = change.BeforeUSD
	return success(ctx, view)
}

// AdjustBalance handles POST /inner/api/v1/admin/wallet/balance/adjust.
func (s *BillingService) AdjustBalance(ctx transporthttp.Context) error {
	var req balanceAdjustRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, err := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if err != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	change, err := s.uc.AdjustBalance(ctx, wsID, req.DeltaUSD, req.Reason)
	if err != nil {
		return fail(ctx, err)
	}
	view := creditLimitAdminView(req.WorkspaceID, change.Wallet)
	view["previous_balance_usd"] = change.BeforeUSD
	return success(ctx, view)
}

// CreateAdminTopupRefund handles POST /inner/api/v1/admin/topups/refund/create.
func (s *BillingService) CreateAdminTopupRefund(ctx transporthttp.Context) error {
	var req adminTopupRefundRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	workspaceID, err := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if err != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	paymentID, err := idcodec.Decode(idcodec.PrefixTopup, req.TopupSessionID)
	if err != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid topup_session_id"))
	}
	result, err := s.uc.CreateAdminTopupRefund(ctx, workspaceID, paymentID, req.AmountUsdCents, req.RequestID, req.Reason)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{
		"request_id":                result.RequestID,
		"workspace_id":              req.WorkspaceID,
		"topup_session_id":          req.TopupSessionID,
		"amount_usd_cents":          result.AmountUsdCents,
		"stripe_refund_id":          result.StripeRefundID,
		"status":                    result.Status,
		"wallet_balance_before_usd": result.WalletBalanceBeforeUSD,
		"wallet_balance_after_usd":  result.WalletBalanceAfterUSD,
	})
}

func creditLimitAdminView(workspaceID string, w *biz.Wallet) map[string]any {
	return map[string]any{
		"workspace_id":     workspaceID,
		"balance_usd":      w.BalanceUSD,
		"credit_limit_usd": w.CreditLimitUSD,
		"credit_used_usd":  w.CreditUsedUSD,
		"available_usd":    w.AvailableUSD,
		"currency":         w.Currency,
	}
}

// Subscription handles GET /api/v1/billing/subscription (§5.2).
func (s *BillingService) Subscription(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	sub, err := s.uc.GetSubscription(ctx, userID, wsID)
	if err != nil {
		return fail(ctx, err)
	}
	if sub == nil {
		return success(ctx, map[string]any{
			"workspace_id": idcodec.Encode(idcodec.PrefixWorkspace, wsID),
			"subscription": nil,
		})
	}
	return success(ctx, map[string]any{
		"workspace_id": idcodec.Encode(idcodec.PrefixWorkspace, wsID),
		"subscription": map[string]any{
			"tier":                 sub.Tier,
			"status":               sub.Status,
			"payment_mode":         sub.PaymentMode,
			"upgrade_mode":         sub.UpgradeMode,
			"monthly_credit_limit": sub.MonthlyCreditLimit,
			"credits_used":         sub.CreditsUsed,
			"credits_used_exact":   sub.CreditsUsedExact,
			"current_period_start": sub.CurrentPeriodStart.UTC().Format(time.RFC3339),
			"current_period_end":   sub.CurrentPeriodEnd.UTC().Format(time.RFC3339),
			"cancel_at_period_end": sub.CancelAtPeriodEnd,
		},
	})
}

// PaymentMethod handles GET /api/v1/billing/payment_method (§5.3).
func (s *BillingService) PaymentMethod(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	pm, err := s.uc.GetPaymentMethod(ctx, userID, wsID)
	if err != nil {
		return fail(ctx, err)
	}
	resp := map[string]any{
		"workspace_id":  idcodec.Encode(idcodec.PrefixWorkspace, wsID),
		"default_card":  nil,
		"billing_email": "",
		"tax_id":        "",
		"currency":      "USD",
		"billing_cycle": "workspace_calendar_month",
	}
	if pm != nil {
		resp["billing_email"] = pm.BillingEmail
		resp["tax_id"] = pm.TaxID
		if pm.Currency != "" {
			resp["currency"] = pm.Currency
		}
		if pm.CardLast4 != "" {
			resp["default_card"] = map[string]any{
				"brand":     pm.CardBrand,
				"last4":     pm.CardLast4,
				"exp_month": pm.ExpMonth,
				"exp_year":  pm.ExpYear,
			}
		}
	}
	return success(ctx, resp)
}

type billingRecordView struct {
	ID              string         `json:"id"`
	Time            string         `json:"time"`
	Type            string         `json:"type"`
	AmountUSD       money.Decimal  `json:"amount_usd"`
	BalanceAfterUSD *money.Decimal `json:"balance_after_usd,omitempty"`
	BillingDay      string         `json:"billing_day,omitempty"`
	Timezone        string         `json:"timezone,omitempty"`
	InvoiceID       string         `json:"invoice_id,omitempty"`
	Status          string         `json:"status"`
	Note            string         `json:"note,omitempty"`
	Source          string         `json:"source"`
	SourceRef       string         `json:"source_ref,omitempty"`
}

func billingRecordResponseView(record *biz.BillingRecord) (billingRecordView, error) {
	amountRaw := record.AmountUSD
	if strings.TrimSpace(amountRaw) == "" {
		amountRaw = money.DecimalFromCoefficient(record.AmountUsdCents, 2).String()
	}
	amount, err := money.ParseDecimal(amountRaw)
	if err != nil {
		return billingRecordView{}, err
	}
	var balanceAfter *money.Decimal
	if strings.TrimSpace(record.BalanceAfterUSD) != "" {
		balance, err := money.ParseDecimal(record.BalanceAfterUSD)
		if err != nil {
			return billingRecordView{}, err
		}
		balanceAfter = &balance
	}
	return billingRecordView{
		ID: idcodec.Encode(idcodec.PrefixBillingRec, record.ID), Time: record.Time.UTC().Format(time.RFC3339),
		Type: record.Type, AmountUSD: amount, BalanceAfterUSD: balanceAfter,
		BillingDay: record.BillingDay, Timezone: record.Timezone,
		InvoiceID: record.InvoiceID, Status: record.Status, Note: record.Note,
		Source: record.Source, SourceRef: record.SourceRef,
	}, nil
}

// Records handles GET /api/v1/billing/records (§5.4).
func (s *BillingService) Records(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	q := ctx.Query()
	from, to, err := parseDateRange(q.Get("from"), q.Get("to"))
	if err != nil {
		return fail(ctx, err)
	}
	page := pagination.Normalize(atoiDefault(q.Get("page"), 1), atoiDefault(q.Get("page_size"), 20))
	records, total, err := s.uc.ListRecords(ctx, userID, wsID, q.Get("type"), from, to, page.Offset(), page.Limit())
	if err != nil {
		return fail(ctx, err)
	}
	views := make([]billingRecordView, 0, len(records))
	for _, r := range records {
		view, viewErr := billingRecordResponseView(r)
		if viewErr != nil {
			return fail(ctx, apierr.New(apierr.InternalError, "invalid billing record amount or balance snapshot").WithCause(viewErr))
		}
		views = append(views, view)
	}
	return success(ctx, pagination.NewPage(views, total, page))
}

type topupCheckoutRequest struct {
	WorkspaceID  string         `json:"workspace_id"`
	AmountUsd    *money.Decimal `json:"amount_usd"`
	BillingEmail string         `json:"billing_email"`
	TaxID        string         `json:"tax_id"`
	PONumber     string         `json:"po_number"`
}

// TopupCheckout handles POST /api/v1/billing/topup/checkout (§5.5).
func (s *BillingService) TopupCheckout(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req topupCheckoutRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	amountUsdCents, err := topupAmountCents(req.AmountUsd)
	if err != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, err.Error()))
	}
	result, err := s.uc.TopupCheckout(ctx, userID, biz.TopupCheckoutInput{
		WorkspaceID:    wsID,
		AmountUsdCents: amountUsdCents,
		BillingEmail:   req.BillingEmail,
		TaxID:          req.TaxID,
		PONumber:       req.PONumber,
		UIMode:         "hosted", // Legacy endpoint always uses hosted mode
	})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{
		"payment_id":   idcodec.Encode(idcodec.PrefixTopup, result.PaymentID),
		"checkout_url": result.CheckoutURL,
		"session_id":   result.StripeSessionID,
		"expires_at":   result.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

// TopupConfirm handles GET /api/v1/billing/topup/confirm (§5.6).
func (s *BillingService) TopupConfirm(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	paymentRef := ctx.Query().Get("payment_id")
	if paymentRef == "" {
		paymentRef = ctx.Query().Get("session_id") // legacy clients
	}
	if paymentRef == "" {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "payment_id is required"))
	}
	sess, balanceAfter, err := s.uc.TopupConfirm(ctx, userID, wsID, paymentRef)
	if err != nil {
		return fail(ctx, err)
	}
	resp := map[string]any{
		"payment_id":        idcodec.Encode(idcodec.PrefixTopup, sess.ID),
		"workspace_id":      idcodec.Encode(idcodec.PrefixWorkspace, sess.WorkspaceID),
		"status":            sess.Status,
		"amount_usd":        money.CentsToUSD(sess.AmountUsdCents),
		"balance_after_usd": money.CentsToUSD(balanceAfter),
	}
	if sess.PostedAt != nil {
		resp["posted_at"] = sess.PostedAt.UTC().Format(time.RFC3339)
	}
	if sess.InvoiceID != "" {
		resp["invoice_id"] = sess.InvoiceID
	}
	return success(ctx, resp)
}

type topupCancelRequest struct {
	WorkspaceID string `json:"workspace_id"`
	PaymentID   string `json:"payment_id"`
}

// TopupCancel expires the Stripe Checkout Session and keeps the local payment
// as an auditable canceled record.
func (s *BillingService) TopupCancel(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req topupCancelRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if req.PaymentID == "" {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "payment_id is required"))
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	sess, err := s.uc.TopupCancel(ctx, userID, wsID, req.PaymentID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{
		"payment_id": idcodec.Encode(idcodec.PrefixTopup, sess.ID),
		"status":     sess.Status,
	})
}

// --- Payment Element (embedded) top-up ---------------------------------------

type paymentCreateRequest struct {
	Type         string         `json:"type"`
	WorkspaceID  string         `json:"workspace_id"`
	AmountUsd    *money.Decimal `json:"amount_usd"`
	BillingEmail string         `json:"billing_email"`
	TaxID        string         `json:"tax_id"`
	PONumber     string         `json:"po_number"`
	UIMode       string         `json:"ui_mode"` // "hosted" or "custom"
}

func customCheckoutPublishableKey(l *live.Live) (string, error) {
	if l == nil {
		return "", apierr.New(apierr.StripeCheckoutFailed, "Stripe publishable_key is not configured")
	}
	key := strings.TrimSpace(l.Snapshot().Stripe.PublishableKey)
	if key == "" {
		return "", apierr.New(apierr.StripeCheckoutFailed, "Stripe publishable_key is not configured")
	}
	return key, nil
}

// PaymentCreate handles POST /api/v1/payments/create.
// Unified endpoint for both hosted Checkout (ui_mode: hosted) and embedded
// Payment Element (ui_mode: custom). Returns checkout_url for hosted,
// client_secret for custom.
func (s *BillingService) PaymentCreate(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req paymentCreateRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if req.Type != "topup" {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "only type=topup is supported"))
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	amountUsdCents, amountErr := topupAmountCents(req.AmountUsd)
	if amountErr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, amountErr.Error()))
	}
	// Default to hosted if ui_mode is unspecified.
	uiMode := req.UIMode
	if uiMode == "" {
		uiMode = "hosted"
	}
	if uiMode != "hosted" && uiMode != "custom" {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "ui_mode must be 'hosted' or 'custom'"))
	}
	publishableKey := ""
	if uiMode == "custom" {
		publishableKey, err = customCheckoutPublishableKey(s.live)
		if err != nil {
			return fail(ctx, err)
		}
	}

	result, err := s.uc.TopupCheckout(ctx, userID, biz.TopupCheckoutInput{
		WorkspaceID:    wsID,
		AmountUsdCents: amountUsdCents,
		BillingEmail:   req.BillingEmail,
		TaxID:          req.TaxID,
		PONumber:       req.PONumber,
		UIMode:         uiMode,
	})
	if err != nil {
		return fail(ctx, err)
	}

	resp := map[string]any{
		"payment_id": idcodec.Encode(idcodec.PrefixTopup, result.PaymentID),
		"session_id": result.StripeSessionID,
		"expires_at": result.ExpiresAt.UTC().Format(time.RFC3339),
	}
	if uiMode == "custom" {
		resp["client_secret"] = result.ClientSecret
		resp["publishable_key"] = publishableKey
	} else {
		resp["checkout_url"] = result.CheckoutURL
	}
	return success(ctx, resp)
}

func topupAmountCents(amount *money.Decimal) (int64, error) {
	return exactUSDCents(amount, "amount_usd", true)
}

// --- §5.7 SetBalanceAlert ---------------------------------------------------

type setAlertRequest struct {
	WorkspaceID                           string          `json:"workspace_id"`
	BalanceAlertUsd                       json.RawMessage `json:"balance_alert_usd"`
	BalanceAlertNotificationIntervalHours json.RawMessage `json:"balance_alert_notification_interval_hours"`
	BalanceAlertNotificationMaxCount      json.RawMessage `json:"balance_alert_notification_max_count"`
}

// SetBalanceAlert handles POST /api/v1/billing/alert/set (§5.7).
func (s *BillingService) SetBalanceAlert(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req setAlertRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	alertCents, parseErr := parseRequiredUSDCents(req.BalanceAlertUsd, "balance_alert_usd", false)
	if parseErr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, parseErr.Error()))
	}
	setInterval, interval, ierr := parseNotificationCadenceUpdate(req.BalanceAlertNotificationIntervalHours, "balance_alert_notification_interval_hours", 168)
	if ierr != nil {
		return fail(ctx, ierr)
	}
	setMaximum, maximum, merr := parseNotificationCadenceUpdate(req.BalanceAlertNotificationMaxCount, "balance_alert_notification_max_count", 30)
	if merr != nil {
		return fail(ctx, merr)
	}
	w, err := s.uc.SetBalanceAlert(ctx, userID, wsID, biz.SetBalanceAlertInput{
		AlertUsdCents:             alertCents,
		NotificationIntervalHours: interval, SetNotificationIntervalHours: setInterval,
		NotificationMaxCount: maximum, SetNotificationMaxCount: setMaximum,
	})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, walletBalanceView(wsID, w, nil))
}

// --- §5.8 UpdateContact -----------------------------------------------------

type updateContactRequest struct {
	WorkspaceID  string  `json:"workspace_id"`
	BillingEmail *string `json:"billing_email"`
	TaxID        *string `json:"tax_id"`
}

// UpdateContact handles POST /api/v1/billing/contact/update (§5.8).
func (s *BillingService) UpdateContact(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req updateContactRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	w, err := s.uc.UpdateContact(ctx, userID, wsID, biz.UpdateContactInput{
		BillingEmail: req.BillingEmail,
		TaxID:        req.TaxID,
	})
	if err != nil {
		return fail(ctx, err)
	}
	pm, _ := s.uc.GetPaymentMethod(ctx, userID, wsID)
	return success(ctx, paymentMethodView(wsID, pm, w))
}

// --- §5.9 InvoiceURL --------------------------------------------------------

// InvoiceURL handles GET /api/v1/billing/invoice/url (§5.9).
func (s *BillingService) InvoiceURL(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	wsID, err := workspaceIDFromQuery(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	invoiceID := ctx.Query().Get("invoice_id")
	if invoiceID == "" {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invoice_id is required"))
	}
	inv, err := s.uc.InvoiceURL(ctx, userID, wsID, invoiceID)
	if err != nil {
		return fail(ctx, err)
	}
	url := inv.PDFURL
	if url == "" {
		url = inv.HostedURL
	}
	return success(ctx, map[string]any{
		"url":        url,
		"pdf_url":    inv.PDFURL,
		"hosted_url": inv.HostedURL,
	})
}

// --- §5.10 PortalSession ---------------------------------------------------

type portalSessionRequest struct {
	WorkspaceID string `json:"workspace_id"`
	ReturnURL   string `json:"return_url"`
}

// PortalSession handles POST /api/v1/billing/portal/session (§5.10).
func (s *BillingService) PortalSession(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req portalSessionRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	frontendBase := ""
	if s.live != nil && s.live.Snapshot() != nil {
		frontendBase = s.live.Snapshot().OAuth.FrontendBaseURL
	}
	returnURL, rerr := safePortalReturnURL(frontendBase, req.ReturnURL)
	if rerr != nil {
		return fail(ctx, rerr)
	}
	portalURL, err := s.uc.PortalSession(ctx, userID, wsID, returnURL)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"portal_url": portalURL})
}

func safePortalReturnURL(frontendBase, requested string) (string, error) {
	base, err := url.Parse(strings.TrimSpace(frontendBase))
	if err != nil || base.Scheme == "" || base.Host == "" || base.User != nil {
		return "", apierr.New(apierr.InternalError, "frontend return URL is not configured")
	}
	requested = strings.TrimSpace(requested)
	if requested == "" {
		requested = "/console/billing"
	}
	target, err := url.Parse(requested)
	if err != nil || target.User != nil {
		return "", apierr.New(apierr.RedirectUnsafe, "unsafe return_url")
	}
	if !target.IsAbs() {
		if !strings.HasPrefix(target.Path, "/") || strings.HasPrefix(target.Path, "//") {
			return "", apierr.New(apierr.RedirectUnsafe, "unsafe return_url")
		}
		target = base.ResolveReference(target)
	}
	if !strings.EqualFold(target.Scheme, base.Scheme) || !strings.EqualFold(target.Host, base.Host) {
		return "", apierr.New(apierr.RedirectUnsafe, "return_url origin is not allowed")
	}
	return target.String(), nil
}

// walletBalanceView renders the standard balance response (used by §5.1 and §5.7).
func walletBalanceView(workspaceID int64, w *biz.Wallet, daysLeft *int) map[string]any {
	return map[string]any{
		"workspace_id":                              idcodec.Encode(idcodec.PrefixWorkspace, workspaceID),
		"balance_usd":                               decimalUSDNumber(w.BalanceUSD, w.BalanceUsdCents),
		"month_spend_usd":                           decimalUSDNumber(w.MonthSpendUSD, w.MonthSpendUsdCents),
		"balance_usd_exact":                         w.BalanceUSD,
		"month_spend_usd_exact":                     w.MonthSpendUSD,
		"credit_limit_usd":                          decimalUSDNumber(w.CreditLimitUSD, 0),
		"credit_used_usd":                           decimalUSDNumber(w.CreditUsedUSD, 0),
		"available_usd":                             decimalUSDNumber(w.AvailableUSD, 0),
		"credit_limit_usd_exact":                    w.CreditLimitUSD,
		"credit_used_usd_exact":                     w.CreditUsedUSD,
		"available_usd_exact":                       w.AvailableUSD,
		"balance_alert_usd":                         money.CentsToUSD(w.BalanceAlertUsdCents),
		"balance_alert_notification_interval_hours": w.EffectiveBalanceAlertNotificationIntervalHours(),
		"balance_alert_notification_max_count":      w.EffectiveBalanceAlertNotificationMaxCount(),
		"balance_alert_notification_interval_uses_platform_default":  w.BalanceAlertNotificationIntervalUsesPlatformDefault(),
		"balance_alert_notification_max_count_uses_platform_default": w.BalanceAlertNotificationMaxCountUsesPlatformDefault(),
		"estimated_days_left": daysLeft,
		"currency":            w.Currency,
	}
}

func decimalUSDNumber(exact string, fallbackCents int64) float64 {
	if v, err := strconv.ParseFloat(exact, 64); err == nil {
		return v
	}
	return money.CentsToUSD(fallbackCents)
}

// paymentMethodView renders the payment-method response (§5.3 / §5.8).
func paymentMethodView(workspaceID int64, pm *biz.PaymentMethod, w *biz.Wallet) map[string]any {
	resp := map[string]any{
		"workspace_id":  idcodec.Encode(idcodec.PrefixWorkspace, workspaceID),
		"default_card":  nil,
		"billing_email": "",
		"tax_id":        "",
		"currency":      "USD",
		"billing_cycle": "workspace_calendar_month",
	}
	if w != nil {
		resp["billing_email"] = w.BillingEmail
		resp["tax_id"] = w.TaxID
		if w.Currency != "" {
			resp["currency"] = w.Currency
		}
	}
	if pm != nil && pm.CardLast4 != "" {
		resp["default_card"] = map[string]any{
			"brand":     pm.CardBrand,
			"last4":     pm.CardLast4,
			"exp_month": pm.ExpMonth,
			"exp_year":  pm.ExpYear,
		}
	}
	return resp
}

func parseDateRange(fromStr, toStr string) (*time.Time, *time.Time, error) {
	parseBoundary := func(value string, exclusiveDateEnd bool) (*time.Time, error) {
		if strings.TrimSpace(value) == "" {
			return nil, nil
		}
		if parsed, err := time.Parse(time.RFC3339, value); err == nil {
			parsed = parsed.UTC()
			return &parsed, nil
		}
		parsed, err := time.Parse("2006-01-02", value)
		if err != nil {
			return nil, apierr.New(apierr.ValidationFailed, "billing range requires RFC3339 or YYYY-MM-DD boundaries")
		}
		if exclusiveDateEnd {
			parsed = parsed.Add(24 * time.Hour)
		}
		parsed = parsed.UTC()
		return &parsed, nil
	}
	from, err := parseBoundary(fromStr, false)
	if err != nil {
		return nil, nil, err
	}
	to, err := parseBoundary(toStr, true)
	if err != nil {
		return nil, nil, err
	}
	if from != nil && to != nil && !from.Before(*to) {
		return nil, nil, apierr.New(apierr.ValidationFailed, "billing range requires from before to")
	}
	if from != nil && to != nil && to.Sub(*from) > 30*24*time.Hour {
		return nil, nil, apierr.New(apierr.ValidationFailed, "billing range exceeds 30 days").
			WithDetails(map[string]any{"max_days": 30})
	}
	return from, to, nil
}
