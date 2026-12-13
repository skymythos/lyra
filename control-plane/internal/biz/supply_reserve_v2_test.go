package biz

import (
	"context"
	"testing"
)

func TestDecisionInputContractRequiresNativeOfferOwnedBudget(t *testing.T) {
	for _, entry := range []string{"openai_decisions", "typesafe_systemone"} {
		base := SupplyReserveInput{ContractVersion: 2, BudgetMode: SupplyBudgetDecisionInput, Protocol: entry, CandidateProtocols: []string{entry}}
		if entry == "openai_decisions" {
			base.CacheWriteTTL = "30m"
		}
		if err := ValidateSupplyReserveV2(base); err != nil {
			t.Fatalf("native %s contract: %v", entry, err)
		}
		bad := base
		bound := int64(100)
		bad.InputBound = &bound
		if ValidateSupplyReserveV2(bad) == nil {
			t.Fatal("client input_bound was accepted as provider budget")
		}
		bad = base
		bad.CandidateProtocols = []string{entry, "openai_responses"}
		if ValidateSupplyReserveV2(bad) == nil {
			t.Fatal("decision conversion was admitted before Gateway preflight")
		}
		bad = base
		bad.BudgetMode = ""
		if ValidateSupplyReserveV2(bad) == nil {
			t.Fatal("decision request without budget_mode was admitted")
		}
	}
}

func TestDecisionTextConversionContract(t *testing.T) {
	for _, entry := range []string{"openai_decisions", "typesafe_systemone"} {
		other := "openai_decisions"
		if entry == other {
			other = "typesafe_systemone"
		}
		base := SupplyReserveInput{ContractVersion: 2, BudgetMode: SupplyBudgetDecisionInput, Protocol: entry,
			CandidateProtocols: []string{entry, other}, ConversionContract: SupplyConversionDecisionTextV1, CacheWriteTTL: "30m"}
		if err := ValidateSupplyReserveV2(base); err != nil {
			t.Fatalf("%s to %s: %v", entry, other, err)
		}
		for _, tc := range []struct {
			name   string
			mutate func(*SupplyReserveInput)
		}{
			{"stream", func(in *SupplyReserveInput) { in.Stream = true }},
			{"missing TTL", func(in *SupplyReserveInput) { in.CacheWriteTTL = "" }},
			{"duplicate", func(in *SupplyReserveInput) { in.CandidateProtocols = []string{entry, entry} }},
			{"unrelated", func(in *SupplyReserveInput) { in.CandidateProtocols = []string{entry, "openai_responses"} }},
			{"missing entry", func(in *SupplyReserveInput) { in.CandidateProtocols = []string{other} }},
			{"native contract", func(in *SupplyReserveInput) { in.ConversionContract = "" }},
			{"retry", func(in *SupplyReserveInput) { in.PreviousReservationID = "00000000-0000-0000-0000-000000000001" }},
		} {
			t.Run(entry+"/"+tc.name, func(t *testing.T) {
				input := base
				tc.mutate(&input)
				if err := ValidateSupplyReserveV2(input); err == nil {
					t.Fatal("invalid decision conversion was admitted")
				}
			})
		}
	}
}

