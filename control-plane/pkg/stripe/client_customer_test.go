package stripe

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCreateCustomerSendsExpectedFormValues(t *testing.T) {
	var gotPath string
	var gotEmail string
	var gotName string
	var gotPreferredLocale string
	var gotUserID string
	var gotUserUID string
	var gotIdempotencyKey string

	client := NewClientWithHTTPClient("https://stripe.test", "sk_test", &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			gotIdempotencyKey = r.Header.Get("Idempotency-Key")
			gotPath = r.URL.Path
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm() error = %v", err)
			}
			gotEmail = r.Form.Get("email")
			gotName = r.Form.Get("name")
			gotPreferredLocale = r.Form.Get("preferred_locales[0]")
			gotUserID = r.Form.Get("metadata[user_id]")
			gotUserUID = r.Form.Get("metadata[user_uid]")
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":"cus_123","email":"user@example.com","name":"Alice"}`)),
				Header:     make(http.Header),
				Request:    r,
			}, nil
		}),
	})

	customer, err := client.CreateCustomer(context.Background(), &CreateCustomerRequest{
		IdempotencyKey:   "platform-customer-ws_abc",
		Email:            "user@example.com",
		Name:             "Alice",
		PreferredLocales: []string{"en"},
		Metadata: map[string]string{
			"user_id":  "12",
			"user_uid": "user_abc",
		},
	})
	if err != nil {
		t.Fatalf("CreateCustomer() error = %v", err)
	}
	if gotPath != "/v1/customers" {
		t.Fatalf("path = %q, want /v1/customers", gotPath)
	}
	if gotEmail != "user@example.com" {
		t.Fatalf("email = %q", gotEmail)
	}
	if gotName != "Alice" {
		t.Fatalf("name = %q", gotName)
	}
	if gotPreferredLocale != "en" {
		t.Fatalf("preferred_locales[0] = %q", gotPreferredLocale)
	}
	if gotUserID != "12" {
		t.Fatalf("metadata[user_id] = %q", gotUserID)
	}
	if gotUserUID != "user_abc" {
		t.Fatalf("metadata[user_uid] = %q", gotUserUID)
	}
	if gotIdempotencyKey != "platform-customer-ws_abc" {
		t.Fatalf("Idempotency-Key = %q", gotIdempotencyKey)
	}
	if customer.ID != "cus_123" {
		t.Fatalf("customer.ID = %q", customer.ID)
	}
}

func TestUpdateCustomerSendsExpectedFormValues(t *testing.T) {
	var gotPath, gotName, gotWorkspaceID, gotPreferredLocale string
	client := NewClientWithHTTPClient("https://stripe.test", "sk_test", &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			gotPath = r.URL.Path
			if err := r.ParseForm(); err != nil {
				t.Fatalf("ParseForm() error = %v", err)
			}
			gotName = r.Form.Get("name")
			gotWorkspaceID = r.Form.Get("metadata[workspace_id]")
			gotPreferredLocale = r.Form.Get("preferred_locales[0]")
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":"cus_123","name":"Acme（ws_abc）"}`)),
				Header:     make(http.Header),
				Request:    r,
			}, nil
		}),
	})

	customer, err := client.UpdateCustomer(context.Background(), "cus_123", &UpdateCustomerRequest{
		Name:             "Acme (ws_abc)",
		PreferredLocales: []string{"en"},
		Metadata:         map[string]string{"workspace_id": "ws_abc"},
	})
	if err != nil {
		t.Fatalf("UpdateCustomer() error = %v", err)
	}
	if gotPath != "/v1/customers/cus_123" || gotName != "Acme (ws_abc)" || gotWorkspaceID != "ws_abc" || gotPreferredLocale != "en" {
		t.Fatalf("path=%q name=%q workspace_id=%q preferred_locale=%q", gotPath, gotName, gotWorkspaceID, gotPreferredLocale)
	}
	if customer.ID != "cus_123" {
		t.Fatalf("customer.ID = %q", customer.ID)
	}
}

func TestUpdateCustomerRejectsEmptyArguments(t *testing.T) {
	client := NewClient("https://stripe.test", "sk_test")
	if _, err := client.UpdateCustomer(context.Background(), "", &UpdateCustomerRequest{}); err == nil {
		t.Fatal("expected empty customer id error")
	}
	if _, err := client.UpdateCustomer(context.Background(), "cus_123", nil); err == nil {
		t.Fatal("expected nil request error")
	}
}
