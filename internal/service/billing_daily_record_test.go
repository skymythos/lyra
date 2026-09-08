package service

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestBillingDailyRecordResponseKeepsExactAmountAndBalance(t *testing.T) {
	view, err := billingRecordResponseView(&biz.BillingRecord{
		ID: 99, WorkspaceID: 7, Time: time.Date(2026, 8, 27, 16, 0, 0, 0, time.UTC),
		Type: "usage", AmountUsdCents: -35, AmountUSD: "-0.350000000000000000",
		BalanceAfterUSD: "8.650000000000000000", BillingDay: "2026-08-27", Timezone: "Asia/Shanghai",
		Status: "settled", Source: "workspace_daily_settlement", SourceRef: "2026-08-27",
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	jsonText := string(raw)
	for _, fragment := range []string{
		`"amount_usd":-0.35`, `"balance_after_usd":8.65`,
		`"billing_day":"2026-08-27"`, `"timezone":"Asia/Shanghai"`,
	} {
		if !strings.Contains(jsonText, fragment) {
			t.Fatalf("response %s is missing %s", jsonText, fragment)
		}
	}
}

func TestBillingLegacyRecordResponseFallsBackToCentsWithoutDailyFields(t *testing.T) {
	view, err := billingRecordResponseView(&biz.BillingRecord{
		ID: 100, Time: time.Now(), Type: "topup", AmountUsdCents: 1234, Status: "posted", Source: "stripe",
	})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	jsonText := string(raw)
	if !strings.Contains(jsonText, `"amount_usd":12.34`) || strings.Contains(jsonText, "balance_after_usd") || strings.Contains(jsonText, "billing_day") {
		t.Fatalf("legacy response = %s", jsonText)
	}
}
