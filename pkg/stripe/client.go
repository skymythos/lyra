package stripe

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const HeaderWebhookSignature = "Stripe-Signature"

type Client struct {
	mu         sync.RWMutex
	baseURL    string
	secretKey  string
	httpClient *http.Client
}

// APIError exposes only the stable, non-secret metadata returned by Stripe.
// Stripe's free-form message and response body are deliberately not retained:
// they can contain customer or payment identifiers and must not leak through
// application error wrapping or logs.
type APIError struct {
	StatusCode int
	Type       string
	Code       string
	Param      string
	RequestID  string
}

func (e *APIError) Error() string {
	if e == nil {
		return "stripe API request failed"
	}
	return fmt.Sprintf("stripe API request failed: status=%d type=%s code=%s param=%s request_id=%s",
		e.StatusCode, e.Type, e.Code, e.Param, e.RequestID)
}

type CheckoutLineItem struct {
	PriceID           string
	Name              string
	Currency          string
	UnitAmount        int64
	Quantity          int64
	RecurringInterval string
}

type CreateCheckoutSessionRequest struct {
	SuccessURL                                    string
	CancelURL                                     string
	ReturnURL                                     string
	ClientReferenceID                             string
	CustomerID                                    string
	CustomerEmail                                 string
	Mode                                          string
	UIMode                                        string // "hosted" (default) or "custom" (Payment Element)
	Locale                                        string
	PaymentMethodCollection                       string
	InvoiceCreationEnabled                        bool
	InvoiceMetadata                               map[string]string
	Metadata                                      map[string]string
	SubscriptionMetadata                          map[string]string
	SubscriptionTrialEnd                          *time.Time
	SubscriptionTrialSettingsMissingPaymentMethod string
	ExpiresAt                                     time.Time
	LineItems                                     []CheckoutLineItem
}

type CheckoutSession struct {
	ID                string            `json:"id"`
	URL               string            `json:"url"`
	ClientSecret      string            `json:"client_secret"`
	Status            string            `json:"status"`
	PaymentStatus     string            `json:"payment_status"`
	Mode              string            `json:"mode"`
	Currency          string            `json:"currency"`
	AmountTotal       int64             `json:"amount_total"`
	CustomerID        string            `json:"customer"`
	SubscriptionID    string            `json:"subscription"`
	PaymentIntentID   string            `json:"payment_intent"`
	InvoiceID         string            `json:"invoice"`
	ClientReferenceID string            `json:"client_reference_id"`
	Metadata          map[string]string `json:"metadata"`
	ExpiresAt         int64             `json:"expires_at"`
}

type InvoiceLine struct {
	Amount   int64             `json:"amount"`
	Period   Period            `json:"period"`
	Metadata map[string]string `json:"metadata"`
	Pricing  struct {
		PriceDetails struct {
			PriceID   string `json:"price"`
			ProductID string `json:"product"`
		} `json:"price_details"`
		Type string `json:"type"`
	} `json:"pricing"`
	Parent struct {
		Type                    string `json:"type"`
		SubscriptionItemDetails struct {
			SubscriptionID string `json:"subscription"`
		} `json:"subscription_item_details"`
	} `json:"parent"`
}

type InvoiceSubscriptionDetails struct {
	Metadata       map[string]string `json:"metadata"`
	SubscriptionID string            `json:"subscription"`
}

type Period struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"`
}

type Invoice struct {
	ID                  string                     `json:"id"`
	Status              string                     `json:"status"`
	BillingReason       string                     `json:"billing_reason"`
	CustomerID          string                     `json:"customer"`
	SubscriptionID      string                     `json:"subscription"`
	Currency            string                     `json:"currency"`
	HostedInvoiceURL    string                     `json:"hosted_invoice_url"`
	InvoicePDFURL       string                     `json:"invoice_pdf"`
	AmountPaid          int64                      `json:"amount_paid"`
	Paid                bool                       `json:"paid"`
	Metadata            map[string]string          `json:"metadata"`
	SubscriptionDetails InvoiceSubscriptionDetails `json:"subscription_details"`
	Parent              struct {
		SubscriptionDetails InvoiceSubscriptionDetails `json:"subscription_details"`
	} `json:"parent"`
	StatusTransitions struct {
		PaidAt int64 `json:"paid_at"`
	} `json:"status_transitions"`
	Lines struct {
		Data []InvoiceLine `json:"data"`
	} `json:"lines"`
}

