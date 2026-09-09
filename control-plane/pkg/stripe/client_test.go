package stripe

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestEventIsThin(t *testing.T) {
	event := &Event{
		ID:     "evt_123",
		Object: "v2.core.event",
		Type:   "v1.checkout.session.completed",
		RelatedObject: &RelatedObject{
			ID:   "cs_123",
			Type: "checkout.session",
			URL:  "/v1/checkout/sessions/cs_123",
		},
	}

	if !event.IsThin() {
		t.Fatal("event.IsThin() = false, want true")
	}
	if event.HasObjectSnapshot() {
		t.Fatal("event.HasObjectSnapshot() = true, want false")
	}
}

func TestClientUpdateConfigAffectsSubsequentRequests(t *testing.T) {
	var authUser string
	var host string
	client := NewClientWithHTTPClient("https://stripe-a.test", "sk_old", &http.Client{
		Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
			authUser, _, _ = r.BasicAuth()
			host = r.URL.Host
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"id":"sub_123","status":"active"}`)),
				Header:     make(http.Header),
				Request:    r,
			}, nil
		}),
	})
	client.UpdateConfig("https://stripe-b.test", "sk_new")

	_, err := client.GetSubscription(context.Background(), "sub_123")
	if err != nil {
		t.Fatalf("GetSubscription() error = %v", err)
	}
	if host != "stripe-b.test" {
		t.Fatalf("host = %q, want stripe-b.test", host)
	}
	if authUser != "sk_new" {
		t.Fatalf("basic auth user = %q, want sk_new", authUser)
	}
}
