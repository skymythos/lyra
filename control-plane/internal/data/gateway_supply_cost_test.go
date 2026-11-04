package data

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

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
