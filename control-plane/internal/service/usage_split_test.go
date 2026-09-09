package service

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/pagination"
)

func TestUsageSplitResponseKeepsLegacyShapeAndAddsExplicitPageMetadata(t *testing.T) {
	rows := []usageSplitRowView{{
		ID: "m_1", Label: "m_1", Subtitle: "Alice", InputTokens: 120,
		OutputTokens: 45, CachedTokens: 30, CacheWrite5mTokens: 20, CacheWrite1hTokens: 30, SharePct: 25,
	}}
	legacy := usageSplitResponse(rows, 10, "10", 3, pagination.Params{}, false)
	for _, key := range []string{"total", "page", "page_size", "has_next"} {
		if _, exists := legacy[key]; exists {
			t.Fatalf("legacy response unexpectedly contains %q: %#v", key, legacy)
		}
	}
	if legacy["total_cost_usd"] != float64(10) {
		t.Fatalf("legacy total cost = %#v", legacy["total_cost_usd"])
	}
	if legacy["total_cost_usd_exact"] != "10" {
		t.Fatalf("exact total cost = %#v", legacy["total_cost_usd_exact"])
	}

	paged := usageSplitResponse(rows, 10, "10", 3, pagination.Params{Page: 1, PageSize: 1}, true)
	if paged["total"] != int64(3) || paged["page"] != 1 || paged["page_size"] != 1 || paged["has_next"] != true {
		t.Fatalf("paged response = %#v", paged)
	}
	if got := paged["rows"].([]usageSplitRowView)[0]; got.Label != "m_1" || got.Subtitle != "Alice" ||
		got.InputTokens != 120 || got.OutputTokens != 45 || got.CachedTokens != 30 ||
		got.CacheWrite5mTokens != 20 || got.CacheWrite1hTokens != 30 || got.SharePct != 25 {
		t.Fatalf("paged row changed compatibility fields: %+v", got)
	}
}
