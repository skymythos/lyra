package service

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

func TestCustomCheckoutPublishableKeyRequiresConfiguration(t *testing.T) {
	_, err := customCheckoutPublishableKey(live.New(&live.Snapshot{}))
	if err == nil {
		t.Fatal("customCheckoutPublishableKey() error = nil, want configuration error")
	}
	appErr := apierr.From(err)
	if appErr.Code != apierr.StripeCheckoutFailed {
		t.Fatalf("error code = %d, want %d", appErr.Code, apierr.StripeCheckoutFailed)
	}
	if appErr.Message != "Stripe publishable_key is not configured" {
		t.Fatalf("error message = %q", appErr.Message)
	}
}

func TestCustomCheckoutPublishableKeyReturnsConfiguredValue(t *testing.T) {
	key, err := customCheckoutPublishableKey(live.New(&live.Snapshot{
		Stripe: conf.Stripe{PublishableKey: "pk_test_example"},
	}))
	if err != nil {
		t.Fatalf("customCheckoutPublishableKey() error = %v", err)
	}
	if key != "pk_test_example" {
		t.Fatalf("key = %q", key)
	}
}
