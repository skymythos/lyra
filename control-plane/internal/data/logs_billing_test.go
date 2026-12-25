package data

import (
	"reflect"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/shopspring/decimal"
)

type lyraBillingItem struct {
	id       string
	quantity int
	rate     string
	cost     string
}

func lyraBillingPrice(t *testing.T, raw string) *money.Decimal {
	t.Helper()
	price, err := money.ParseDecimal(raw)
	if err != nil {
		t.Fatal(err)
	}
	return &price
}

func requireLyraBilling(t *testing.T, breakdown *biz.BillingBreakdown, total string, items []lyraBillingItem) {
	t.Helper()
	if breakdown == nil || breakdown.Mode != "lyra_settlement" || breakdown.Currency != "USD" ||
		breakdown.ChargedCostUSDExact != total || breakdown.SubtotalUSDExact != total || breakdown.OriginalCostUSDExact != total {
		t.Fatalf("billing = %+v, want USD settlement %s", breakdown, total)
	}
	gotItems := make([]lyraBillingItem, 0, len(breakdown.Items))
	sum := decimal.Zero
	for _, item := range breakdown.Items {
		if item.Unit != "tokens" || item.PriceUnit != "1M_tokens" || item.OriginalCostUSDExact != item.CostUSDExact {
			t.Fatalf("unexpected billing item: %+v", item)
		}
		sum = sum.Add(decimal.RequireFromString(item.CostUSDExact))
		gotItems = append(gotItems, lyraBillingItem{item.ItemID, item.Quantity, item.UnitPriceUSDPer1MExact, item.CostUSDExact})
	}
	if sum.String() != total || !reflect.DeepEqual(gotItems, items) {
		t.Fatalf("billing items = %+v (sum %s), want %+v (sum %s)", gotItems, sum, items, total)
	}
}

