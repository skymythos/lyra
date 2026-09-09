package stripe

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestCreateRefundUsesPaymentIntentExactAmountMetadataAndIdempotency(t *testing.T) {
	var gotKey string
	var gotValues url.Values
	client := NewClientWithHTTPClient("https://stripe.test", "sk_test", &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		gotKey = req.Header.Get("Idempotency-Key")
		body, _ := io.ReadAll(req.Body)
		gotValues, _ = url.ParseQuery(string(body))
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"re_1","charge":"ch_1","payment_intent":"pi_1","amount":425,"currency":"usd","status":"pending","metadata":{"platform_refund_request_id":"request-123456789"}}`))}, nil
	})})
	refund, err := client.CreateRefund(context.Background(), &CreateRefundRequest{PaymentIntentID: "pi_1", Amount: 425, Reason: "requested_by_customer", IdempotencyKey: "platform-topup-refund-request-123456789", Metadata: map[string]string{"platform_refund_request_id": "request-123456789"}})
	if err != nil {
		t.Fatal(err)
	}
	if gotKey != "platform-topup-refund-request-123456789" || gotValues.Get("payment_intent") != "pi_1" || gotValues.Get("amount") != "425" || gotValues.Get("metadata[platform_refund_request_id]") != "request-123456789" {
		t.Fatalf("key=%q values=%v", gotKey, gotValues)
	}
	if refund.Status != "pending" || refund.Metadata["platform_refund_request_id"] != "request-123456789" {
		t.Fatalf("refund=%#v", refund)
	}
}