type InvoicePayment struct {
	ID        string `json:"id"`
	InvoiceID string `json:"invoice"`
	Status    string `json:"status"`
	Payment   struct {
		Type string `json:"type"`
	} `json:"payment"`
}

type Charge struct {
	ID              string `json:"id"`
	PaymentIntentID string `json:"payment_intent"`
	InvoiceID       string `json:"invoice"`
	Amount          int64  `json:"amount"`
	AmountRefunded  int64  `json:"amount_refunded"`
	Refunded        bool   `json:"refunded"`
	Status          string `json:"status"`
}

type Refund struct {
	ID              string            `json:"id"`
	ChargeID        string            `json:"charge"`
	PaymentIntentID string            `json:"payment_intent"`
	Amount          int64             `json:"amount"`
	Currency        string            `json:"currency"`
	Status          string            `json:"status"`
	Metadata        map[string]string `json:"metadata"`
}

type CreateRefundRequest struct {
	PaymentIntentID string
	Amount          int64
	Reason          string
	Metadata        map[string]string
	IdempotencyKey  string
}

type CheckoutSessionList struct {
	Data    []CheckoutSession `json:"data"`
	HasMore bool              `json:"has_more"`
}

type RefundList struct {
	Data    []Refund `json:"data"`
	HasMore bool     `json:"has_more"`
}

type Subscription struct {
	ID                 string            `json:"id"`
	Status             string            `json:"status"`
	CustomerID         string            `json:"customer"`
	CurrentPeriodStart int64             `json:"current_period_start"`
	CurrentPeriodEnd   int64             `json:"current_period_end"`
	CancelAtPeriodEnd  bool              `json:"cancel_at_period_end"`
	Metadata           map[string]string `json:"metadata"`
	Plan               struct {
		ID      string `json:"id"`
		Product string `json:"product"`
	} `json:"plan"`
	Items struct {
		Data []SubscriptionItem `json:"data"`
	} `json:"items"`
}

type SubscriptionItem struct {
	ID       string `json:"id"`
	Quantity int64  `json:"quantity"`
	Plan     struct {
		ID      string `json:"id"`
		Product string `json:"product"`
	} `json:"plan"`
	Price struct {
		ID      string `json:"id"`
		Product string `json:"product"`
	} `json:"price"`
}

type UpdateSubscriptionRequest struct {
	SubscriptionID     string
	SubscriptionItemID string
	PriceID            string
	Name               string
	Currency           string
	UnitAmount         int64
	RecurringInterval  string
	TrialEnd           *time.Time
	Metadata           map[string]string
	ProrationBehavior  string
	PaymentBehavior    string
}

type CreateBillingPortalSubscriptionUpdateConfirmRequest struct {
	CustomerID               string
	ReturnURL                string
	ConfigurationID          string
	SubscriptionID           string
	SubscriptionItemID       string
	PriceID                  string
	AfterCompletionReturnURL string
}

type CreateBillingPortalSessionRequest struct {
	CustomerID      string
	ReturnURL       string
	ConfigurationID string
}

type BillingPortalSession struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

type CreateCustomerRequest struct {
	IdempotencyKey   string
	Email            string
	Name             string
	PreferredLocales []string
	Metadata         map[string]string
}

type UpdateCustomerRequest struct {
	Name             string
	PreferredLocales []string
	Metadata         map[string]string
}

