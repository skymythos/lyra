package data

import (
	"bytes"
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

func reservationHasTTLWriteContract(row *SupplyReservation) bool {
	if row == nil || row.ContractVersion != 2 || row.UpstreamProtocol == nil || row.CacheWritePricingContract != "ttl_split_v1" {
		return false
	}
	switch *row.UpstreamProtocol {
	case "anthropic_messages":
		return row.CacheWrite5mPrice != nil && row.CacheWrite1hPrice != nil && row.EmployeeCacheWrite5mPrice != nil && row.EmployeeCacheWrite1hPrice != nil
	case "openai_responses":
		return row.CacheWrite30mPrice != nil && row.CacheWrite12hPrice != nil && row.EmployeeCacheWrite30mPrice != nil && row.EmployeeCacheWrite12hPrice != nil
	default:
		return false
	}
}

func reservationCanPriceWrite(row *SupplyReservation) bool {
	return reservationHasFlatWriteContract(row) || reservationHasTTLWriteContract(row) ||
		(reservationHasDecisionsWriteContract(row) && row.CacheWritePrice != nil && row.EmployeeCacheWritePrice != nil)
}

func nativeTTLInt(object map[string]json.RawMessage, key string) (int64, bool) {
	raw, ok := object[key]
	if !ok {
		return 0, false
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return 0, false
	}
	var value int64
	if json.Unmarshal(raw, &value) != nil || value < 0 {
		return 0, false
	}
	return value, true
}

func validateNativeTTLWriteUsage(row *SupplyReservation, in biz.SupplySettleInput) error {
	if row == nil || row.CacheWritePricingContract != "ttl_split_v1" {
		return nil
	}
	if !reservationHasTTLWriteContract(row) {
		return fmt.Errorf("incomplete frozen TTL cache-write contract")
	}
	if in.CacheWriteTokens < 0 || in.CacheWrite5mTokens < 0 || in.CacheWrite1hTokens < 0 || in.CacheWrite30mTokens < 0 || in.CacheWrite12hTokens < 0 {
		return fmt.Errorf("negative cache-write usage")
	}
	var usage map[string]json.RawMessage
	if len(in.ProviderUsage) > 0 && json.Unmarshal(in.ProviderUsage, &usage) != nil {
		return fmt.Errorf("invalid native TTL usage")
	}
	if len(in.ProviderUsage) > 0 && usage == nil {
		return fmt.Errorf("native TTL usage must be an object")
	}
	if *row.UpstreamProtocol == "anthropic_messages" {
		if _, found := usage["cache_creation_input_1h_tokens"]; found {
			return fmt.Errorf("legacy Messages cache-write alias is ambiguous")
		}
		if in.CacheWriteTokens != 0 || in.CacheWrite30mTokens != 0 || in.CacheWrite12hTokens != 0 {
			return fmt.Errorf("unexpected OpenAI cache-write usage for Messages")
		}
		rawTotal, ok := nativeTTLInt(usage, "cache_creation_input_tokens")
		if _, found := usage["cache_creation_input_tokens"]; found && !ok {
			return fmt.Errorf("invalid native cache-write total")
		}
		if !ok && (in.CacheWrite5mTokens != 0 || in.CacheWrite1hTokens != 0) {
			return fmt.Errorf("missing native cache-write total")
		}
		var buckets map[string]json.RawMessage
		if raw, found := usage["cache_creation"]; found && json.Unmarshal(raw, &buckets) != nil {
			return fmt.Errorf("invalid native cache_creation")
		}
		for key := range buckets {
			if key != "ephemeral_5m_input_tokens" && key != "ephemeral_1h_input_tokens" {
				return fmt.Errorf("unknown Messages TTL bucket %q", key)
			}
		}
		five, fiveOK := nativeTTLInt(buckets, "ephemeral_5m_input_tokens")
		hour, hourOK := nativeTTLInt(buckets, "ephemeral_1h_input_tokens")
		if _, found := buckets["ephemeral_5m_input_tokens"]; found && !fiveOK {
			return fmt.Errorf("invalid Messages 5m bucket")
		}
		if _, found := buckets["ephemeral_1h_input_tokens"]; found && !hourOK {
			return fmt.Errorf("invalid Messages 1h bucket")
		}
		if rawTotal > 0 && (!fiveOK || !hourOK) {
			return fmt.Errorf("missing Messages TTL buckets")
		}
		if (fiveOK || hourOK) && (!fiveOK || !hourOK || five > rawTotal || hour != rawTotal-five) {
			return fmt.Errorf("Messages TTL buckets differ from native total")
		}
		if five != in.CacheWrite5mTokens || hour != in.CacheWrite1hTokens {
			return fmt.Errorf("Messages TTL buckets differ from normalized usage")
		}
		return nil
	}
	if in.CacheWrite5mTokens != 0 || in.CacheWrite1hTokens != 0 {
		return fmt.Errorf("unexpected Messages cache-write usage for Responses")
	}
	for _, alias := range []string{"prompt_tokens", "prompt_tokens_details", "input_token_details", "completion_tokens", "completion_tokens_details", "output_token_details"} {
		if _, found := usage[alias]; found {
			return fmt.Errorf("ambiguous Responses usage dialect")
		}
	}
	var details map[string]json.RawMessage
	if raw, found := usage["input_tokens_details"]; found && json.Unmarshal(raw, &details) != nil {
		return fmt.Errorf("invalid Responses input token details")
	}
	total, totalOK := nativeTTLInt(details, "cache_write_tokens")
	if _, found := details["cache_write_tokens"]; found && !totalOK {
		return fmt.Errorf("invalid native cache-write total")
	}
	if !totalOK && in.CacheWriteTokens != 0 {
		return fmt.Errorf("missing native cache-write total")
	}
	var buckets map[string]json.RawMessage
	if raw, found := details["cache_write_tokens_details"]; found && json.Unmarshal(raw, &buckets) != nil {
		return fmt.Errorf("invalid Responses TTL details")
	}
	for key := range buckets {
		if key != "ttl_30m_tokens" && key != "ttl_12h_tokens" {
			return fmt.Errorf("unknown Responses TTL bucket %q", key)
		}
	}
	thirty, thirtyOK := nativeTTLInt(buckets, "ttl_30m_tokens")
	twelve, twelveOK := nativeTTLInt(buckets, "ttl_12h_tokens")
	if _, found := buckets["ttl_30m_tokens"]; found && !thirtyOK {
		return fmt.Errorf("invalid Responses 30m bucket")
	}
	if _, found := buckets["ttl_12h_tokens"]; found && !twelveOK {
		return fmt.Errorf("invalid Responses 12h bucket")
	}
	if total > 0 && (!thirtyOK || !twelveOK) {
		return fmt.Errorf("missing Responses TTL buckets")
	}
	if (thirtyOK || twelveOK) && (!thirtyOK || !twelveOK || thirty > total || twelve != total-thirty) {
		return fmt.Errorf("Responses TTL buckets differ from native total")
	}
	if total != in.CacheWriteTokens || thirty != in.CacheWrite30mTokens || twelve != in.CacheWrite12hTokens {
		return fmt.Errorf("Responses TTL buckets differ from normalized usage")
	}
	return nil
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
