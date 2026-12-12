package service

import (
	"reflect"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/gin-gonic/gin"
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

func TestCatalogModelViewProjectsProviderProtocolsWithoutOfferDetails(t *testing.T) {
	view := catalogModelView(biz.SupplyModel{Offers: []biz.SupplyOffer{
		{ProviderID: 1, ProviderName: "First", Enabled: true, Weight: 1, Protocols: []string{"openai_responses"}},
		{ProviderID: 2, ProviderName: "Second", Enabled: true, Weight: 1, Protocols: []string{"anthropic_messages"}},
		{ProviderID: 3, ProviderName: "Disabled", Enabled: false, Protocols: []string{"secret-protocol"}},
		{ProviderID: 4, ProviderName: "Empty", Enabled: true, Weight: 1},
	}}, map[int64]bool{1: true, 2: true, 3: true, 4: true})
	providers := view["providers"].([]gin.H)
	want := []gin.H{
		{"id": "1", "name": "First", "enabled": true, "protocols": []string{"openai_responses"}},
		{"id": "2", "name": "Second", "enabled": true, "protocols": []string{"anthropic_messages"}},
		{"id": "3", "name": "Disabled", "enabled": false},
		{"id": "4", "name": "Empty", "enabled": true, "protocols": []string{}},
	}
	if !reflect.DeepEqual(providers, want) {
		t.Fatalf("providers = %#v, want %#v", providers, want)
	}
	if !reflect.DeepEqual(view["protocols"], []string{"openai_responses", "anthropic_messages"}) {
		t.Fatalf("model protocols = %#v", view["protocols"])
	}
}