type Customer struct {
	ID               string            `json:"id"`
	Email            string            `json:"email"`
	Name             string            `json:"name"`
	PreferredLocales []string          `json:"preferred_locales"`
	Metadata         map[string]string `json:"metadata"`
}

type Event struct {
	ID            string         `json:"id"`
	Object        string         `json:"object"`
	Type          string         `json:"type"`
	RelatedObject *RelatedObject `json:"related_object"`
	Data          struct {
		Object json.RawMessage `json:"object"`
	} `json:"data"`
}

type RelatedObject struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	URL  string `json:"url"`
}

func NewClient(baseURL, secretKey string) *Client {
	return NewClientWithHTTPClient(baseURL, secretKey, nil)
}

func NewClientWithHTTPClient(baseURL, secretKey string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	client := &Client{httpClient: httpClient}
	client.UpdateConfig(baseURL, secretKey)
	return client
}

func (c *Client) UpdateConfig(baseURL, secretKey string) {
	if c == nil {
		return
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		baseURL = "https://api.stripe.com"
	}
	c.mu.Lock()
	c.baseURL = baseURL
	c.secretKey = strings.TrimSpace(secretKey)
	c.mu.Unlock()
}

func (c *Client) Config() (baseURL, secretKey string) {
	if c == nil {
		return "", ""
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.baseURL, c.secretKey
}

func (c *Client) CreateCheckoutSession(ctx context.Context, req *CreateCheckoutSessionRequest) (*CheckoutSession, error) {
	if req == nil {
		return nil, fmt.Errorf("checkout session request is required")
	}
	values := url.Values{}
	values.Set("mode", req.Mode)
	uiMode := strings.TrimSpace(req.UIMode)
	if uiMode != "" {
		values.Set("ui_mode", uiMode)
	}
	if locale := strings.TrimSpace(req.Locale); locale != "" {
		values.Set("locale", locale)
	}
	if uiMode == "custom" || uiMode == "embedded" {
		values.Set("return_url", req.ReturnURL)
	} else {
		values.Set("success_url", req.SuccessURL)
		values.Set("cancel_url", req.CancelURL)
	}
	if strings.TrimSpace(req.PaymentMethodCollection) != "" {
		values.Set("payment_method_collection", strings.TrimSpace(req.PaymentMethodCollection))
	}
	if req.InvoiceCreationEnabled {
		values.Set("invoice_creation[enabled]", "true")
		for k, v := range req.InvoiceMetadata {
			values.Set(fmt.Sprintf("invoice_creation[invoice_data][metadata][%s]", k), v)
		}
	}
	if req.ClientReferenceID != "" {
		values.Set("client_reference_id", req.ClientReferenceID)
	}
	if strings.TrimSpace(req.CustomerID) != "" {
		values.Set("customer", strings.TrimSpace(req.CustomerID))
	} else if req.CustomerEmail != "" {
		values.Set("customer_email", req.CustomerEmail)
	}
	if !req.ExpiresAt.IsZero() {
		values.Set("expires_at", strconv.FormatInt(req.ExpiresAt.Unix(), 10))
	}
	for k, v := range req.Metadata {
		values.Set(fmt.Sprintf("metadata[%s]", k), v)
	}
	for k, v := range req.SubscriptionMetadata {
		values.Set(fmt.Sprintf("subscription_data[metadata][%s]", k), v)
	}
	if req.SubscriptionTrialEnd != nil && !req.SubscriptionTrialEnd.IsZero() {
		values.Set("subscription_data[trial_end]", strconv.FormatInt(req.SubscriptionTrialEnd.Unix(), 10))
	}
	if strings.TrimSpace(req.SubscriptionTrialSettingsMissingPaymentMethod) != "" {
		values.Set("subscription_data[trial_settings][end_behavior][missing_payment_method]", strings.TrimSpace(req.SubscriptionTrialSettingsMissingPaymentMethod))
	}
	for i, item := range req.LineItems {
		quantity := item.Quantity
		if quantity <= 0 {
			quantity = 1
		}
		values.Set(fmt.Sprintf("line_items[%d][quantity]", i), strconv.FormatInt(quantity, 10))
		if strings.TrimSpace(item.PriceID) != "" {
			values.Set(fmt.Sprintf("line_items[%d][price]", i), strings.TrimSpace(item.PriceID))
			continue
		}
		values.Set(fmt.Sprintf("line_items[%d][price_data][currency]", i), item.Currency)
		values.Set(fmt.Sprintf("line_items[%d][price_data][unit_amount]", i), strconv.FormatInt(item.UnitAmount, 10))
		values.Set(fmt.Sprintf("line_items[%d][price_data][product_data][name]", i), item.Name)
		if item.RecurringInterval != "" {
			values.Set(fmt.Sprintf("line_items[%d][price_data][recurring][interval]", i), item.RecurringInterval)
		}
	}

	var session CheckoutSession
	if err := c.doForm(ctx, http.MethodPost, "/v1/checkout/sessions", values, &session); err != nil {
		return nil, err
	}
	return &session, nil
}

func (c *Client) CreateCustomer(ctx context.Context, req *CreateCustomerRequest) (*Customer, error) {
	if req == nil {
		return nil, fmt.Errorf("customer request is required")
	}
	values := url.Values{}
	if email := strings.TrimSpace(req.Email); email != "" {
		values.Set("email", email)
	}
	if name := strings.TrimSpace(req.Name); name != "" {
		values.Set("name", name)
	}
	for i, locale := range req.PreferredLocales {
		if locale = strings.TrimSpace(locale); locale != "" {
			values.Set(fmt.Sprintf("preferred_locales[%d]", i), locale)
		}
	}
	for k, v := range req.Metadata {
		values.Set(fmt.Sprintf("metadata[%s]", k), v)
	}

	var customer Customer
	if err := c.doFormWithIdempotency(ctx, http.MethodPost, "/v1/customers", values, req.IdempotencyKey, &customer); err != nil {
		return nil, err
	}
	return &customer, nil
}

func (c *Client) UpdateCustomer(ctx context.Context, customerID string, req *UpdateCustomerRequest) (*Customer, error) {
	customerID = strings.TrimSpace(customerID)
	if customerID == "" {
		return nil, fmt.Errorf("customer id is required")
	}
	if req == nil {
		return nil, fmt.Errorf("customer update request is required")
	}
	values := url.Values{}
	if name := strings.TrimSpace(req.Name); name != "" {
		values.Set("name", name)
	}
	for i, locale := range req.PreferredLocales {
		if locale = strings.TrimSpace(locale); locale != "" {
			values.Set(fmt.Sprintf("preferred_locales[%d]", i), locale)
		}
	}
	for k, v := range req.Metadata {
		values.Set(fmt.Sprintf("metadata[%s]", k), v)
	}

	var customer Customer
	if err := c.doForm(ctx, http.MethodPost, "/v1/customers/"+url.PathEscape(customerID), values, &customer); err != nil {
		return nil, err
	}
	return &customer, nil
}

func (c *Client) GetCheckoutSession(ctx context.Context, sessionID string) (*CheckoutSession, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, fmt.Errorf("session id is required")
	}
	var session CheckoutSession
	if err := c.doForm(ctx, http.MethodGet, "/v1/checkout/sessions/"+url.PathEscape(sessionID), nil, &session); err != nil {
		return nil, err
	}
	return &session, nil
}

