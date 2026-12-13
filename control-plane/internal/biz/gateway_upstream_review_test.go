package biz

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

func TestSuccessfulReservedUsageRetainsUntrustedUpstreamIDForReview(t *testing.T) {
	const requestID = "a1111111-1111-4111-8111-111111111111"
	for _, upstreamID := range []string{"", requestID, strings.ToUpper(requestID), strings.Repeat("x", 513), "provider\x00id", " ", " provider-id", "provider\nid"} {
		repo := &gatewayTestRepo{}
		uc := NewGatewayUsecase(repo, gatewayKeyLookupStub{key: &APIKey{ID: 7, UserID: 9}}, nil, log.NewStdLogger(io.Discard))
		raw := GatewayRawReport{
			SchemaVersion: 3, DeliveryStatus: "completed", APIKeyID: 7,
			RequestID: requestID, UpstreamRequestID: upstreamID,
			SupplyReservationID: "81111111-1111-1111-1111-111111111111", Model: "model", Family: "openai", Status: "success",
			Usage: map[string]any{"input_tokens": 10, "output_tokens": 2},
		}
		result, err := uc.ProcessUsage(context.Background(), raw)
		if err != nil || result.Settled || len(repo.reports) != 1 {
			t.Fatalf("untrusted ID length=%d: result=%+v err=%v reports=%d", len(upstreamID), result, err, len(repo.reports))
		}
		report := repo.reports[0]
		if report.UnpriceableReason != SupplyUpstreamRequestIDUntrusted || report.ResourceStatus != "success" || !report.OK || report.DeliveryStatus != "unknown" || report.UpstreamRequestID != upstreamID {
			t.Fatalf("review lost execution facts: %+v", report)
		}
	}
}

func TestUntrustedSupplyRequestIDReviewCannotRelaxOrdinarySuccessValidation(t *testing.T) {
	for _, upstreamID := range []string{"", strings.Repeat("x", 513), "provider\x00id"} {
		repo := &gatewayTestRepo{}
		uc := NewGatewayUsecase(repo, gatewayKeyLookupStub{key: &APIKey{ID: 7, UserID: 9}}, nil, log.NewStdLogger(io.Discard))
		_, err := uc.ProcessUsage(context.Background(), GatewayRawReport{
			SchemaVersion: 3, DeliveryStatus: "completed", APIKeyID: 7,
			RequestID: "71111111-1111-1111-1111-111111111111", UpstreamRequestID: upstreamID,
			Model: "model", Family: "openai", Status: "success", Usage: map[string]any{"input_tokens": 10},
		})
		if err == nil || len(repo.reports) != 0 {
			t.Fatalf("ordinary successful report accepted untrusted ID length=%d: err=%v", len(upstreamID), err)
		}
	}
}

func TestValidateUsageReportScopesUntrustedUpstreamIDException(t *testing.T) {
	base := GatewayReportInput{
		RequestID: "71111111-1111-1111-1111-111111111111", APIKeyID: 7,
		SupplyReservationID: "81111111-1111-1111-1111-111111111111",
		ReportSchemaVersion: 3, ResourceStatus: "success", DeliveryStatus: "unknown", OK: true,
		UnpriceableReason: SupplyUpstreamRequestIDUntrusted,
	}
	if err := ValidateUsageReport(&base); err != nil {
		t.Fatalf("bounded review rejected: %v", err)
	}
	for _, tc := range []struct {
		name string
		edit func(*GatewayReportInput)
	}{
		{"no reservation", func(in *GatewayReportInput) { in.SupplyReservationID = "" }},
		{"invalid reservation", func(in *GatewayReportInput) { in.SupplyReservationID = "invalid" }},
		{"no key", func(in *GatewayReportInput) { in.APIKeyID = 0 }},
		{"completed delivery", func(in *GatewayReportInput) { in.DeliveryStatus = "completed" }},
		{"not successful", func(in *GatewayReportInput) { in.ResourceStatus, in.OK = "upstream_error", false }},
		{"incorrect success eligibility", func(in *GatewayReportInput) { in.OK = false }},
		{"trusted ID", func(in *GatewayReportInput) { in.UpstreamRequestID = "provider-actual" }},
		{"echo outside review", func(in *GatewayReportInput) {
			in.UnpriceableReason = ""
			in.UpstreamRequestID = in.RequestID
			in.DeliveryStatus = "completed"
		}},
		{"no review reason", func(in *GatewayReportInput) { in.UnpriceableReason = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := base
			tc.edit(&in)
			if err := ValidateUsageReport(&in); err == nil {
				t.Fatal("invalid review bypassed successful usage validation")
			}
		})
	}
}