func TestReserveV2ValidatesCandidateContract(t *testing.T) {
	repo := &supplyRepoProbe{}
	uc := NewSupplyUsecase(repo, nil, nil, nil)
	input, output := int64(10), int64(20)
	base := SupplyReserveInput{ContractVersion: 2, APIKeyID: 1, RequestID: "00000000-0000-0000-0000-000000000001", Model: "m", Protocol: "openai_responses", CandidateProtocols: []string{"openai_responses"}, InputBound: &input, MaxOutputTokens: &output}
	for _, tc := range []struct {
		name   string
		modify func(*SupplyReserveInput)
		valid  bool
	}{
		{"native", func(*SupplyReserveInput) {}, true},
		{"converted responses", func(v *SupplyReserveInput) {
			v.CandidateProtocols = []string{"openai_responses", "anthropic_messages", "openai_chat_completions"}
			v.ConversionContract = SupplyConversionTextV1
		}, true},
		{"converted streaming responses", func(v *SupplyReserveInput) {
			v.CandidateProtocols = []string{"openai_responses", "anthropic_messages", "openai_chat_completions"}
			v.ConversionContract, v.Stream = SupplyConversionTextV1, true
		}, true},
		{"converted messages", func(v *SupplyReserveInput) {
			v.Protocol = "anthropic_messages"
			v.CandidateProtocols = []string{"anthropic_messages", "openai_chat_completions"}
			v.ConversionContract = SupplyConversionTextV1
		}, true},
		{"converted streaming messages", func(v *SupplyReserveInput) {
			v.Protocol = "anthropic_messages"
			v.CandidateProtocols = []string{"anthropic_messages", "openai_chat_completions"}
			v.ConversionContract, v.Stream = SupplyConversionTextV1, true
		}, true},
		{"prechecked messages responses and chat", func(v *SupplyReserveInput) {
			v.Protocol = "anthropic_messages"
			v.CandidateProtocols = []string{"anthropic_messages", "openai_responses", "openai_chat_completions"}
			v.ConversionContract = SupplyConversionTextV1
		}, true},
		{"prechecked streaming messages responses and chat", func(v *SupplyReserveInput) {
			v.Protocol = "anthropic_messages"
			v.CandidateProtocols = []string{"anthropic_messages", "openai_responses", "openai_chat_completions"}
			v.ConversionContract, v.Stream = SupplyConversionTextV1, true
		}, true},
		{"native streaming messages", func(v *SupplyReserveInput) {
			v.Protocol = "anthropic_messages"
			v.CandidateProtocols = []string{"anthropic_messages"}
			v.Stream = true
		}, true},
		{"undeclared conversion remains native only", func(v *SupplyReserveInput) {
			v.CandidateProtocols = []string{"openai_responses", "anthropic_messages"}
		}, true},
		{"fake candidate", func(v *SupplyReserveInput) {
			v.CandidateProtocols = []string{"openai_responses", "gemini_generate_content"}
			v.ConversionContract = SupplyConversionTextV1
		}, false},
		{"reverse conversion", func(v *SupplyReserveInput) {
			v.Protocol = "openai_chat_completions"
			v.CandidateProtocols = []string{"openai_chat_completions", "openai_responses"}
			v.ConversionContract = SupplyConversionTextV1
		}, false},
		{"unsupported contract", func(v *SupplyReserveInput) { v.ConversionContract = "text-v2" }, false},
		{"decision candidate", func(v *SupplyReserveInput) {
			v.CandidateProtocols = []string{"openai_responses", "openai_decisions"}
			v.ConversionContract = SupplyConversionTextV1
		}, false},
		{"missing", func(v *SupplyReserveInput) { v.CandidateProtocols = nil }, false},
		{"duplicate", func(v *SupplyReserveInput) { v.CandidateProtocols = []string{"openai_responses", "openai_responses"} }, false},
		{"unknown", func(v *SupplyReserveInput) { v.CandidateProtocols = []string{"openai_responses", "unknown"} }, false},
		{"missing entry", func(v *SupplyReserveInput) { v.CandidateProtocols = []string{"anthropic_messages"} }, false},
		{"unsupported entry", func(v *SupplyReserveInput) {
			v.Protocol = "openai_decisions"
			v.CandidateProtocols = []string{"openai_decisions"}
		}, false},
		{"missing budget", func(v *SupplyReserveInput) { v.InputBound = nil }, false},
		{"omitted output limit", func(v *SupplyReserveInput) { v.MaxOutputTokens = nil }, true},
		{"zero output limit", func(v *SupplyReserveInput) { n := int64(0); v.MaxOutputTokens = &n }, false},
		{"negative output limit", func(v *SupplyReserveInput) { n := int64(-1); v.MaxOutputTokens = &n }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := repo.reserveCalls
			v := base
			tc.modify(&v)
			_, err := uc.Reserve(context.Background(), v)
			if (err == nil) != tc.valid {
				t.Fatalf("err=%v", err)
			}
			if (repo.reserveCalls > before) != tc.valid {
				t.Fatal("unexpected repository call")
			}
		})
	}
}

func TestSupplyTextConversionAllowedStreamingEdges(t *testing.T) {
	for _, entry := range []string{"openai_responses", "anthropic_messages"} {
		for _, upstream := range SupplyProtocols {
			for _, stream := range []bool{false, true} {
				want := entry == "openai_responses" && (upstream == "anthropic_messages" || upstream == "openai_chat_completions") ||
					entry == "anthropic_messages" && (upstream == "openai_chat_completions" || upstream == "openai_responses")
				if got := SupplyTextConversionAllowed(entry, upstream, stream); got != want {
					t.Fatalf("entry=%s upstream=%s stream=%t: got %t want %t", entry, upstream, stream, got, want)
				}
			}
		}
	}
}