// ExpireCheckoutSession closes an open Checkout Session so it can no longer
// be completed. Stripe returns the expired Session representation.
func (c *Client) ExpireCheckoutSession(ctx context.Context, sessionID string) (*CheckoutSession, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, fmt.Errorf("session id is required")
	}
	var session CheckoutSession
	path := "/v1/checkout/sessions/" + url.PathEscape(sessionID) + "/expire"
	if err := c.doForm(ctx, http.MethodPost, path, url.Values{}, &session); err != nil {
		return nil, err
	}
	return &session, nil
}

func (c *Client) GetInvoice(ctx context.Context, invoiceID string) (*Invoice, error) {
	if strings.TrimSpace(invoiceID) == "" {
		return nil, fmt.Errorf("invoice id is required")
	}
	var invoice Invoice
	if err := c.doForm(ctx, http.MethodGet, "/v1/invoices/"+url.PathEscape(invoiceID), nil, &invoice); err != nil {
		return nil, err
	}
	return &invoice, nil
}

func (c *Client) GetSubscription(ctx context.Context, subscriptionID string) (*Subscription, error) {
	if strings.TrimSpace(subscriptionID) == "" {
		return nil, fmt.Errorf("subscription id is required")
	}
	var sub Subscription
	if err := c.doForm(ctx, http.MethodGet, "/v1/subscriptions/"+url.PathEscape(subscriptionID), nil, &sub); err != nil {
		return nil, err
	}
	return &sub, nil
}