func TestLyraSettlementBreakdownPricesFrozenUsage(t *testing.T) {
	baseItems := []lyraBillingItem{
		{"input", 100, "1", "0.0001"},
		{"output", 50, "2", "0.0001"},
		{"cached_input", 20, "0.5", "0.00001"},
		{"reasoning", 10, "2", "0.00002"},
	}
	for _, tc := range []struct {
		name       string
		contract   string
		protocol   string
		cache5m    int
		cache1h    int
		cacheTotal int
		cache30m   int
		cache12h   int
		total      string
		cacheItems []lyraBillingItem
	}{
		{
			name: "legacy cache writes at input rate", cache5m: 5, cache1h: 7, total: "0.000242",
			cacheItems: []lyraBillingItem{{"cache_write_5m", 5, "1", "0.000005"}, {"cache_write_1h", 7, "1", "0.000007"}},
		},
		{
			name: "Messages TTL", contract: "ttl_split_v1", protocol: "anthropic_messages", cache5m: 5, cache1h: 7, total: "0.000297",
			cacheItems: []lyraBillingItem{{"cache_write_5m", 5, "5", "0.000025"}, {"cache_write_1h", 7, "6", "0.000042"}},
		},
		{
			name: "Responses TTL", contract: "ttl_split_v1", protocol: "openai_responses", cacheTotal: 12, cache30m: 5, cache12h: 7, total: "0.000297",
			cacheItems: []lyraBillingItem{{"cache_write_30m", 5, "5", "0.000025"}, {"cache_write_12h", 7, "6", "0.000042"}},
		},
		{
			name: "flat cache write", contract: "flat_total_v1", protocol: "openai_chat_completions", cacheTotal: 12, cache30m: 5, cache12h: 7, total: "0.000278",
			cacheItems: []lyraBillingItem{{"cache_write", 12, "4", "0.000048"}},
		},
		{
			name: "Decisions cache write", protocol: "openai_decisions", cacheTotal: 12, cache30m: 12, total: "0.000278",
			cacheItems: []lyraBillingItem{{"cache_write_30m", 12, "4", "0.000048"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage := &logRow{
				InputTokens: 100, OutputTokens: 50, CachedTokens: 20, ReasoningTokens: 10,
				CacheWrite5mTokens: tc.cache5m, CacheWrite1hTokens: tc.cache1h, CacheWriteTokens: tc.cacheTotal,
				CacheWrite30mTokens: tc.cache30m, CacheWrite12hTokens: tc.cache12h, CostUSD: tc.total,
			}
			reservation := &SupplyReservation{
				ContractVersion: 1, CacheWritePricingContract: tc.contract,
				EmployeeInputPrice: *lyraBillingPrice(t, "1"), EmployeeOutputPrice: *lyraBillingPrice(t, "2"), EmployeeCachedInputPrice: *lyraBillingPrice(t, "0.5"),
				EmployeeCacheWrite5mPrice: lyraBillingPrice(t, "5"), EmployeeCacheWrite1hPrice: lyraBillingPrice(t, "6"),
				EmployeeCacheWrite30mPrice: lyraBillingPrice(t, "5"), EmployeeCacheWrite12hPrice: lyraBillingPrice(t, "6"),
				EmployeeCacheWriteFlatPrice: lyraBillingPrice(t, "4"), EmployeeCacheWritePrice: lyraBillingPrice(t, "4"),
				EmployeeSettledAmount: lyraBillingPrice(t, tc.total),
			}
			if tc.protocol != "" {
				reservation.ContractVersion = 2
				reservation.EntryProtocol, reservation.UpstreamProtocol = &tc.protocol, &tc.protocol
				reservation.RequestContract = []byte(`{"cache_write_ttl":"30m"}`)
			}
			items := append(append([]lyraBillingItem(nil), baseItems...), tc.cacheItems...)
			requireLyraBilling(t, lyraSettlementBreakdown(usage, reservation), tc.total, items)
		})
	}
}

func TestLyraSettlementBreakdownUsesSettlementRounding(t *testing.T) {
	const (
		rate  = "0.00000000005"
		cost  = "0.0000000000000001"
		total = "0.0000000000000002"
	)
	usage := &logRow{InputTokens: 1, OutputTokens: 1, CacheWriteTokens: 1, CostUSD: total}
	protocol := "openai_chat_completions"
	reservation := &SupplyReservation{
		ContractVersion: 2, UpstreamProtocol: &protocol, CacheWritePricingContract: "flat_total_v1",
		EmployeeInputPrice: *lyraBillingPrice(t, rate), EmployeeOutputPrice: *lyraBillingPrice(t, rate),
		EmployeeCacheWriteFlatPrice: lyraBillingPrice(t, rate), EmployeeSettledAmount: lyraBillingPrice(t, total),
	}
	requireLyraBilling(t, lyraSettlementBreakdown(usage, reservation), total, []lyraBillingItem{
		{"input", 1, rate, cost}, {"output", 1, rate, "0"}, {"cache_write", 1, rate, cost},
	})
}

func TestLyraSettlementBreakdownRejectsUnreconciledUsage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*logRow, *SupplyReservation)
	}{
		{"usage charge mismatch", func(usage *logRow, _ *SupplyReservation) { usage.CostUSD = "0" }},
		{"calculated charge mismatch", func(usage *logRow, _ *SupplyReservation) { usage.InputTokens++ }},
		{"settled charge absent", func(_ *logRow, reservation *SupplyReservation) { reservation.EmployeeSettledAmount = nil }},
		{"price absent", func(_ *logRow, reservation *SupplyReservation) { reservation.EmployeeCacheWrite30mPrice = nil }},
		{"unsupported contract", func(_ *logRow, reservation *SupplyReservation) { reservation.CacheWritePricingContract = "unknown" }},
		{"cache total mismatch", func(usage *logRow, _ *SupplyReservation) { usage.CacheWriteTokens++ }},
		{"negative token count", func(usage *logRow, _ *SupplyReservation) { usage.ReasoningTokens = -1 }},
		{"independent tool usage", func(usage *logRow, reservation *SupplyReservation) {
			*usage = logRow{CostUSD: "0", ToolBillingStatus: "settled", ToolSuccessfulCalls: 1}
			reservation.EmployeeSettledAmount = lyraBillingPrice(t, "0")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const total = "0.000006"
			usage := &logRow{InputTokens: 1, CacheWriteTokens: 1, CacheWrite30mTokens: 1, CostUSD: total}
			protocol := "openai_responses"
			reservation := &SupplyReservation{
				ContractVersion: 2, UpstreamProtocol: &protocol, CacheWritePricingContract: "ttl_split_v1",
				EmployeeInputPrice: *lyraBillingPrice(t, "1"), EmployeeSettledAmount: lyraBillingPrice(t, total),
				EmployeeCacheWrite30mPrice: lyraBillingPrice(t, "5"), EmployeeCacheWrite12hPrice: lyraBillingPrice(t, "6"),
			}
			tc.change(usage, reservation)
			if billing := lyraSettlementBreakdown(usage, reservation); billing != nil {
				t.Fatalf("unreconciled billing = %+v", billing)
			}
		})
	}
}
