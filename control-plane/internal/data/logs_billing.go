package data

import (
	"context"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/shopspring/decimal"
)

const lyraSettlementProjection = `
	model_slug, protocol, contract_version, entry_protocol, upstream_protocol, request_contract,
	cache_write_pricing_contract, employee_input_price, employee_output_price, employee_cached_input_price,
	employee_cache_write_price, employee_cache_write_flat_price, employee_cache_write_5m_price,
	employee_cache_write_1h_price, employee_cache_write_30m_price, employee_cache_write_12h_price,
	employee_settled_amount`

func (r *logsRepo) lyraSettlementBilling(ctx context.Context, usage *logRow) (*biz.BillingBreakdown, error) {
	if usage.LyraExecutionID == nil || *usage.LyraExecutionID == "" ||
		(usage.LyraParentRequestID != nil && *usage.LyraParentRequestID == usage.RequestID) ||
		!usage.Settled || usage.BillingStatus != "settled" {
		return nil, nil
	}

	var rows []SupplyReservation
	err := r.data.analyticsDB().WithContext(ctx).Model(&SupplyReservation{}).
		Select(lyraSettlementProjection).
		Where("api_key_id = ? AND request_id = ? AND status = 'settled'", usage.APIKeyID, usage.RequestID).
		Limit(2).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	if len(rows) != 1 || rows[0].ModelSlug != usage.Model || rows[0].Protocol != usage.Family {
		return nil, nil
	}
	return lyraSettlementBreakdown(usage, &rows[0]), nil
}

type lyraSettlementLine struct {
	itemID            string
	quantity          int
	price             *money.Decimal
	separatelySettled bool
}

func lyraSettlementBreakdown(usage *logRow, reservation *SupplyReservation) *biz.BillingBreakdown {
	if reservation.EmployeeSettledAmount == nil || (reservation.ContractVersion != 1 && reservation.ContractVersion != 2) {
		return nil
	}
	charge, err := decimal.NewFromString(usage.CostUSD)
	if err != nil || charge.IsNegative() || !charge.Equal(decimal.RequireFromString(reservation.EmployeeSettledAmount.String())) {
		return nil
	}
	cacheLines, ok := lyraSettlementCacheLines(usage, reservation)
	if !ok {
		return nil
	}
	lines := append([]lyraSettlementLine{
		{itemID: "input", quantity: usage.InputTokens, price: &reservation.EmployeeInputPrice},
		{itemID: "output", quantity: usage.OutputTokens, price: &reservation.EmployeeOutputPrice},
		{itemID: "cached_input", quantity: usage.CachedTokens, price: &reservation.EmployeeCachedInputPrice},
		{itemID: "reasoning", quantity: usage.ReasoningTokens, price: &reservation.EmployeeOutputPrice},
	}, cacheLines...)
	items := make([]biz.BillingLineItem, 0, len(lines))
	million := decimal.NewFromInt(1_000_000)
	ordinaryPriceTimesTokens, ordinaryCost, total := decimal.Zero, decimal.Zero, decimal.Zero
	for _, line := range lines {
		if line.quantity == 0 {
			continue
		}
		if line.quantity < 0 || line.price == nil || line.price.Sign() < 0 {
			return nil
		}
		priceTimesTokens := decimal.RequireFromString(line.price.String()).Mul(decimal.NewFromInt(int64(line.quantity)))
		var lineCost decimal.Decimal
		if line.separatelySettled {
			lineCost = priceTimesTokens.Div(million)
		} else {
			ordinaryPriceTimesTokens = ordinaryPriceTimesTokens.Add(priceTimesTokens)
			newOrdinaryCost := ordinaryPriceTimesTokens.Div(million)
			lineCost = newOrdinaryCost.Sub(ordinaryCost)
			ordinaryCost = newOrdinaryCost
		}
		total = total.Add(lineCost)
		amount := lineCost.InexactFloat64()
		items = append(items, biz.BillingLineItem{
			ItemID:                 line.itemID,
			Quantity:               line.quantity,
			Unit:                   "tokens",
			PriceUnit:              "1M_tokens",
			UnitPriceUSDPer1M:      line.price.Float64(),
			UnitPriceUSDPer1MExact: line.price.String(),
			OriginalCostUSD:        amount,
			OriginalCostUSDExact:   lineCost.String(),
			CostUSD:                amount,
			CostUSDExact:           lineCost.String(),
		})
	}
	if len(items) == 0 || !total.Equal(charge) {
		return nil
	}
	return &biz.BillingBreakdown{
		Currency:             "USD",
		Mode:                 "lyra_settlement",
		OriginalCostUSD:      charge.InexactFloat64(),
		OriginalCostUSDExact: charge.String(),
		SubtotalUSD:          charge.InexactFloat64(),
		SubtotalUSDExact:     charge.String(),
		ChargedCostUSD:       charge.InexactFloat64(),
		ChargedCostUSDExact:  charge.String(),
		Items:                items,
	}
}

