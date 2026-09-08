package biz

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/shopspring/decimal"
)

const (
	WebSearchPriceUSDExact = "10"
	WebSearchPriceUnit     = "1K_calls"
)

// ManagedToolCharge is the customer charge derived by Platform from Gateway's
// bounded execution facts and a Platform-owned pricing snapshot.
type ManagedToolCharge struct {
	SuccessfulCalls int64
	AmountUSD       string
	Billing         *BillingBreakdown
}

type managedToolPricingSnapshot struct {
	Version           int    `json:"version"`
	ToolType          string `json:"tool_type"`
	UnitPriceUSDExact string `json:"unit_price_usd_exact"`
	PriceUnit         string `json:"price_unit"`
	PricingType       string `json:"pricing_type"`
}

func currentManagedToolPricingSnapshot() (json.RawMessage, error) {
	return json.Marshal(managedToolPricingSnapshot{
		Version: 1, ToolType: "web_search", UnitPriceUSDExact: WebSearchPriceUSDExact,
		PriceUnit: WebSearchPriceUnit, PricingType: "platform_fixed",
	})
}

func managedToolChargeFromSnapshot(successfulCalls int64, raw json.RawMessage) (ManagedToolCharge, error) {
	if successfulCalls <= 0 {
		return ManagedToolCharge{AmountUSD: "0"}, nil
	}
	var snapshot managedToolPricingSnapshot
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if len(raw) == 0 || decoder.Decode(&snapshot) != nil || decoder.Decode(&struct{}{}) != io.EOF || snapshot.Version != 1 || snapshot.ToolType != "web_search" ||
		snapshot.PriceUnit != WebSearchPriceUnit || snapshot.PricingType != "platform_fixed" {
		return ManagedToolCharge{}, fmt.Errorf("stored tool pricing snapshot is invalid")
	}
	price, err := billingDecimal(snapshot.UnitPriceUSDExact)
	if err != nil || !price.IsPositive() {
		return ManagedToolCharge{}, fmt.Errorf("stored tool unit price is invalid")
	}
	amount := price.Mul(decimal.NewFromInt(successfulCalls)).Div(decimal.NewFromInt(1000)).Round(18)
	amountFloat, _ := amount.Float64()
	unitPriceFloat, _ := price.Float64()
	return ManagedToolCharge{
		SuccessfulCalls: successfulCalls,
		AmountUSD:       amount.String(),
		Billing: &BillingBreakdown{
			Currency: "USD", OriginalCostUSD: amountFloat, SubtotalUSD: amountFloat, ChargedCostUSD: amountFloat,
			OriginalCostUSDExact: amount.String(), SubtotalUSDExact: amount.String(), ChargedCostUSDExact: amount.String(),
			Items: []BillingLineItem{{
				ItemID: "web_search", Quantity: int(successfulCalls), Unit: "calls", PriceUnit: snapshot.PriceUnit,
				PricingType: snapshot.PricingType, UnitPriceUSD: unitPriceFloat, UnitPriceUSDExact: snapshot.UnitPriceUSDExact,
				OriginalCostUSD: amountFloat, CostUSD: amountFloat, OriginalCostUSDExact: amount.String(), CostUSDExact: amount.String(),
			}},
		},
	}, nil
}

