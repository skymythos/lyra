package service

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestProviderUsageJSONStringPreservesExactLargeInteger(t *testing.T) {
	raw := json.RawMessage(`{"provider_sequence":9007199254740993}`)
	got := providerUsageJSONString(raw)
	if got == nil || *got != string(raw) {
		t.Fatalf("provider usage json=%v, want exact %s", got, raw)
	}
	if providerUsageJSONString(nil) != nil {
		t.Fatal("missing provider usage must remain null")
	}
}

func TestToolBillingViewKeepsIndependentSettlementEvidence(t *testing.T) {
	settledAt := time.Date(2026, 8, 29, 6, 0, 0, 0, time.UTC)
	view, ok := toToolBillingDetailView(&biz.ToolBillingDetail{
		Status: "settled", SuccessfulCalls: 1, OriginalCostUSD: "0.01", CostUSD: "0.01", SettledAt: &settledAt,
		Billing: &biz.BillingBreakdown{Currency: "USD", ChargedCostUSDExact: "0.01"},
	}).(map[string]any)
	if !ok || view["status"] != "settled" || view["successful_calls"] != int64(1) || view["cost_usd_exact"] != "0.01" || view["settled_at"] != &settledAt {
		t.Fatalf("tool billing view=%#v", view)
	}
	if toToolBillingDetailView(nil) != nil {
		t.Fatal("missing tool settlement must remain null")
	}
}

func TestToLogItemViewExposesOriginalAndDiscountedCosts(t *testing.T) {
	originalCost := int64(12)
	view := toLogItemView(&biz.LogItem{
		OriginalCostUsdCents: &originalCost,
		CostUsdCents:         8,
		OK:                   true,
	})

	if view.OriginalCostUsd == nil || *view.OriginalCostUsd != 0.12 {
		t.Fatalf("original cost = %v, want 0.12", view.OriginalCostUsd)
	}
	if view.DiscountedCostUsd != 0.08 || view.CostUsd != 0.08 {
		t.Fatalf("discounted/compat costs = %v/%v, want 0.08/0.08", view.DiscountedCostUsd, view.CostUsd)
	}
}

func TestToLogItemViewKeepsUnknownHistoricalOriginalCostNull(t *testing.T) {
	view := toLogItemView(&biz.LogItem{CostUsdCents: 8, OK: true})
	if view.OriginalCostUsd != nil {
		t.Fatalf("original cost = %v, want nil", *view.OriginalCostUsd)
	}
}

func TestToLogItemViewExposesCallMetadataAndKeepsLegacyNull(t *testing.T) {
	ip, path, stream := "2001:db8::1", "/v1/messages", true
	view := toLogItemView(&biz.LogItem{ClientIP: &ip, IsStream: &stream, RequestPath: &path, OK: true})
	if view.ClientIP == nil || *view.ClientIP != ip || view.IsStream == nil || !*view.IsStream || view.RequestPath == nil || *view.RequestPath != path {
		t.Fatalf("metadata=%+v", view)
	}
	legacy := toLogItemView(&biz.LogItem{OK: true})
	if legacy.ClientIP != nil || legacy.IsStream != nil || legacy.RequestPath != nil {
		t.Fatalf("legacy metadata=%+v", legacy)
	}
}

func TestToLogItemViewExposesImmutableRoutingTraceAndKeepsLegacyNull(t *testing.T) {
	trace := &biz.RoutingTrace{Version: 1, PolicyID: "route_16", PolicyName: "Production", PolicyVersion: 3, FallbackMode: "auto", RequestedModel: "gpt-5", FinalModel: "gpt-5", Steps: []biz.RoutingTraceStep{{Sequence: 1, Kind: "policy_match", Outcome: "matched"}}}
	view := toLogItemView(&biz.LogItem{RoutingTrace: trace, OK: true})
	if view.RoutingTrace == nil || view.RoutingTrace.PolicyID != "route_16" || len(view.RoutingTrace.Steps) != 1 {
		t.Fatalf("routing trace=%+v", view.RoutingTrace)
	}
	if legacy := toLogItemView(&biz.LogItem{OK: true}); legacy.RoutingTrace != nil {
		t.Fatalf("legacy route trace=%+v", legacy.RoutingTrace)
	}
}

func TestToLogItemViewReportsFailedRequestSpendAsZero(t *testing.T) {
	view := toLogItemView(&biz.LogItem{
		CostUsdCents: 0,
		OK:           false,
	})
	if view.OriginalCostUsd == nil || *view.OriginalCostUsd != 0 {
		t.Fatalf("failed request original spend = %v, want 0", view.OriginalCostUsd)
	}
	if view.DiscountedCostUsd != 0 {
		t.Fatalf("failed request discounted spend = %v, want 0", view.DiscountedCostUsd)
	}
}
