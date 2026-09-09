package biz

import (
	"context"
	"encoding/json"
	"io"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

type recordingDiscountRepo struct {
	saved *DiscountRule
}

func (r *recordingDiscountRepo) RulesForWorkspace(context.Context, int64) ([]DiscountRule, error) {
	return nil, nil
}

func (r *recordingDiscountRepo) Upsert(_ context.Context, rule DiscountRule) error {
	r.saved = &rule
	return nil
}

func (r *recordingDiscountRepo) Delete(context.Context, int64, string, string) error {
	return nil
}

func (r *recordingDiscountRepo) List(context.Context, int64) ([]DiscountRule, error) {
	return nil, nil
}

func TestApplyDiscountToModelKeepsExactSubtotalWithoutSixDigitRounding(t *testing.T) {
	model := &CatalogModel{
		Slug:            "exact",
		PricingHeadline: json.RawMessage(`{"input_usd_per_1m":0.050445}`),
		PriceItems:      json.RawMessage(`[{"id":"input","price":0.050445,"unit":"/1M"}]`),
	}

	discounted := ApplyDiscountToModel(model, money.DecimalFromInt64(50))

	var headline map[string]json.RawMessage
	if err := json.Unmarshal(discounted.PricingHeadline, &headline); err != nil {
		t.Fatal(err)
	}
	if got, want := string(headline["effective_input_usd_per_1m"]), "0.0252225"; got != want {
		t.Fatalf("effective headline price = %s, want %s", got, want)
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(discounted.PriceItems, &items); err != nil {
		t.Fatal(err)
	}
	if got, want := string(items[0]["price"]), "0.0252225"; got != want {
		t.Fatalf("effective item price = %s, want %s", got, want)
	}
}

func TestApplyDiscountToModelDiscountsEveryTimeRangeWithoutMutatingSnapshot(t *testing.T) {
	model := &CatalogModel{
		Slug: "time-priced",
		TimeRangePrices: []CatalogTimeRangePrice{{
			RangeGroupID: "night", Name: "Night", Weekdays: []int{1, 2, 3}, StartMinute: 1380, EndMinute: 900,
			PricingHeadline: json.RawMessage(`{"input_usd_per_1m":0.3}`),
			PriceItems:      json.RawMessage(`[{"id":"input","price":0.3,"unit":"/1M"}]`),
		}},
	}

	discounted := ApplyDiscountToModel(model, money.DecimalFromInt64(50))
	if discounted == model || &discounted.TimeRangePrices[0] == &model.TimeRangePrices[0] {
		t.Fatal("discounted model must own a defensive time-range copy")
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(discounted.TimeRangePrices[0].PriceItems, &items); err != nil {
		t.Fatal(err)
	}
	if got := string(items[0]["price"]); got != "0.15" {
		t.Fatalf("discounted time-range price = %s, want 0.15", got)
	}
	if got := string(model.TimeRangePrices[0].PriceItems); got != `[{"id":"input","price":0.3,"unit":"/1M"}]` {
		t.Fatalf("shared snapshot mutated: %s", got)
	}
	discounted.TimeRangePrices[0].Weekdays[0] = 7
	if model.TimeRangePrices[0].Weekdays[0] != 1 {
		t.Fatalf("weekday snapshot shares storage: %v", model.TimeRangePrices[0].Weekdays)
	}
}

func TestDiscountUsecaseEnforcesDatabaseScaleBeforePersistence(t *testing.T) {
	repo := &recordingDiscountRepo{}
	uc := NewDiscountUsecase(repo, log.NewStdLogger(io.Discard))
	base := DiscountRule{
		WorkspaceID: 1,
		TargetType:  DiscountTargetAll,
		TargetKey:   "*",
	}

	tooPrecise := base
	tooPrecise.DiscountOffPercent = parseTestDecimal(t, "33.335")
	if err := uc.Set(context.Background(), tooPrecise); err == nil {
		t.Fatal("discount with more than two decimal places must fail before PostgreSQL can round it")
	}
	if repo.saved != nil {
		t.Fatal("invalid discount reached persistence")
	}

	valid := base
	valid.DiscountOffPercent = parseTestDecimal(t, "33.33")
	if err := uc.Set(context.Background(), valid); err != nil {
		t.Fatal(err)
	}
	if repo.saved == nil || repo.saved.DiscountOffPercent.String() != "33.33" {
		t.Fatalf("saved discount = %+v", repo.saved)
	}
}

func parseTestDecimal(t *testing.T, raw string) money.Decimal {
	t.Helper()
	value, err := money.ParseDecimal(raw)
	if err != nil {
		t.Fatal(err)
	}
	return value
}
