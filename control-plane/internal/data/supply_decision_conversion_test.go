package data

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestDecisionTextConversionPrefersNativeWithinOffer(t *testing.T) {
	candidate := supplyCandidate{ProviderProtocol: "openai", BaseURLs: []byte(`{"openai":"https://openai.example.com","typesafe":"https://typesafe.example.com"}`),
		SupplyModelOffer: SupplyModelOffer{Protocols: supplyJSON([]string{"openai_decisions", "typesafe_systemone"})}}
	for _, entry := range []string{"openai_decisions", "typesafe_systemone"} {
		other := "openai_decisions"
		if other == entry {
			other = "typesafe_systemone"
		}
		in := biz.SupplyReserveInput{ContractVersion: 2, BudgetMode: biz.SupplyBudgetDecisionInput, Protocol: entry,
			CandidateProtocols: []string{other, entry}, ConversionContract: biz.SupplyConversionDecisionTextV1, CacheWriteTTL: "30m"}
		if err := biz.ValidateSupplyReserveV2(in); err != nil {
			t.Fatal(err)
		}
		upstream, url := supplyCandidateRoute(&candidate, in)
		if upstream != entry || url != map[string]string{"openai_decisions": "https://openai.example.com", "typesafe_systemone": "https://typesafe.example.com"}[entry] {
			t.Fatalf("entry=%s selected upstream=%s url=%s", entry, upstream, url)
		}
	}
}
