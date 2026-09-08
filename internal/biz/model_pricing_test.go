package biz

import "testing"

func TestValidateModelPricingAcceptsCatalogMetadata(t *testing.T) {
	model := &CatalogModel{Slug: "valid", PriceItems: []byte(`[
		{"id":"input","price":2,"unit":"/1M"},
		{"id":"output","price":8,"unit":"/1M"},
		{"id":"input_above_threshold","price":4,"unit":"/1M","condition":"context > 200K"}
	]`), TimeRangePrices: []CatalogTimeRangePrice{{
		RangeGroupID: "weekday", Name: "Weekday", Weekdays: []int{1, 2, 3, 4, 5},
		StartMinute: 300, EndMinute: 960,
		PriceItems: []byte(`[{"id":"input","price":1,"unit":"/1M"}]`),
	}}}
	if err := ValidateModelPricing(model); err != nil {
		t.Fatal(err)
	}
}

func TestValidateModelPricingRejectsInvalidCatalogMetadata(t *testing.T) {
	tests := []struct {
		name  string
		model *CatalogModel
	}{
		{name: "missing model", model: nil},
		{name: "unknown item", model: &CatalogModel{Slug: "unknown", PriceItems: []byte(`[{"id":"input_typo","price":2,"unit":"/1M"}]`)}},
		{name: "missing price", model: &CatalogModel{Slug: "missing", PriceItems: []byte(`[{"id":"input","unit":"/1M"}]`)}},
		{name: "too precise", model: &CatalogModel{Slug: "precise", PriceItems: []byte(`[{"id":"input","price":0.0000001,"unit":"/1M"}]`)}},
		{name: "inconsistent thresholds", model: &CatalogModel{Slug: "tiers", PriceItems: []byte(`[
			{"id":"input_above_threshold","price":4,"unit":"/1M","condition":"context > 200K"},
			{"id":"output_above_threshold","price":18,"unit":"/1M","condition":"context > 1M"}
		]`)}},
		{name: "negative headline", model: &CatalogModel{Slug: "negative", PricingHeadline: []byte(`{"input_usd_per_1m":-1}`)}},
		{name: "empty weekdays", model: &CatalogModel{Slug: "days", TimeRangePrices: []CatalogTimeRangePrice{{RangeGroupID: "x", Name: "x", StartMinute: 1, EndMinute: 2}}}},
		{name: "unsorted weekdays", model: &CatalogModel{Slug: "days", TimeRangePrices: []CatalogTimeRangePrice{{RangeGroupID: "x", Name: "x", Weekdays: []int{2, 1}, StartMinute: 1, EndMinute: 2}}}},
		{name: "duplicate weekdays", model: &CatalogModel{Slug: "days", TimeRangePrices: []CatalogTimeRangePrice{{RangeGroupID: "x", Name: "x", Weekdays: []int{1, 1}, StartMinute: 1, EndMinute: 2}}}},
		{name: "weekday out of range", model: &CatalogModel{Slug: "days", TimeRangePrices: []CatalogTimeRangePrice{{RangeGroupID: "x", Name: "x", Weekdays: []int{1, 8}, StartMinute: 1, EndMinute: 2}}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := ValidateModelPricing(tt.model); err == nil {
				t.Fatal("invalid catalog pricing must fail validation")
			}
		})
	}
}

func TestPricingTimezoneAndOffsetValidation(t *testing.T) {
	if err := ValidatePricingTimeZone("America/New_York"); err != nil {
		t.Fatal(err)
	}
	if seconds, err := ParsePricingUTCOffset("+05:45"); err != nil || seconds != 5*60*60+45*60 {
		t.Fatalf("offset = %d, %v", seconds, err)
	}
	for _, timezone := range []string{"", "Local", " Mars/Olympus", "Mars/Olympus"} {
		if err := ValidatePricingTimeZone(timezone); err == nil {
			t.Fatalf("timezone %q must be rejected", timezone)
		}
	}
	for _, offset := range []string{"08:00", "+8:00", "-00:00", "+14:01", "+15:00", "+08:60"} {
		if _, err := ParsePricingUTCOffset(offset); err == nil {
			t.Fatalf("offset %q must be rejected", offset)
		}
	}
}
