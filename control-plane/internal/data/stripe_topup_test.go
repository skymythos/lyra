package data

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

func TestStripeTopupGatewayMapsMissingCustomerForNarrowRecovery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","code":"resource_missing","param":"customer","message":"No such customer"}}`)
	}))
	defer srv.Close()

	liveConfig := live.New(&live.Snapshot{
		Stripe: conf.Stripe{BaseURL: srv.URL, SecretKey: "sk_test"},
		OAuth:  conf.OAuth{FrontendBaseURL: "http://localhost:5173"},
	})
	gateway := NewStripeTopupGateway(NewStripeClient(liveConfig), liveConfig, log.DefaultLogger)
	_, _, _, _, err := gateway.CreateTopupCheckout(context.Background(), biz.TopupCheckoutInput{
		PaymentID: 99, WorkspaceID: 42, AmountUsdCents: 1000, CustomerID: "cus_stale", UIMode: "custom",
	})
	if !errors.Is(err, biz.ErrStripeCustomerMissing) {
		t.Fatalf("CreateTopupCheckout() error = %v, want ErrStripeCustomerMissing", err)
	}
}

func TestStripeTopupGatewayCustomCheckoutUsesConfiguredFrontendReturnURL(t *testing.T) {
	var gotReturnURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm() error = %v", err)
		}
		gotReturnURL = r.Form.Get("return_url")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cs_test_123","client_secret":"cs_test_123_secret_abc"}`)
	}))
	defer srv.Close()

	snap := &live.Snapshot{
		Generation: 1,
		Stripe: conf.Stripe{
			BaseURL:   srv.URL,
			SecretKey: "sk_test",
		},
		OAuth: conf.OAuth{FrontendBaseURL: "http://localhost:5173"},
	}
	liveConfig := live.New(snap)
	gateway := NewStripeTopupGateway(NewStripeClient(liveConfig), liveConfig, log.DefaultLogger)

	_, _, _, _, err := gateway.CreateTopupCheckout(context.Background(), biz.TopupCheckoutInput{
		PaymentID:      99,
		WorkspaceID:    42,
		AmountUsdCents: 1000,
		BillingEmail:   "alice@example.com",
		UIMode:         "custom",
	})
	if err != nil {
		t.Fatalf("CreateTopupCheckout() error = %v", err)
	}
	if gotReturnURL != "http://localhost:5173/console/billing?payment_id=ts_2r&workspace_id=ws_16" {
		t.Fatalf("return_url = %q", gotReturnURL)
	}
}

func TestStripeTopupGatewayReturnsSettlementEvidence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"id":"cs_test_verified","status":"complete","payment_status":"paid",
			"mode":"payment","currency":"usd","amount_total":1000,
			"metadata":{"kind":"topup","payment_id":"ts_2g","workspace_id":"ws_16","amount_usd_cents":"1000"}
		}`)
	}))
	defer srv.Close()

	liveConfig := live.New(&live.Snapshot{Stripe: conf.Stripe{BaseURL: srv.URL, SecretKey: "sk_test"}})
	gateway := NewStripeTopupGateway(NewStripeClient(liveConfig), liveConfig, log.DefaultLogger)
	status, err := gateway.GetTopupCheckout(context.Background(), "cs_test_verified")
	if err != nil {
		t.Fatalf("GetTopupCheckout() error = %v", err)
	}
	if status.SessionID != "cs_test_verified" || status.Mode != "payment" || status.Currency != "usd" || status.AmountTotal != 1000 {
		t.Fatalf("settlement evidence = %#v", status)
	}
	if status.Metadata["kind"] != "topup" || status.Metadata["amount_usd_cents"] != "1000" {
		t.Fatalf("metadata = %#v", status.Metadata)
	}
}

func TestStripeTopupGatewayCreatesEnglishInvoiceForWorkspaceCustomer(t *testing.T) {
	var gotCustomer, gotInvoiceEnabled, gotLocale string
	gotInvoiceMetadata := make(map[string]string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm() error = %v", err)
		}
		gotCustomer = r.Form.Get("customer")
		gotInvoiceEnabled = r.Form.Get("invoice_creation[enabled]")
		gotLocale = r.Form.Get("locale")
		for _, key := range []string{"kind", "payment_id", "workspace_id"} {
			gotInvoiceMetadata[key] = r.Form.Get("invoice_creation[invoice_data][metadata][" + key + "]")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cs_test_invoice"}`)
	}))
	defer srv.Close()

	liveConfig := live.New(&live.Snapshot{
		Stripe: conf.Stripe{BaseURL: srv.URL, SecretKey: "sk_test"},
		OAuth:  conf.OAuth{FrontendBaseURL: "http://localhost:5173"},
	})
	gateway := NewStripeTopupGateway(NewStripeClient(liveConfig), liveConfig, log.DefaultLogger)

	_, _, _, _, err := gateway.CreateTopupCheckout(context.Background(), biz.TopupCheckoutInput{
		PaymentID:      99,
		WorkspaceID:    42,
		AmountUsdCents: 1000,
		BillingEmail:   "alice@example.com",
		CustomerID:     "cus_workspace_42",
	})
	if err != nil {
		t.Fatalf("CreateTopupCheckout() error = %v", err)
	}
	if gotCustomer != "cus_workspace_42" || gotInvoiceEnabled != "true" {
		t.Fatalf("invoice checkout fields = customer %q enabled %q", gotCustomer, gotInvoiceEnabled)
	}
	if gotLocale != "en" {
		t.Fatalf("checkout locale = %q, want en", gotLocale)
	}
	wantMetadata := map[string]string{"kind": "topup", "payment_id": "ts_2r", "workspace_id": "ws_16"}
	for key, want := range wantMetadata {
		if gotInvoiceMetadata[key] != want {
			t.Fatalf("invoice metadata[%s] = %q, want %q", key, gotInvoiceMetadata[key], want)
		}
	}
}

func TestStripeTopupGatewayReturnsInvoiceOwnershipEvidence(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{
			"id":"cs_test_invoice","customer":"cus_workspace_42","invoice":"in_topup_99",
			"status":"complete","payment_status":"paid","mode":"payment","currency":"usd","amount_total":1000,
			"metadata":{"kind":"topup","payment_id":"ts_2r","workspace_id":"ws_16","amount_usd_cents":"1000"}
		}`)
	}))
	defer srv.Close()

	liveConfig := live.New(&live.Snapshot{Stripe: conf.Stripe{BaseURL: srv.URL, SecretKey: "sk_test"}})
	gateway := NewStripeTopupGateway(NewStripeClient(liveConfig), liveConfig, log.DefaultLogger)
	status, err := gateway.GetTopupCheckout(context.Background(), "cs_test_invoice")
	if err != nil {
		t.Fatalf("GetTopupCheckout() error = %v", err)
	}
	if status.CustomerID != "cus_workspace_42" || status.InvoiceID != "in_topup_99" {
		t.Fatalf("invoice ownership evidence = %#v", status)
	}
}
