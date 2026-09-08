package data

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

func TestStripeCustomerGatewayEncodesWorkspaceMetadata(t *testing.T) {
	var (
		gotPath            string
		gotEmail           string
		gotName            string
		gotWorkspaceID     string
		gotWorkspaceKind   string
		gotPreferredLocale string
		gotIdempotencyKey  string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotIdempotencyKey = r.Header.Get("Idempotency-Key")
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm: %v", err)
		}
		gotEmail = r.Form.Get("email")
		gotName = r.Form.Get("name")
		gotWorkspaceID = r.Form.Get("metadata[workspace_id]")
		gotWorkspaceKind = r.Form.Get("metadata[workspace_kind]")
		gotPreferredLocale = r.Form.Get("preferred_locales[0]")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cus_abc123","email":"alice@example.com","name":"Alice"}`)
	}))
	defer srv.Close()

	// Live snapshot pointing the StripeClientFactory at the httptest server.
	snap := &live.Snapshot{Generation: 1, Stripe: conf.Stripe{BaseURL: srv.URL, SecretKey: "sk_test"}}
	factory := NewStripeClient(live.New(snap))

	gw := NewStripeCustomerGateway(factory, log.DefaultLogger)

	// workspace_id = 1_000_000_000 → idcodec-encoded prefix "w_"
	customerID, err := gw.CreateCustomer(context.Background(), biz.CreateCustomerInput{
		WorkspaceID:   1_000_000_000,
		Email:         "alice@example.com",
		WorkspaceName: "个人空间",
		Kind:          "personal",
	})
	if err != nil {
		t.Fatalf("CreateCustomer err = %v", err)
	}
	if customerID != "cus_abc123" {
		t.Fatalf("customerID = %q, want cus_abc123", customerID)
	}
	if gotPath != "/v1/customers" {
		t.Fatalf("path = %q, want /v1/customers", gotPath)
	}
	if gotEmail != "alice@example.com" {
		t.Fatalf("email = %q", gotEmail)
	}
	if gotName != "Personal Workspace ("+gotWorkspaceID+")" {
		t.Fatalf("name = %q", gotName)
	}
	if gotPreferredLocale != "en" {
		t.Fatalf("preferred_locales[0] = %q", gotPreferredLocale)
	}
	if gotIdempotencyKey != "platform-customer-"+gotWorkspaceID {
		t.Fatalf("Idempotency-Key = %q", gotIdempotencyKey)
	}
	if gotWorkspaceKind != "personal" {
		t.Fatalf("workspace_kind = %q", gotWorkspaceKind)
	}
	if !strings.HasPrefix(gotWorkspaceID, "ws_") {
		t.Fatalf("workspace_id metadata must be idcodec-encoded (ws_<base36>), got %q", gotWorkspaceID)
	}
}

func TestStripeCustomerGatewayPropagatesStripeError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":{"message":"invalid api key","type":"invalid_request_error"}}`)
	}))
	defer srv.Close()

	snap := &live.Snapshot{Generation: 1, Stripe: conf.Stripe{BaseURL: srv.URL, SecretKey: "sk_bad"}}
	factory := NewStripeClient(live.New(snap))
	gw := NewStripeCustomerGateway(factory, log.DefaultLogger)

	_, err := gw.CreateCustomer(context.Background(), biz.CreateCustomerInput{
		WorkspaceID:   42,
		Email:         "a@b.com",
		WorkspaceName: "个人空间",
		Kind:          "personal",
	})
	if err == nil {
		t.Fatal("expected error from 400 upstream, got nil")
	}
}

func TestStripeCustomerGatewayClassifiesIdempotencyRequestInUse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":{"message":"request is executing","type":"idempotency_error","code":"idempotency_key_in_use"}}`)
	}))
	defer srv.Close()

	snap := &live.Snapshot{Generation: 1, Stripe: conf.Stripe{BaseURL: srv.URL, SecretKey: "sk_test"}}
	gw := NewStripeCustomerGateway(NewStripeClient(live.New(snap)), log.DefaultLogger)
	_, err := gw.CreateCustomer(context.Background(), biz.CreateCustomerInput{
		WorkspaceID: 42, IdempotencyKey: "platform-customer-recovery-test", Kind: "personal",
	})
	if !errors.Is(err, biz.ErrStripeCustomerCreateInProgress) {
		t.Fatalf("CreateCustomer() error = %v, want ErrStripeCustomerCreateInProgress", err)
	}
}

func TestStripeCustomerGatewayUpdatesCanonicalWorkspaceProfile(t *testing.T) {
	var gotPath, gotName, gotWorkspaceID, gotWorkspaceKind, gotPreferredLocale string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if err := r.ParseForm(); err != nil {
			t.Fatalf("ParseForm: %v", err)
		}
		gotName = r.Form.Get("name")
		gotWorkspaceID = r.Form.Get("metadata[workspace_id]")
		gotWorkspaceKind = r.Form.Get("metadata[workspace_kind]")
		gotPreferredLocale = r.Form.Get("preferred_locales[0]")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cus_abc123"}`)
	}))
	defer srv.Close()

	snap := &live.Snapshot{Generation: 1, Stripe: conf.Stripe{BaseURL: srv.URL, SecretKey: "sk_test"}}
	gw := NewStripeCustomerGateway(NewStripeClient(live.New(snap)), log.DefaultLogger)
	updater, ok := gw.(biz.CustomerProfileUpdater)
	if !ok {
		t.Fatal("gateway must implement CustomerProfileUpdater")
	}
	if err := updater.UpdateCustomerProfile(context.Background(), "cus_abc123", 1_000_000_000, " Acme ", "enterprise"); err != nil {
		t.Fatalf("UpdateCustomerProfile err = %v", err)
	}
	if gotPath != "/v1/customers/cus_abc123" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotName != "Acme (ws_gjdgxs)" || gotWorkspaceID != "ws_gjdgxs" || gotWorkspaceKind != "enterprise" || gotPreferredLocale != "en" {
		t.Fatalf("name=%q workspace_id=%q workspace_kind=%q preferred_locale=%q", gotName, gotWorkspaceID, gotWorkspaceKind, gotPreferredLocale)
	}
}
