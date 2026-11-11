package biz

import "github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"

// SupplyConversionTextV1 identifies Gateway's request-prechecked text adapters.
// Its absence leaves Reserve v2 native-only, even if candidates are supplied.
const SupplyConversionTextV1 = "text-v1"
const SupplyConversionDecisionTextV1 = "decision-text-v1"
const SupplyBudgetDecisionInput = "decision_input"

// ValidateSupplyReserveV2 checks the static ceiling of Gateway's declared
// capabilities without inspecting or inferring the inference request itself.
// Streaming Responses -> Messages, Responses -> Chat, and Messages -> Chat are
// supported; Responses -> Gemini is rejected before any balance hold.
// InputBound must already cover the original and every eligible converted body.
func ValidateSupplyReserveV2(in SupplyReserveInput) error {
	if in.BudgetMode == SupplyBudgetDecisionInput {
		if in.Protocol != "openai_decisions" && in.Protocol != "typesafe_systemone" {
			return apierr.New(apierr.ValidationFailed, "decision_input requires a decision entry protocol")
		}
		if in.Stream || in.InputBound != nil || (in.MaxOutputTokens != nil && *in.MaxOutputTokens != 0) {
			return apierr.New(apierr.ValidationFailed, "decision_input requires a non-stream request and an offer-owned input ceiling")
		}
		if in.ConversionContract != "" && in.ConversionContract != SupplyConversionDecisionTextV1 {
			return apierr.New(apierr.ValidationFailed, "unsupported decision conversion_contract")
		}
		if in.ConversionContract == SupplyConversionDecisionTextV1 && in.PreviousReservationID != "" {
			return apierr.New(apierr.ValidationFailed, "decision conversion retries are unsupported")
		}
		if len(in.CandidateProtocols) == 0 || len(in.CandidateProtocols) > 2 {
			return apierr.New(apierr.ValidationFailed, "decision candidate_protocols must contain one or two protocols")
		}
		if (in.ConversionContract == "" && len(in.CandidateProtocols) != 1) ||
			(in.ConversionContract == SupplyConversionDecisionTextV1 && len(in.CandidateProtocols) != 2) {
			return apierr.New(apierr.ValidationFailed, "decision candidate_protocols do not match conversion_contract")
		}
		foundEntry, hasOpenAI := false, false
		seen := make(map[string]bool, len(in.CandidateProtocols))
		for _, candidate := range in.CandidateProtocols {
			if seen[candidate] || (candidate != "openai_decisions" && candidate != "typesafe_systemone") ||
				(candidate != in.Protocol && in.ConversionContract != SupplyConversionDecisionTextV1) {
				return apierr.New(apierr.ValidationFailed, "unsupported decision candidate protocol")
			}
			seen[candidate] = true
			foundEntry = foundEntry || candidate == in.Protocol
			hasOpenAI = hasOpenAI || candidate == "openai_decisions"
		}
		if !foundEntry {
			return apierr.New(apierr.ValidationFailed, "decision candidate_protocols must include the entry protocol")
		}
		if (hasOpenAI && in.CacheWriteTTL != "30m") || (!hasOpenAI && in.CacheWriteTTL != "") {
			return apierr.New(apierr.ValidationFailed, "decision cache-write contract does not match candidate protocols")
		}
		return nil
	}
	if in.BudgetMode != "" {
		return apierr.New(apierr.ValidationFailed, "unsupported budget_mode")
	}
	if in.Protocol == "openai_decisions" {
		if in.CacheWriteTTL != "30m" {
			return apierr.New(apierr.ValidationFailed, "Decisions cache_write_ttl must be 30m")
		}
		if in.ConversionContract != "" {
			return apierr.New(apierr.ValidationFailed, "Decisions does not support conversion_contract")
		}
	} else if in.CacheWriteTTL != "" {
		return apierr.New(apierr.ValidationFailed, "cache_write_ttl is only supported for Decisions")
	}
	if in.ConversionContract != "" && in.ConversionContract != SupplyConversionTextV1 {
		return apierr.New(apierr.ValidationFailed, "unsupported conversion_contract")
	}
	if len(in.CandidateProtocols) == 0 || len(in.CandidateProtocols) > 7 {
		return apierr.New(apierr.ValidationFailed, "candidate_protocols must contain 1 to 7 protocols")
	}
	if err := validateExposedProtocols(in.CandidateProtocols); err != nil {
		return err
	}
	if !isNativeSupplyProtocol(in.Protocol) {
		return apierr.New(apierr.ValidationFailed, "unsupported entry protocol")
	}
	found := false
	for _, candidate := range in.CandidateProtocols {
		if candidate == in.Protocol {
			found = true
		} else if !SupplyTextConversionAllowed(in.Protocol, candidate, in.Stream) {
			return apierr.New(apierr.ValidationFailed, "unsupported candidate protocol conversion")
		}
	}
	if !found {
		return apierr.New(apierr.ValidationFailed, "candidate_protocols must include the entry protocol")
	}
	if in.InputBound == nil || *in.InputBound < 0 || (in.MaxOutputTokens != nil && *in.MaxOutputTokens <= 0) {
		return apierr.New(apierr.ValidationFailed, "non-negative input_bound and positive or omitted max_output_tokens are required")
	}
	return nil
}

// SupplyDecisionConversionAllowed admits only the two non-stream decision text
// edges; request-level field conversion remains Gateway's responsibility.
func SupplyDecisionConversionAllowed(entry, upstream string) bool {
	return entry != upstream &&
		((entry == "openai_decisions" && upstream == "typesafe_systemone") ||
			(entry == "typesafe_systemone" && upstream == "openai_decisions"))
}

// SupplyTextConversionAllowed is the static text-v1 edge ceiling shared by
// dispatch validation and explicitly configured model discovery. A true result
// does not establish that a particular request's fields can be converted.
func SupplyTextConversionAllowed(entry, upstream string, stream bool) bool {
	switch entry {
	case "openai_responses":
		return upstream == "anthropic_messages" || upstream == "openai_chat_completions"
	case "anthropic_messages":
		return upstream == "openai_chat_completions"
	default:
		return false
	}
}
