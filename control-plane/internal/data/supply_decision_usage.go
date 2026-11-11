package data

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

// The frozen upstream and budget contract select the strict Decisions schema.
// Legacy native reservations keep their existing parser and pricing contract.
func validateFrozenDecisionUsage(row *SupplyReservation, in *biz.GatewayReportInput) error {
	if row.UpstreamProtocol == nil || *row.UpstreamProtocol != "openai_decisions" {
		return nil
	}
	var contract supplyV2Contract
	if err := json.Unmarshal(row.RequestContract, &contract); err != nil {
		return fmt.Errorf("invalid frozen Decisions contract")
	}
	if contract.BudgetMode != biz.SupplyBudgetDecisionInput {
		return nil
	}
	var usage struct {
		Input        *int64 `json:"input_tokens"`
		Output       *int64 `json:"output_tokens"`
		Total        *int64 `json:"total_tokens"`
		InputDetails *struct {
			Cached *int64 `json:"cached_tokens"`
			Write  *int64 `json:"cache_write_tokens"`
		} `json:"input_tokens_details"`
		OutputDetails *struct {
			Reasoning *int64 `json:"reasoning_tokens"`
		} `json:"output_tokens_details"`
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(in.ProviderUsage, &fields) != nil || !decisionUsageKeys(fields, "input_tokens", "output_tokens", "total_tokens", "input_tokens_details", "output_tokens_details") {
		return fmt.Errorf("unexpected native Decisions usage fields")
	}
	for name, allowed := range map[string][]string{
		"input_tokens_details":  {"cached_tokens", "cache_write_tokens"},
		"output_tokens_details": {"reasoning_tokens"},
	} {
		var details map[string]json.RawMessage
		if json.Unmarshal(fields[name], &details) != nil || !decisionUsageKeys(details, allowed...) {
			return fmt.Errorf("unexpected native Decisions usage detail fields")
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(in.ProviderUsage))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&usage); err != nil {
		return fmt.Errorf("invalid native Decisions usage schema")
	}
	if decoder.Decode(new(any)) != io.EOF || usage.InputDetails == nil || usage.OutputDetails == nil {
		return fmt.Errorf("missing native Decisions usage details")
	}
	for _, count := range []*int64{usage.Input, usage.Output, usage.Total, usage.InputDetails.Cached, usage.InputDetails.Write, usage.OutputDetails.Reasoning} {
		if count == nil || *count < 0 || *count > math.MaxInt32 {
			return fmt.Errorf("missing or out-of-range native Decisions count")
		}
	}
	input, output := *usage.Input, *usage.Output
	cached, write, reasoning := *usage.InputDetails.Cached, *usage.InputDetails.Write, *usage.OutputDetails.Reasoning
	if input+output != *usage.Total || cached+write > input || reasoning > output {
		return fmt.Errorf("inconsistent native Decisions token totals")
	}
	if int64(in.InputTokens) != input-cached-write || int64(in.OutputTokens) != output-reasoning ||
		int64(in.CachedTokens) != cached || int64(in.CacheWriteTokens) != write || int64(in.ReasoningTokens) != reasoning ||
		in.CacheWrite5mTokens != 0 || in.CacheWrite1hTokens != 0 {
		return fmt.Errorf("native Decisions usage differs from normalized counts")
	}
	return nil
}

func decisionUsageKeys(fields map[string]json.RawMessage, allowed ...string) bool {
	if len(fields) != len(allowed) {
		return false
	}
	for _, key := range allowed {
		if _, ok := fields[key]; !ok {
			return false
		}
	}
	return true
}