// applyManagedToolBilling normalizes the independent managed-tool charge from
// the canonical Gateway facts. Re-deriving at outbox consumption time keeps
// rolling upgrades safe: events written by an older Platform may contain
// tool_facts without the newer charge-intent fields.
func applyManagedToolBilling(in *GatewayReportInput) error {
	charge, err := managedToolCharge(in.ToolFacts)
	if err != nil {
		return err
	}
	if in.ReportSchemaVersion >= 3 {
		hasPricingSnapshot := len(in.ToolPricingSnapshot) != 0 && !jsonNull(in.ToolPricingSnapshot)
		if charge.SuccessfulCalls == 0 {
			if in.ToolSuccessfulCalls != 0 || hasPricingSnapshot || in.ToolBillingStatus == "settled" || in.ToolBillingStatus == "waiting_bill" {
				return fmt.Errorf("tool billing state does not match tool_facts")
			}
			in.ToolPricingSnapshot = nil
			in.ToolBillingStatus = "not_applicable"
			return nil
		}
		if in.ToolSuccessfulCalls != 0 && in.ToolSuccessfulCalls != charge.SuccessfulCalls {
			return fmt.Errorf("tool successful calls do not match tool_facts")
		}
		if !hasPricingSnapshot {
			in.ToolPricingSnapshot, err = currentManagedToolPricingSnapshot()
			if err != nil {
				return err
			}
		}
		if _, err := managedToolChargeFromSnapshot(charge.SuccessfulCalls, in.ToolPricingSnapshot); err != nil {
			return err
		}
		if in.ToolBillingStatus != "" && in.ToolBillingStatus != "waiting_bill" {
			return fmt.Errorf("tool billing status does not match v3 tool_facts")
		}
		for field, raw := range map[string]string{"tool_original_cost_usd": in.ToolOriginalCostUSD, "tool_cost_usd": in.ToolCostUSD, "original_cost_usd": in.OriginalCostUSD, "cost_usd": in.CostUSD} {
			if raw != "" && raw != "0" {
				return fmt.Errorf("%s must remain zero before MQ settlement", field)
			}
		}
		if in.ToolBilling != nil || in.Billing != nil || in.CostUsdCents != 0 || in.OriginalCostUsdCents != nil {
			return fmt.Errorf("v3 billing amount must remain empty before MQ settlement")
		}
		in.ToolSuccessfulCalls = charge.SuccessfulCalls
		in.ToolOriginalCostUSD = "0"
		in.ToolCostUSD = "0"
		in.ToolBillingStatus = "waiting_bill"
		in.OriginalCostUSD = "0"
		in.CostUSD = "0"
		return nil
	}
	if !in.OK {
		charge = ManagedToolCharge{AmountUSD: "0"}
	}
	if charge.SuccessfulCalls == 0 {
		if in.ToolSuccessfulCalls != 0 || in.ToolBillingStatus == "settled" {
			return fmt.Errorf("tool billing charge does not match tool_facts")
		}
		if in.ToolBillingStatus == "" {
			in.ToolBillingStatus = "not_applicable"
		}
		return nil
	}
	if in.ToolSuccessfulCalls != 0 && in.ToolSuccessfulCalls != charge.SuccessfulCalls {
		return fmt.Errorf("tool successful calls do not match tool_facts")
	}
	for field, raw := range map[string]string{
		"tool_original_cost_usd": in.ToolOriginalCostUSD,
		"tool_cost_usd":          in.ToolCostUSD,
		"original_cost_usd":      in.OriginalCostUSD,
		"cost_usd":               in.CostUSD,
	} {
		if raw == "" {
			continue
		}
		actual, parseErr := decimal.NewFromString(raw)
		expected, _ := decimal.NewFromString(charge.AmountUSD)
		if parseErr != nil || !actual.Equal(expected) {
			return fmt.Errorf("%s does not match tool_facts", field)
		}
	}
	if in.ToolBillingStatus != "" && in.ToolBillingStatus != "settled" {
		return fmt.Errorf("tool billing status does not match tool_facts")
	}
	if in.CostUsdCents != 0 && in.CostUsdCents != charge.SuccessfulCalls {
		return fmt.Errorf("cost_usd_cents does not match tool_facts")
	}
	if in.OriginalCostUsdCents != nil && *in.OriginalCostUsdCents != charge.SuccessfulCalls {
		return fmt.Errorf("original_cost_usd_cents does not match tool_facts")
	}

	originalCents := charge.SuccessfulCalls
	in.ToolSuccessfulCalls = charge.SuccessfulCalls
	in.ToolOriginalCostUSD = charge.AmountUSD
	in.ToolCostUSD = charge.AmountUSD
	in.ToolBillingStatus = "settled"
	in.ToolBilling = charge.Billing
	in.OriginalCostUsdCents = &originalCents
	in.CostUsdCents = charge.SuccessfulCalls
	in.OriginalCostUSD = charge.AmountUSD
	in.CostUSD = charge.AmountUSD
	in.Billing = charge.Billing
	return nil
}

func managedToolCharge(raw json.RawMessage) (ManagedToolCharge, error) {
	canonical, err := canonicalGatewayToolFacts(raw)
	if err != nil {
		return ManagedToolCharge{}, fmt.Errorf("stored tool_facts are invalid: %w", err)
	}
	if len(canonical) == 0 {
		return ManagedToolCharge{AmountUSD: "0"}, nil
	}
	var facts gatewayToolFacts
	if err := json.Unmarshal(canonical, &facts); err != nil {
		return ManagedToolCharge{}, fmt.Errorf("decode stored tool_facts: %w", err)
	}
	var successful int64
	for _, entry := range facts.Entries {
		if entry.ToolType != "web_search" {
			continue
		}
		for _, provider := range entry.ProviderAttempts {
			successful += int64(provider.SucceededCount)
		}
	}
	price, _ := decimal.NewFromString(WebSearchPriceUSDExact)
	amount := price.Mul(decimal.NewFromInt(successful)).Div(decimal.NewFromInt(1000)).Round(18)
	if successful == 0 {
		return ManagedToolCharge{AmountUSD: "0"}, nil
	}
	amountFloat, _ := amount.Float64()
	return ManagedToolCharge{
		SuccessfulCalls: successful,
		AmountUSD:       amount.String(),
		Billing: &BillingBreakdown{
			Currency:             "USD",
			OriginalCostUSD:      amountFloat,
			SubtotalUSD:          amountFloat,
			ChargedCostUSD:       amountFloat,
			OriginalCostUSDExact: amount.String(),
			SubtotalUSDExact:     amount.String(),
			ChargedCostUSDExact:  amount.String(),
			Items: []BillingLineItem{{
				ItemID:               "web_search",
				Quantity:             int(successful),
				Unit:                 "calls",
				PriceUnit:            WebSearchPriceUnit,
				PricingType:          "platform_fixed",
				UnitPriceUSD:         10,
				UnitPriceUSDExact:    WebSearchPriceUSDExact,
				OriginalCostUSD:      amountFloat,
				CostUSD:              amountFloat,
				OriginalCostUSDExact: amount.String(),
				CostUSDExact:         amount.String(),
			}},
		},
	}, nil
}