func (c *Client) GetCharge(ctx context.Context, chargeID string) (*Charge, error) {
	if strings.TrimSpace(chargeID) == "" {
		return nil, fmt.Errorf("charge id is required")
	}
	var charge Charge
	if err := c.doForm(ctx, http.MethodGet, "/v1/charges/"+url.PathEscape(chargeID), nil, &charge); err != nil {
		return nil, err
	}
	return &charge, nil
}

func (c *Client) GetRefund(ctx context.Context, refundID string) (*Refund, error) {
	if strings.TrimSpace(refundID) == "" {
		return nil, fmt.Errorf("refund id is required")
	}
	var refund Refund
	if err := c.doForm(ctx, http.MethodGet, "/v1/refunds/"+url.PathEscape(refundID), nil, &refund); err != nil {
		return nil, err
	}
	return &refund, nil
}

func (c *Client) CreateRefund(ctx context.Context, in *CreateRefundRequest) (*Refund, error) {
	if in == nil || strings.TrimSpace(in.PaymentIntentID) == "" || in.Amount <= 0 || strings.TrimSpace(in.IdempotencyKey) == "" {
		return nil, fmt.Errorf("valid refund request is required")
	}
	values := url.Values{}
	values.Set("payment_intent", strings.TrimSpace(in.PaymentIntentID))
	values.Set("amount", strconv.FormatInt(in.Amount, 10))
	if reason := strings.TrimSpace(in.Reason); reason != "" {
		values.Set("reason", reason)
	}
	for key, value := range in.Metadata {
		values.Set(fmt.Sprintf("metadata[%s]", key), value)
	}
	var refund Refund
	if err := c.doFormWithIdempotency(ctx, http.MethodPost, "/v1/refunds", values, in.IdempotencyKey, &refund); err != nil {
		return nil, err
	}
	return &refund, nil
}

// ListCheckoutSessionsByPaymentIntent resolves the Checkout Session that
// created a one-time PaymentIntent. A limit of two lets callers fail closed if
// provider data unexpectedly maps one PaymentIntent to multiple Sessions.
func (c *Client) ListCheckoutSessionsByPaymentIntent(ctx context.Context, paymentIntentID string) (*CheckoutSessionList, error) {
	paymentIntentID = strings.TrimSpace(paymentIntentID)
	if paymentIntentID == "" {
		return nil, fmt.Errorf("payment intent id is required")
	}
	values := url.Values{}
	values.Set("payment_intent", paymentIntentID)
	values.Set("limit", "2")
	var sessions CheckoutSessionList
	if err := c.doForm(ctx, http.MethodGet, "/v1/checkout/sessions", values, &sessions); err != nil {
		return nil, err
	}
	return &sessions, nil
}

