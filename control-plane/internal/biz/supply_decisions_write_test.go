package biz

import "testing"

func TestReserveV2RequiresExplicitDecisions30mContract(t *testing.T) {
	bound := int64(100)
	base := SupplyReserveInput{ContractVersion: 2, Protocol: "openai_decisions", CandidateProtocols: []string{"openai_decisions"}, InputBound: &bound}
	if err := ValidateSupplyReserveV2(base); err == nil {
		t.Fatal("Decisions without explicit cache TTL was accepted")
	}
	base.CacheWriteTTL = "12h"
	if err := ValidateSupplyReserveV2(base); err == nil {
		t.Fatal("unsupported Decisions 12h TTL was accepted")
	}
	base.CacheWriteTTL = "30m"
	base.ConversionContract = SupplyConversionTextV1
	if err := ValidateSupplyReserveV2(base); err == nil {
		t.Fatal("Decisions accepted a text conversion contract")
	}
	base.Protocol = "openai_responses"
	base.CandidateProtocols = []string{"openai_responses"}
	base.CacheWriteTTL = "30m"
	if err := ValidateSupplyReserveV2(base); err == nil {
		t.Fatal("Responses was allowed to impersonate a Decisions write contract")
	}
}
