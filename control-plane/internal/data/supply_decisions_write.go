package data

import (
	"encoding/json"
	"fmt"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

// reservationHasDecisionsWriteContract accepts only the currently priced
// Decisions 30m cache-write contract frozen for the actual upstream at reserve.
func reservationHasDecisionsWriteContract(row *SupplyReservation) bool {
	if row == nil || row.ContractVersion != 2 || row.EntryProtocol == nil ||
		row.UpstreamProtocol == nil || *row.UpstreamProtocol != "openai_decisions" {
		return false
	}
	var contract supplyV2Contract
	if json.Unmarshal(row.RequestContract, &contract) != nil || contract.CacheWriteTTL != "30m" {
		return false
	}
	if *row.EntryProtocol == "openai_decisions" && contract.Conversion == "" {
		return true
	}
	return contract.BudgetMode == biz.SupplyBudgetDecisionInput &&
		contract.Conversion == biz.SupplyConversionDecisionTextV1 &&
		(*row.EntryProtocol == "typesafe_systemone" || *row.EntryProtocol == "openai_decisions")
}

func reservationHasFlatWriteContract(row *SupplyReservation) bool {
	return row != nil && row.ContractVersion == 2 && row.UpstreamProtocol != nil &&
		*row.UpstreamProtocol == "openai_chat_completions" && row.CacheWritePricingContract == "flat_total_v1" &&
		row.CacheWriteFlatPrice != nil && row.EmployeeCacheWriteFlatPrice != nil
}

func reservationCanPriceWrite(row *SupplyReservation) bool {
	return reservationHasFlatWriteContract(row) ||
		(reservationHasDecisionsWriteContract(row) && row.CacheWritePrice != nil && row.EmployeeCacheWritePrice != nil)
}

func validateNativeDecisionsWriteUsage(raw json.RawMessage, normalized int) error {
	if len(raw) == 0 {
		return nil
	}
	var usage map[string]json.RawMessage
	if err := json.Unmarshal(raw, &usage); err != nil {
		return fmt.Errorf("invalid provider usage: %w", err)
	}
	for _, detailName := range []string{"input_tokens_details", "prompt_tokens_details"} {
		if len(usage[detailName]) == 0 {
			continue
		}
		var details map[string]json.RawMessage
		if err := json.Unmarshal(usage[detailName], &details); err != nil {
			return fmt.Errorf("invalid input token details: %w", err)
		}
		if rawTotal, ok := details["cache_write_tokens"]; ok {
			var total int64
			if err := json.Unmarshal(rawTotal, &total); err != nil || total < 0 || total != int64(normalized) {
				return fmt.Errorf("native cache-write count differs from normalized usage")
			}
		}
		if rawBuckets, ok := details["cache_write_tokens_details"]; ok {
			var buckets map[string]json.RawMessage
			if err := json.Unmarshal(rawBuckets, &buckets); err != nil {
				return fmt.Errorf("invalid cache-write TTL details: %w", err)
			}
			var thirty, twelve int64
			for key := range buckets {
				if key != "ttl_30m_tokens" && key != "ttl_12h_tokens" {
					return fmt.Errorf("unknown cache-write TTL bucket %q", key)
				}
			}
			if value, ok := buckets["ttl_30m_tokens"]; ok {
				if err := json.Unmarshal(value, &thirty); err != nil || thirty < 0 {
					return fmt.Errorf("invalid 30m cache-write usage")
				}
			}
			if value, ok := buckets["ttl_12h_tokens"]; ok {
				if err := json.Unmarshal(value, &twelve); err != nil || twelve < 0 {
					return fmt.Errorf("invalid 12h cache-write usage")
				}
			}
			if twelve > 0 || thirty != int64(normalized) {
				return fmt.Errorf("cache-write TTL usage is outside the frozen Decisions 30m contract")
			}
		}
	}
	return nil
}