// ListRefundsByCharge returns every Refund for a Charge, following Stripe's
// cursor pagination so a long partial-refund history is not truncated.
func (c *Client) ListRefundsByCharge(ctx context.Context, chargeID string) ([]Refund, error) {
	chargeID = strings.TrimSpace(chargeID)
	if chargeID == "" {
		return nil, fmt.Errorf("charge id is required")
	}
	var all []Refund
	startingAfter := ""
	for {
		values := url.Values{}
		values.Set("charge", chargeID)
		values.Set("limit", "100")
		if startingAfter != "" {
			values.Set("starting_after", startingAfter)
		}
		var page RefundList
		if err := c.doForm(ctx, http.MethodGet, "/v1/refunds", values, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Data...)
		if !page.HasMore {
			return all, nil
		}
		if len(page.Data) == 0 || strings.TrimSpace(page.Data[len(page.Data)-1].ID) == "" {
			return nil, fmt.Errorf("Stripe refund pagination did not advance")
		}
		startingAfter = page.Data[len(page.Data)-1].ID
	}
}

// ListRefundsByPaymentIntent returns every Refund for a PaymentIntent. Callers
// use this before retrying an old idempotency key, which prevents a pruned key
// from creating a second provider refund.
func (c *Client) ListRefundsByPaymentIntent(ctx context.Context, paymentIntentID string) ([]Refund, error) {
	paymentIntentID = strings.TrimSpace(paymentIntentID)
	if paymentIntentID == "" {
		return nil, fmt.Errorf("payment intent id is required")
	}
	var all []Refund
	startingAfter := ""
	for {
		values := url.Values{}
		values.Set("payment_intent", paymentIntentID)
		values.Set("limit", "100")
		if startingAfter != "" {
			values.Set("starting_after", startingAfter)
		}
		var page RefundList
		if err := c.doForm(ctx, http.MethodGet, "/v1/refunds", values, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Data...)
		if !page.HasMore {
			return all, nil
		}
		if len(page.Data) == 0 || strings.TrimSpace(page.Data[len(page.Data)-1].ID) == "" {
			return nil, fmt.Errorf("Stripe refund pagination did not advance")
		}
		startingAfter = page.Data[len(page.Data)-1].ID
	}
}

func (c *Client) SetSubscriptionCancelAtPeriodEnd(ctx context.Context, subscriptionID string, cancelAtPeriodEnd bool) (*Subscription, error) {
	if strings.TrimSpace(subscriptionID) == "" {
		return nil, fmt.Errorf("subscription id is required")
	}
	values := url.Values{}
	values.Set("cancel_at_period_end", strconv.FormatBool(cancelAtPeriodEnd))
	var sub Subscription
	if err := c.doForm(ctx, http.MethodPost, "/v1/subscriptions/"+url.PathEscape(subscriptionID), values, &sub); err != nil {
		return nil, err
	}
	return &sub, nil
}

func (c *Client) UpdateSubscription(ctx context.Context, req *UpdateSubscriptionRequest) (*Subscription, error) {
	if req == nil {
		return nil, fmt.Errorf("subscription update request is required")
	}
	if strings.TrimSpace(req.SubscriptionID) == "" {
		return nil, fmt.Errorf("subscription id is required")
	}
	if strings.TrimSpace(req.SubscriptionItemID) == "" {
		return nil, fmt.Errorf("subscription item id is required")
	}
	values := url.Values{}
	values.Set("items[0][id]", req.SubscriptionItemID)
	if strings.TrimSpace(req.PriceID) != "" {
		values.Set("items[0][price]", strings.TrimSpace(req.PriceID))
	} else {
		values.Set("items[0][price_data][currency]", req.Currency)
		values.Set("items[0][price_data][unit_amount]", strconv.FormatInt(req.UnitAmount, 10))
		values.Set("items[0][price_data][product_data][name]", req.Name)
		if req.RecurringInterval != "" {
			values.Set("items[0][price_data][recurring][interval]", req.RecurringInterval)
		}
	}
	if req.TrialEnd != nil && !req.TrialEnd.IsZero() {
		values.Set("trial_end", strconv.FormatInt(req.TrialEnd.Unix(), 10))
	}
	if req.ProrationBehavior != "" {
		values.Set("proration_behavior", req.ProrationBehavior)
	}
	if req.PaymentBehavior != "" {
		values.Set("payment_behavior", req.PaymentBehavior)
	}
	for k, v := range req.Metadata {
		values.Set(fmt.Sprintf("metadata[%s]", k), v)
	}

	var sub Subscription
	if err := c.doForm(ctx, http.MethodPost, "/v1/subscriptions/"+url.PathEscape(req.SubscriptionID), values, &sub); err != nil {
		return nil, err
	}
	return &sub, nil
}

