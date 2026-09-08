package service

import (
	"errors"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestGatewayRawReportTimestampContract(t *testing.T) {
	t.Run("provided timestamp is normalized to UTC", func(t *testing.T) {
		raw, err := gatewayRawReport(reportV1{
			APIKeyID:  7,
			RequestID: "11111111-1111-1111-1111-111111111111",
			Status:    "http_400",
			Ts:        "2026-08-17T05:34:56.123456789+08:00",
		})
		if err != nil {
			t.Fatalf("gatewayRawReport error = %v", err)
		}
		if got, want := raw.Ts.Format(time.RFC3339Nano), "2026-08-16T21:34:56.123456789Z"; got != want {
			t.Fatalf("Ts = %s, want %s", got, want)
		}
	})

	t.Run("missing timestamp stays absent for biz fallback", func(t *testing.T) {
		raw, err := gatewayRawReport(reportV1{
			APIKeyID:  7,
			RequestID: "22222222-2222-2222-2222-222222222222",
			Status:    "http_400",
		})
		if err != nil {
			t.Fatalf("gatewayRawReport error = %v", err)
		}
		if !raw.Ts.IsZero() {
			t.Fatalf("Ts = %s, want zero for fallback", raw.Ts)
		}
	})

	t.Run("present invalid timestamp is rejected", func(t *testing.T) {
		_, err := gatewayRawReport(reportV1{
			APIKeyID:  7,
			RequestID: "33333333-3333-3333-3333-333333333333",
			Status:    "http_400",
			Ts:        "not-a-timestamp",
		})
		var reportErr *biz.GatewayReportError
		if !errors.As(err, &reportErr) || reportErr.HTTPStatus != 400 || reportErr.Code != "invalid_usage_timestamp" {
			t.Fatalf("error = %#v, want invalid_usage_timestamp", err)
		}
	})
}