func lyraSettlementCacheLines(usage *logRow, reservation *SupplyReservation) ([]lyraSettlementLine, bool) {
	write, write30m, write12h := usage.CacheWriteTokens, usage.CacheWrite30mTokens, usage.CacheWrite12hTokens
	if write < 0 || write30m < 0 || write12h < 0 || write30m > write || write12h > write-write30m {
		return nil, false
	}
	switch reservation.CacheWritePricingContract {
	case "ttl_split_v1":
		if reservation.ContractVersion != 2 || reservation.UpstreamProtocol == nil {
			return nil, false
		}
		switch *reservation.UpstreamProtocol {
		case "anthropic_messages":
			return []lyraSettlementLine{
				{itemID: "cache_write_5m", quantity: usage.CacheWrite5mTokens, price: reservation.EmployeeCacheWrite5mPrice, separatelySettled: true},
				{itemID: "cache_write_1h", quantity: usage.CacheWrite1hTokens, price: reservation.EmployeeCacheWrite1hPrice, separatelySettled: true},
			}, write == 0 && reservation.EmployeeCacheWrite5mPrice != nil && reservation.EmployeeCacheWrite1hPrice != nil
		case "openai_responses":
			ok := usage.CacheWrite5mTokens == 0 && usage.CacheWrite1hTokens == 0 && write12h == write-write30m &&
				reservation.EmployeeCacheWrite30mPrice != nil && reservation.EmployeeCacheWrite12hPrice != nil
			return []lyraSettlementLine{
				{itemID: "cache_write_30m", quantity: write30m, price: reservation.EmployeeCacheWrite30mPrice, separatelySettled: true},
				{itemID: "cache_write_12h", quantity: write12h, price: reservation.EmployeeCacheWrite12hPrice, separatelySettled: true},
			}, ok
		}
	case "flat_total_v1":
		ok := reservation.ContractVersion == 2 && reservation.UpstreamProtocol != nil && *reservation.UpstreamProtocol == "openai_chat_completions" &&
			reservation.EmployeeCacheWriteFlatPrice != nil && usage.CacheWrite5mTokens == 0 && usage.CacheWrite1hTokens == 0
		return []lyraSettlementLine{
			{itemID: "cache_write", quantity: write, price: reservation.EmployeeCacheWriteFlatPrice, separatelySettled: true},
		}, ok
	case "":
		if write == 0 {
			return []lyraSettlementLine{
				{itemID: "cache_write_5m", quantity: usage.CacheWrite5mTokens, price: &reservation.EmployeeInputPrice},
				{itemID: "cache_write_1h", quantity: usage.CacheWrite1hTokens, price: &reservation.EmployeeInputPrice},
			}, true
		}
		ok := reservationHasDecisionsWriteContract(reservation) && reservation.EmployeeCacheWritePrice != nil &&
			usage.CacheWrite5mTokens == 0 && usage.CacheWrite1hTokens == 0 && write12h == 0 && (write30m == 0 || write30m == write)
		return []lyraSettlementLine{
			{itemID: "cache_write_30m", quantity: write, price: reservation.EmployeeCacheWritePrice, separatelySettled: true},
		}, ok
	}
	return nil, false
}