func (c *Client) CreateBillingPortalSubscriptionUpdateConfirmSession(ctx context.Context, req *CreateBillingPortalSubscriptionUpdateConfirmRequest) (*BillingPortalSession, error) {
	if req == nil {
		return nil, fmt.Errorf("billing portal session request is required")
	}
	if strings.TrimSpace(req.CustomerID) == "" {
		return nil, fmt.Errorf("customer id is required")
	}
	if strings.TrimSpace(req.ReturnURL) == "" {
		return nil, fmt.Errorf("return url is required")
	}
	if strings.TrimSpace(req.SubscriptionID) == "" {
		return nil, fmt.Errorf("subscription id is required")
	}
	if strings.TrimSpace(req.SubscriptionItemID) == "" {
		return nil, fmt.Errorf("subscription item id is required")
	}
	if strings.TrimSpace(req.PriceID) == "" {
		return nil, fmt.Errorf("price id is required")
	}

	values := url.Values{}
	values.Set("customer", req.CustomerID)
	values.Set("return_url", req.ReturnURL)
	if strings.TrimSpace(req.ConfigurationID) != "" {
		values.Set("configuration", req.ConfigurationID)
	}
	values.Set("flow_data[type]", "subscription_update_confirm")
	values.Set("flow_data[subscription_update_confirm][subscription]", req.SubscriptionID)
	values.Set("flow_data[subscription_update_confirm][items][0][id]", req.SubscriptionItemID)
	values.Set("flow_data[subscription_update_confirm][items][0][price]", req.PriceID)
	if strings.TrimSpace(req.AfterCompletionReturnURL) != "" {
		values.Set("flow_data[after_completion][type]", "redirect")
		values.Set("flow_data[after_completion][redirect][return_url]", req.AfterCompletionReturnURL)
	}

	var session BillingPortalSession
	if err := c.doForm(ctx, http.MethodPost, "/v1/billing_portal/sessions", values, &session); err != nil {
		return nil, err
	}
	return &session, nil
}

func (c *Client) CreateBillingPortalSession(ctx context.Context, req *CreateBillingPortalSessionRequest) (*BillingPortalSession, error) {
	if req == nil {
		return nil, fmt.Errorf("billing portal session request is required")
	}
	if strings.TrimSpace(req.CustomerID) == "" {
		return nil, fmt.Errorf("customer id is required")
	}
	if strings.TrimSpace(req.ReturnURL) == "" {
		return nil, fmt.Errorf("return url is required")
	}

	values := url.Values{}
	values.Set("customer", req.CustomerID)
	values.Set("return_url", req.ReturnURL)
	if strings.TrimSpace(req.ConfigurationID) != "" {
		values.Set("configuration", req.ConfigurationID)
	}

	var session BillingPortalSession
	if err := c.doForm(ctx, http.MethodPost, "/v1/billing_portal/sessions", values, &session); err != nil {
		return nil, err
	}
	return &session, nil
}

func ParseEvent(body []byte) (*Event, error) {
	var event Event
	if err := json.Unmarshal(body, &event); err != nil {
		return nil, fmt.Errorf("decode stripe event: %w", err)
	}
	if strings.TrimSpace(event.ID) == "" {
		return nil, fmt.Errorf("stripe event id is required")
	}
	return &event, nil
}

