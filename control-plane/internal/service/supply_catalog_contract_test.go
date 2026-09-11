package service

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

func TestCatalogModelViewProjectsEmployeePricesAndTokenLimits(t *testing.T) {
	input, _ := money.ParseDecimal("0.1")
	output, _ := money.ParseDecimal("0.2")
	cached, _ := money.ParseDecimal("0.03")
	view := catalogModelView(
		biz.SupplyModel{ID: 7, Slug: "logical-model", EmployeeInputPrice: &input, EmployeeOutputPrice: &output, EmployeeCachedInputPrice: &cached, Offers: []biz.SupplyOffer{{
			ID: 8, ProviderID: 9, ProviderName: "Acme", Protocols: []string{"openai_responses"},
			InputPrice: input, OutputPrice: output, CachedInputPrice: cached,
			MaxInputTokens: 128000, MaxOutputTokens: 4096, Weight: 100, Enabled: true,
		}}},
		map[int64]bool{9: true},
	)
	if view["provider_count"] != 1 || view["enabled"] != true || view["employee_input_price"] != "0.1" {
		t.Fatalf("catalog projection = %#v", view)
	}
	for _, forbidden := range []string{"input_price", "output_price", "cached_input_price", "api_key", "available_balance"} {
		if _, ok := view[forbidden]; ok {
			t.Fatalf("catalog projection exposed %s: %#v", forbidden, view)
		}
	}
}
