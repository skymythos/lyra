package stripe

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestCreateCheckoutSessionReturnsSafeStructuredStripeError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Request-Id", "req_safe_123")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","code":"url_invalid","param":"return_url","message":"Not a valid URL"}}`)
	}))
	defer server.Close()

	client := NewClient(server.URL, "sk_test")
	_, err := client.CreateCheckoutSession(context.Background(), &CreateCheckoutSessionRequest{
		Mode:      "payment",
		UIMode:    "custom",
		ReturnURL: "invalid",
		LineItems: []CheckoutLineItem{{Currency: "usd", Name: "Balance top-up", UnitAmount: 1000, Quantity: 1}},
	})
	if err == nil {
		t.Fatal("CreateCheckoutSession() error = nil")
	}
	var stripeErr *APIError
	if !errors.As(err, &stripeErr) {
		t.Fatalf("error type = %T, want *APIError", err)
	}
	if stripeErr.StatusCode != http.StatusBadRequest || stripeErr.Type != "invalid_request_error" ||
		stripeErr.Code != "url_invalid" || stripeErr.Param != "return_url" || stripeErr.RequestID != "req_safe_123" {
		t.Fatalf("structured error = %#v", stripeErr)
	}
	if strings.Contains(err.Error(), "Not a valid URL") {
		t.Fatalf("safe error unexpectedly contains Stripe message: %q", err.Error())
	}
}

func TestExpireCheckoutSession(t *testing.T) {
	var method, path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cs_test_123","status":"expired"}`)
	}))
	defer server.Close()

	client := NewClient(server.URL, "sk_test")
	sess, err := client.ExpireCheckoutSession(context.Background(), "cs_test_123")
	if err != nil {
		t.Fatalf("ExpireCheckoutSession() error = %v", err)
	}
	if method != http.MethodPost || path != "/v1/checkout/sessions/cs_test_123/expire" {
		t.Fatalf("request = %s %s", method, path)
	}
	if sess.Status != "expired" {
		t.Fatalf("status = %q", sess.Status)
	}
}

func TestCreateCheckoutSessionCustomUsesReturnURL(t *testing.T) {
	var got url.Values
	client := NewClientWithHTTPClient("https://stripe.test", "sk_test", &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm() error = %v", err)
			}
			got = r.Form
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":"cs_test_123","client_secret":"cs_test_123_secret_abc"}`)),
				Header:     make(http.Header),
				Request:    r,
			}, nil
		}),
	})

	_, err := client.CreateCheckoutSession(context.Background(), &CreateCheckoutSessionRequest{
		Mode:       "payment",
		UIMode:     "custom",
		Locale:     "en",
		SuccessURL: "https://app.test/success",
		CancelURL:  "https://app.test/cancel",
		ReturnURL:  "https://app.test/return",
		LineItems: []CheckoutLineItem{{
			Currency:   "usd",
			Name:       "Balance top-up",
			UnitAmount: 1000,
			Quantity:   1,
		}},
	})
	if err != nil {
		t.Fatalf("CreateCheckoutSession() error = %v", err)
	}
	if got.Get("return_url") != "https://app.test/return" {
		t.Fatalf("return_url = %q, want https://app.test/return", got.Get("return_url"))
	}
	if got.Get("locale") != "en" {
		t.Fatalf("locale = %q, want en", got.Get("locale"))
	}
	if got.Has("success_url") || got.Has("cancel_url") {
		t.Fatalf("custom checkout must omit hosted URLs, got success_url=%q cancel_url=%q", got.Get("success_url"), got.Get("cancel_url"))
	}
}

func TestCreateCheckoutSessionHostedUsesSuccessAndCancelURLs(t *testing.T) {
	var got url.Values
	client := NewClientWithHTTPClient("https://stripe.test", "sk_test", &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm() error = %v", err)
			}
			got = r.Form
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":"cs_test_hosted","url":"https://checkout.stripe.test/session"}`)),
				Header:     make(http.Header),
				Request:    r,
			}, nil
		}),
	})

	_, err := client.CreateCheckoutSession(context.Background(), &CreateCheckoutSessionRequest{
		Mode:       "payment",
		UIMode:     "hosted",
		SuccessURL: "https://app.test/success",
		CancelURL:  "https://app.test/cancel",
		ReturnURL:  "https://app.test/return",
		LineItems: []CheckoutLineItem{{
			Currency:   "usd",
			Name:       "Balance top-up",
			UnitAmount: 1000,
			Quantity:   1,
		}},
	})
	if err != nil {
		t.Fatalf("CreateCheckoutSession() error = %v", err)
	}
	if got.Get("success_url") != "https://app.test/success" || got.Get("cancel_url") != "https://app.test/cancel" {
		t.Fatalf("hosted URLs = success %q cancel %q", got.Get("success_url"), got.Get("cancel_url"))
	}
	if got.Has("return_url") {
		t.Fatalf("hosted checkout must omit return_url, got %q", got.Get("return_url"))
	}
}

func TestCreateCheckoutSessionCreatesWorkspaceInvoiceForCustomer(t *testing.T) {
	var got url.Values
	client := NewClientWithHTTPClient("https://stripe.test", "sk_test", &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm() error = %v", err)
			}
			got = r.Form
			return &http.Response{
				StatusCode: http.StatusOK,
				Body: io.NopCloser(strings.NewReader(`{
					"id":"cs_test_invoice",
					"customer":"cus_workspace_42",
					"invoice":"in_topup_99"
				}`)),
				Header:  make(http.Header),
				Request: r,
			}, nil
		}),
	})

	sess, err := client.CreateCheckoutSession(context.Background(), &CreateCheckoutSessionRequest{
		Mode:                   "payment",
		SuccessURL:             "https://app.test/success",
		CancelURL:              "https://app.test/cancel",
		CustomerID:             "cus_workspace_42",
		InvoiceCreationEnabled: true,
		InvoiceMetadata: map[string]string{
			"kind":         "topup",
			"workspace_id": "ws_16",
			"payment_id":   "ts_2r",
		},
		LineItems: []CheckoutLineItem{{
			Currency:   "usd",
			Name:       "Balance top-up",
			UnitAmount: 1000,
			Quantity:   1,
		}},
	})
	if err != nil {
		t.Fatalf("CreateCheckoutSession() error = %v", err)
	}
	if got.Get("customer") != "cus_workspace_42" || got.Has("customer_email") {
		t.Fatalf("customer fields = customer %q customer_email %q", got.Get("customer"), got.Get("customer_email"))
	}
	if got.Get("invoice_creation[enabled]") != "true" {
		t.Fatalf("invoice_creation[enabled] = %q", got.Get("invoice_creation[enabled]"))
	}
	if got.Get("invoice_creation[invoice_data][metadata][kind]") != "topup" ||
		got.Get("invoice_creation[invoice_data][metadata][workspace_id]") != "ws_16" ||
		got.Get("invoice_creation[invoice_data][metadata][payment_id]") != "ts_2r" {
		t.Fatalf("invoice metadata = %#v", got)
	}
	if sess.CustomerID != "cus_workspace_42" || sess.InvoiceID != "in_topup_99" {
		t.Fatalf("checkout session = %#v", sess)
	}
}