func (e *Event) HasObjectSnapshot() bool {
	if e == nil {
		return false
	}
	return len(bytes.TrimSpace(e.Data.Object)) > 0 && !bytes.Equal(bytes.TrimSpace(e.Data.Object), []byte("null"))
}

func (e *Event) IsThin() bool {
	if e == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(e.Object), "v2.core.event") {
		return true
	}
	return !e.HasObjectSnapshot() && e.RelatedObject != nil
}

func VerifyWebhookSignature(secret, signatureHeader string, body []byte, now time.Time) error {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return fmt.Errorf("stripe webhook secret is not configured")
	}
	timestamp, signatures, err := parseSignatureHeader(signatureHeader)
	if err != nil {
		return err
	}
	if delta := now.Unix() - timestamp; delta > 300 || delta < -300 {
		return fmt.Errorf("stripe webhook timestamp is outside the allowed window")
	}

	signedPayload := strconv.FormatInt(timestamp, 10) + "." + string(body)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(signedPayload))
	expected := hex.EncodeToString(mac.Sum(nil))
	for _, candidate := range signatures {
		if hmac.Equal([]byte(expected), []byte(candidate)) {
			return nil
		}
	}
	return fmt.Errorf("invalid stripe webhook signature")
}

func (c *Client) doForm(ctx context.Context, method, path string, values url.Values, out any) error {
	return c.doFormWithIdempotency(ctx, method, path, values, "", out)
}

func (c *Client) doFormWithIdempotency(ctx context.Context, method, path string, values url.Values, idempotencyKey string, out any) error {
	baseURL, secretKey := c.Config()
	if strings.TrimSpace(secretKey) == "" {
		return fmt.Errorf("stripe secret key is not configured")
	}

	var body io.Reader
	if method != http.MethodGet && values != nil {
		body = strings.NewReader(values.Encode())
	}

	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, body)
	if err != nil {
		return fmt.Errorf("stripe %s %s: %w", method, path, err)
	}
	req.SetBasicAuth(secretKey, "")
	if strings.TrimSpace(idempotencyKey) != "" {
		req.Header.Set("Idempotency-Key", strings.TrimSpace(idempotencyKey))
	}
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if method == http.MethodGet && values != nil && len(values) > 0 {
		req.URL.RawQuery = values.Encode()
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("stripe %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read stripe response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var envelope struct {
			Error struct {
				Type  string `json:"type"`
				Code  string `json:"code"`
				Param string `json:"param"`
			} `json:"error"`
		}
		_ = json.Unmarshal(respBody, &envelope)
		requestID := strings.TrimSpace(resp.Header.Get("Request-Id"))
		if requestID == "" {
			requestID = strings.TrimSpace(resp.Header.Get("Stripe-Request-Id"))
		}
		return &APIError{
			StatusCode: resp.StatusCode,
			Type:       strings.TrimSpace(envelope.Error.Type),
			Code:       strings.TrimSpace(envelope.Error.Code),
			Param:      strings.TrimSpace(envelope.Error.Param),
			RequestID:  requestID,
		}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(respBody, out); err != nil {
		return fmt.Errorf("decode stripe response: %w", err)
	}
	return nil
}

func parseSignatureHeader(header string) (int64, []string, error) {
	parts := strings.Split(header, ",")
	var (
		timestamp  int64
		signatures []string
	)
	for _, part := range parts {
		key, value, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch key {
		case "t":
			parsed, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return 0, nil, fmt.Errorf("invalid stripe webhook timestamp")
			}
			timestamp = parsed
		case "v1":
			signatures = append(signatures, value)
		}
	}
	if timestamp == 0 || len(signatures) == 0 {
		return 0, nil, fmt.Errorf("invalid stripe webhook signature header")
	}
	return timestamp, signatures, nil
}
