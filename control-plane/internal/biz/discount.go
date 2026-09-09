package biz

import (
	"context"
	"encoding/json"
	"math/big"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

// Discount target types (workspace-specific pricing).
const (
	DiscountTargetModel  = "model"  // target_key = model slug
	DiscountTargetFamily = "family" // target_key = family name
	DiscountTargetAll    = "all"    // target_key = "*"
)

// DiscountRule is one per-workspace pricing discount, scoped to a model, a
// family, or all models. discount_off_percent is 0..100.
type DiscountRule struct {
	WorkspaceID        int64
	TargetType         string
	TargetKey          string
	DiscountOffPercent money.Decimal
}

// DiscountRepo is the persistence port for per-workspace discounts.
type DiscountRepo interface {
	RulesForWorkspace(ctx context.Context, workspaceID int64) ([]DiscountRule, error)
	Upsert(ctx context.Context, rule DiscountRule) error
	Delete(ctx context.Context, workspaceID int64, targetType, targetKey string) error
	List(ctx context.Context, workspaceID int64) ([]DiscountRule, error)
}

// DiscountLookupPort is the read-only slice used when applying pricing.
type DiscountLookupPort interface {
	RulesForWorkspace(ctx context.Context, workspaceID int64) ([]DiscountRule, error)
}

// DiscountUsecase administers per-workspace discounts (internal admin API).
type DiscountUsecase struct {
	repo DiscountRepo
	log  *log.Helper
}

// NewDiscountUsecase constructs the discount usecase.
func NewDiscountUsecase(repo DiscountRepo, logger log.Logger) *DiscountUsecase {
	return &DiscountUsecase{repo: repo, log: log.NewHelper(logger)}
}

// GlobalDiscountWorkspaceID is the reserved sentinel workspace_id used to
// represent platform-wide default discounts. A rule with WorkspaceID = 0 is
// applied to every workspace unless that workspace has its own rule at the
// same target-type level. See ResolveDiscount for the priority.
const GlobalDiscountWorkspaceID int64 = 0

// Set upserts one discount rule after validation. WorkspaceID may be 0, which
// stores the rule as a platform-wide default (see GlobalDiscountWorkspaceID).
func (uc *DiscountUsecase) Set(ctx context.Context, rule DiscountRule) error {
	rule.TargetType = strings.ToLower(strings.TrimSpace(rule.TargetType))
	rule.TargetKey = strings.TrimSpace(rule.TargetKey)
	switch rule.TargetType {
	case DiscountTargetModel, DiscountTargetFamily:
		if rule.TargetKey == "" {
			return apierr.New(apierr.ValidationFailed, "target_key is required for model/family")
		}
	case DiscountTargetAll:
		rule.TargetKey = "*"
	default:
		return apierr.New(apierr.ValidationFailed, "target_type must be model, family or all")
	}
	if rule.WorkspaceID < 0 {
		return apierr.New(apierr.ValidationFailed, "workspace_id must be >= 0")
	}
	if rule.DiscountOffPercent.Sign() < 0 || rule.DiscountOffPercent.Cmp(money.DecimalFromInt64(100)) > 0 {
		return apierr.New(apierr.ValidationFailed, "discount_off_percent must be between 0 and 100")
	}
	if rule.DiscountOffPercent.Scale() > 2 {
		return apierr.New(apierr.ValidationFailed, "discount_off_percent supports at most 2 decimal places")
	}
	return uc.repo.Upsert(ctx, rule)
}

// List returns exact-match discount rules for a workspace_id. Pass 0 to list
// the platform-wide defaults.
func (uc *DiscountUsecase) List(ctx context.Context, workspaceID int64) ([]DiscountRule, error) {
	if workspaceID < 0 {
		return nil, apierr.New(apierr.ValidationFailed, "workspace_id must be >= 0")
	}
	return uc.repo.List(ctx, workspaceID)
}

// Delete removes one discount rule. workspace_id 0 deletes a platform default.
func (uc *DiscountUsecase) Delete(ctx context.Context, workspaceID int64, targetType, targetKey string) error {
	targetType = strings.ToLower(strings.TrimSpace(targetType))
	if targetType == DiscountTargetAll {
		targetKey = "*"
	}
	if workspaceID < 0 {
		return apierr.New(apierr.ValidationFailed, "workspace_id must be >= 0")
	}
	return uc.repo.Delete(ctx, workspaceID, targetType, strings.TrimSpace(targetKey))
}

// ResolveDiscount picks the effective discount percent for a model across
// workspace-specific rules AND platform-wide defaults (workspace_id = 0).
//
// Priority is TARGET SPECIFICITY first, WORKSPACE VS GLOBAL as a tie-break
// within each level:
//
//  1. workspace.model(slug)
//  2. global.model(slug)
//  3. workspace.family(family)
//  4. global.family(family)
//  5. workspace.all
//  6. global.all
//  7. 0 (no discount)
//
// Rationale: an operator who set a workspace-specific rule expects it to win
// at that specificity level; a more specific global rule still wins over a
// less specific workspace one because "more specific = more intentional".
// The caller MUST include both workspace rules and global rules in `rules`
// (the data repo does this by default when queried with a real workspace id).
func ResolveDiscount(rules []DiscountRule, m *CatalogModel) money.Decimal {
	var modelWS, modelG, familyWS, familyG, allWS, allG money.Decimal
	var hasModelWS, hasModelG, hasFamilyWS, hasFamilyG, hasAllWS, hasAllG bool
	for _, r := range rules {
		isGlobal := r.WorkspaceID == GlobalDiscountWorkspaceID
		switch r.TargetType {
		case DiscountTargetModel:
			if r.TargetKey != m.Slug {
				continue
			}
			if isGlobal {
				modelG, hasModelG = r.DiscountOffPercent, true
			} else {
				modelWS, hasModelWS = r.DiscountOffPercent, true
			}
		case DiscountTargetFamily:
			if !strings.EqualFold(r.TargetKey, m.Family) {
				continue
			}
			if isGlobal {
				familyG, hasFamilyG = r.DiscountOffPercent, true
			} else {
				familyWS, hasFamilyWS = r.DiscountOffPercent, true
			}
		case DiscountTargetAll:
			if isGlobal {
				allG, hasAllG = r.DiscountOffPercent, true
			} else {
				allWS, hasAllWS = r.DiscountOffPercent, true
			}
		}
	}
	switch {
	case hasModelWS:
		return modelWS
	case hasModelG:
		return modelG
	case hasFamilyWS:
		return familyWS
	case hasFamilyG:
		return familyG
	case hasAllWS:
		return allWS
	case hasAllG:
		return allG
	default:
		return money.ZeroDecimal()
	}
}

// ApplyDiscountToModel returns a shallow COPY of m with its pricing rewritten to
// reflect a discount of p percent — never mutates the shared snapshot pointer.
// The base input/output prices are preserved; discount_off_percent and the
// effective_* fields are set, and every price_items[].price is multiplied by
// the factor. p<=0 returns m unchanged.
func ApplyDiscountToModel(m *CatalogModel, p money.Decimal) *CatalogModel {
	if p.Sign() <= 0 {
		return m
	}
	factor := new(big.Rat).Sub(big.NewRat(1, 1), new(big.Rat).Quo(p.Rat(), big.NewRat(100, 1)))
	if factor.Sign() < 0 {
		factor = new(big.Rat)
	}
	cp := *m // shallow copy; pricing blobs and time-range slice are replaced below
	cp.PricingHeadline = discountHeadline(m.PricingHeadline, factor, p)
	cp.PriceItems = discountPriceItems(m.PriceItems, factor)
	cp.TimeRangePrices = make([]CatalogTimeRangePrice, len(m.TimeRangePrices))
	for i, timeRange := range m.TimeRangePrices {
		cp.TimeRangePrices[i] = timeRange
		cp.TimeRangePrices[i].Weekdays = append([]int(nil), timeRange.Weekdays...)
		cp.TimeRangePrices[i].PricingHeadline = discountHeadline(timeRange.PricingHeadline, factor, p)
		cp.TimeRangePrices[i].PriceItems = discountPriceItems(timeRange.PriceItems, factor)
	}
	return &cp
}

// discountHeadline rewrites the pricing_headline object: keeps base input/output/
// cached/unit prices, sets discount_off_percent and the effective_* variants.
func discountHeadline(raw json.RawMessage, factor *big.Rat, p money.Decimal) json.RawMessage {
	h := map[string]json.RawMessage{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &h)
	}
	h["discount_off_percent"] = decimalJSON(p)
	for source, target := range map[string]string{
		"input_usd_per_1m":        "effective_input_usd_per_1m",
		"output_usd_per_1m":       "effective_output_usd_per_1m",
		"unit_usd":                "effective_unit_usd",
		"cached_input_usd_per_1m": "effective_cached_input_usd_per_1m",
		"cache_write_usd_per_1m":  "effective_cache_write_usd_per_1m",
	} {
		if value, ok := decimalField(h, source); ok {
			if discounted, ok := multiplyDecimal(value, factor); ok {
				h[target] = decimalJSON(discounted)
			}
		}
	}
	out, _ := json.Marshal(h)
	return out
}

// discountPriceItems multiplies each price_items[].price by the factor.
func discountPriceItems(raw json.RawMessage, factor *big.Rat) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var items []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return raw
	}
	for _, it := range items {
		if value, ok := decimalField(it, "price"); ok {
			if discounted, ok := multiplyDecimal(value, factor); ok {
				it["price"] = decimalJSON(discounted)
			}
		}
	}
	out, _ := json.Marshal(items)
	return out
}

func decimalField(values map[string]json.RawMessage, key string) (money.Decimal, bool) {
	raw, ok := values[key]
	if !ok {
		return money.ZeroDecimal(), false
	}
	var value money.Decimal
	if err := json.Unmarshal(raw, &value); err != nil {
		return money.ZeroDecimal(), false
	}
	return value, true
}

func multiplyDecimal(value money.Decimal, factor *big.Rat) (money.Decimal, bool) {
	result, err := money.DecimalFromRat(new(big.Rat).Mul(value.Rat(), factor))
	if err != nil {
		return money.ZeroDecimal(), false
	}
	return result, true
}

func decimalJSON(value money.Decimal) json.RawMessage {
	return json.RawMessage(value.String())
}
