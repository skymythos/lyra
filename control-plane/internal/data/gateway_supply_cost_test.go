package data

import (
	"errors"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestSupplyUsageFamilyMustMatchFrozenSupplier(t *testing.T) {
	for _, version := range []int{1, 2} {
		for _, tc := range []struct {
			name      string
			report    biz.GatewayReportInput
			wantError bool
		}{
			{"native success", biz.GatewayReportInput{OK: true, Family: "anthropic"}, false},
			{"converted client family", biz.GatewayReportInput{OK: true, Family: "openai"}, true},
			{"missing billable family", biz.GatewayReportInput{OK: true}, true},
			{"failed with native tokens", biz.GatewayReportInput{Family: "anthropic", InputTokens: 10}, false},
			{"failed with foreign tokens", biz.GatewayReportInput{Family: "openai", InputTokens: 10}, true},
			{"raw usage cannot hide zero normalized tokens", biz.GatewayReportInput{Family: "openai", ProviderUsage: []byte(`{"cache_read_input_tokens":10}`)}, true},
			{"legacy empty failure", biz.GatewayReportInput{Family: "openai", Vendor: "openai", ProviderUsage: []byte(`{}`)}, false},
			{"legacy unknown without family", biz.GatewayReportInput{DeliveryStatus: "unknown"}, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				row := SupplyReservation{ContractVersion: version, Protocol: "anthropic"}
				err := validateSupplyUsageFamily(&row, &tc.report)
				if tc.wantError {
					var reportErr *biz.GatewayReportError
					if !errors.As(err, &reportErr) || reportErr.HTTPStatus != 400 || reportErr.Code != "supply_usage_family_mismatch" {
						t.Fatalf("expected deterministic family rejection, got %v", err)
					}
				} else if err != nil || tc.report.Family != "anthropic" {
					t.Fatalf("expected frozen attribution: family=%s err=%v", tc.report.Family, err)
				}
			})
		}
	}
}

func TestSupplyUsageUsesSettledUSDWithoutWaitingForExternalBilling(t *testing.T) {
	in := &biz.GatewayReportInput{SupplyReservationID: "reservation", CostUSD: "0.000012345", OriginalCostUSD: "0.000012345", OK: true, ReportSchemaVersion: 3}
	record, err := usageRecordFromReport(in)
	if err != nil {
		t.Fatal(err)
	}
	if !record.Settled || record.BillingStatus != "settled" || record.CostUSD != in.CostUSD {
		t.Fatalf("unexpected settlement state: settled=%v status=%s amount=%s", record.Settled, record.BillingStatus, record.CostUSD)
	}
}

func TestUnknownSupplyUsageIsNotReportedAsSettled(t *testing.T) {
	record, err := usageRecordFromReport(&biz.GatewayReportInput{SupplyReservationID: "reservation", CostUSD: "0", DeliveryStatus: "unknown", ReportSchemaVersion: 3})
	if err != nil {
		t.Fatal(err)
	}
	if record.Settled || record.BillingStatus != "unavailable" || record.BillingFailureReason == nil || *record.BillingFailureReason != "supply_outcome_unconfirmed" {
		t.Fatal("unknown supply outcome was reported as a confirmed charge")
	}
}

func TestLyraTaggedSupplyOverrunKeepsUnknownOutcomeUnsettled(t *testing.T) {
	record, err := usageRecordFromReport(&biz.GatewayReportInput{
		SupplyReservationID: "reservation", LyraExecutionID: "execution-overrun",
		CostUSD: "0.02", OriginalCostUSD: "0.02", OK: false,
		DeliveryStatus: "unknown", ResourceStatus: "upstream_error", ReportSchemaVersion: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if record.Settled || record.BillingStatus != "unavailable" || record.BillingFailureReason == nil || *record.BillingFailureReason != "supply_outcome_unconfirmed" {
		t.Fatalf("Lyra-tagged overrun was reported as settled: %+v", record)
	}
}
