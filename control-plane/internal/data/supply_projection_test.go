package data

import (
	"slices"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

func TestTTLProjectedProtocolsExcludeChatAndIncompletePrices(t *testing.T) {
	provider := SupplyProvider{Protocol: "openai", BaseURLs: []byte(`{"openai":"https://example.com"}`)}
	quote := decisionProjectionQuote{CacheWritePricingContract: "ttl_split_v1"}
	price, _ := money.ParseDecimal("0")
	quote.CacheWrite30mPrice, quote.CacheWrite12hPrice = &price, &price
	quote.EmployeeCacheWrite30mPrice, quote.EmployeeCacheWrite12hPrice = &price, &price
	got := supplyProjectedProtocols(provider, supplyJSON([]string{"openai_responses", "openai_chat_completions"}), nil, quote)
	if !slices.Equal(got, []string{"openai_responses"}) {
		t.Fatalf("TTL projection=%v", got)
	}
	quote.EmployeeCacheWrite12hPrice = nil
	if got := supplyProjectedProtocols(provider, supplyJSON([]string{"openai_responses", "openai_chat_completions"}), nil, quote); len(got) != 0 {
		t.Fatalf("incomplete TTL quote advertised=%v", got)
	}
}

func TestSupplyProjectedProtocolsUsesExplicitExecutableEntries(t *testing.T) {
	provider := SupplyProvider{Protocol: "openai", BaseURLs: []byte(`{"openai":"https://openai.example.com","anthropic":"https://anthropic.example.com","gemini":"https://gemini.example.com"}`)}
	for _, tc := range []struct {
		name     string
		upstream string
		exposed  []string
		want     []string
	}{
		{"unset remains native", "anthropic_messages", nil, []string{"anthropic_messages"}},
		{"empty hides native", "anthropic_messages", []string{}, nil},
		{"responses to messages", "anthropic_messages", []string{"openai_responses"}, []string{"openai_responses"}},
		{"responses to chat", "openai_chat_completions", []string{"openai_responses"}, []string{"openai_responses"}},
		{"messages to chat", "openai_chat_completions", []string{"anthropic_messages"}, []string{"anthropic_messages"}},
		{"responses-only does not inherit messages", "openai_responses", nil, []string{"openai_responses"}},
		{"responses-only cannot advertise messages", "openai_responses", []string{"anthropic_messages", "openai_responses"}, []string{"openai_responses"}},
		{"chat to messages unavailable", "anthropic_messages", []string{"openai_chat_completions"}, nil},
		{"gemini stays native", "gemini_generate_content", []string{"gemini_generate_content", "openai_responses", "anthropic_messages"}, []string{"gemini_generate_content"}},
		{"chat cannot expose gemini or decisions", "openai_chat_completions", []string{"gemini_generate_content", "openai_decisions"}, nil},
		{"decisions never native", "openai_decisions", nil, nil},
		{"deduplicated entries", "openai_chat_completions", []string{"openai_responses", "openai_responses", "openai_chat_completions"}, []string{"openai_responses", "openai_chat_completions"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := supplyProjectedProtocols(provider, supplyJSON([]string{tc.upstream}), tc.exposed)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
		})
	}
	provider.BaseURLs = []byte(`{"openai":"https://openai.example.com"}`)
	if got := supplyProjectedProtocols(provider, supplyJSON([]string{"anthropic_messages"}), []string{"openai_responses"}); len(got) != 0 {
		t.Fatalf("missing upstream family URL exposed conversion: %v", got)
	}
}

func TestDecisionProjectionRequiresExplicitHealthyPricedOffer(t *testing.T) {
	zero := money.ZeroDecimal()
	one, _ := money.ParseDecimal("1")
	limit := int64(1000)
	quote := decisionProjectionQuote{Enabled: true, Weight: 1, MaxInputTokens: 128000, MaxBillableInputTokens: &limit,
		OutputPrice: zero, EmployeeOutputPrice: zero, CacheWritePrice: &one, EmployeeCacheWritePrice: &one}
	provider := SupplyProvider{Protocol: "openai", BaseURLs: []byte(`{"openai":"https://openai.example.com","typesafe":"https://typesafe.example.com"}`)}
	for _, tc := range []struct {
		name, upstream, entry string
	}{
		{"native OpenAI", "openai_decisions", "openai_decisions"},
		{"native TypeSafe", "typesafe_systemone", "typesafe_systemone"},
		{"TypeSafe to OpenAI", "openai_decisions", "typesafe_systemone"},
		{"OpenAI to TypeSafe", "typesafe_systemone", "openai_decisions"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := supplyJSON([]string{tc.upstream})
			if got := supplyProjectedProtocols(provider, raw, nil, quote); len(got) != 0 {
				t.Fatalf("unset exposure advertised decisions: %v", got)
			}
			if got := supplyProjectedProtocols(provider, raw, []string{}, quote); len(got) != 0 {
				t.Fatalf("empty exposure advertised decisions: %v", got)
			}
			if got := supplyProjectedProtocols(provider, raw, []string{tc.entry}); len(got) != 0 {
				t.Fatalf("default-disabled projection advertised decisions: %v", got)
			}
			if got := supplyProjectedProtocols(provider, raw, []string{tc.entry}, quote); !slices.Equal(got, []string{tc.entry}) {
				t.Fatalf("explicit decision entry %s via %s projected %v", tc.entry, tc.upstream, got)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		mutate func(*decisionProjectionQuote)
	}{
		{"disabled", func(q *decisionProjectionQuote) { q.Enabled = false }},
		{"zero weight", func(q *decisionProjectionQuote) { q.Weight = 0 }},
		{"missing context limit", func(q *decisionProjectionQuote) { q.MaxInputTokens = 0 }},
		{"missing billable ceiling", func(q *decisionProjectionQuote) { q.MaxBillableInputTokens = nil }},
		{"zero billable ceiling", func(q *decisionProjectionQuote) { n := int64(0); q.MaxBillableInputTokens = &n }},
		{"nonzero purchase output", func(q *decisionProjectionQuote) { q.OutputPrice = one }},
		{"nonzero retail output", func(q *decisionProjectionQuote) { q.EmployeeOutputPrice = one }},
		{"missing purchase write", func(q *decisionProjectionQuote) { q.CacheWritePrice = nil }},
		{"missing retail write", func(q *decisionProjectionQuote) { q.EmployeeCacheWritePrice = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := quote
			tc.mutate(&changed)
			if got := supplyProjectedProtocols(provider, supplyJSON([]string{"openai_decisions"}), []string{"typesafe_systemone"}, changed); len(got) != 0 {
				t.Fatalf("unhealthy OpenAI decision offer advertised: %v", got)
			}
		})
	}
	provider.BaseURLs = []byte(`{"typesafe":"https://typesafe.example.com"}`)
	if got := supplyProjectedProtocols(provider, supplyJSON([]string{"openai_decisions"}), []string{"openai_decisions"}, quote); len(got) != 0 {
		t.Fatalf("missing upstream URL advertised Decisions: %v", got)
	}
}
