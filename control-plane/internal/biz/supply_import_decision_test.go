package biz

import (
	"context"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

func TestSupplyImportDecisionPurchaseContract(t *testing.T) {
	price := func(value string) money.Decimal {
		parsed, err := money.ParseDecimal(value)
		if err != nil {
			t.Fatal(err)
		}
		return parsed
	}
	write := price("0")
	ceiling := int64(100)
	base := SupplyOffer{ModelID: 7, UpstreamModel: "decision", Protocols: []string{"openai_decisions"},
		InputPrice: price("1"), OutputPrice: price("0"), CachedInputPrice: price("0"),
		CacheWritePrice: &write, MaxBillableInputTokens: &ceiling, MaxInputTokens: 1000, MaxOutputTokens: 1, Weight: 1, Enabled: true}
	for _, tc := range []struct {
		name      string
		baseURLs  map[string]string
		mutate    func(*SupplyOffer)
		valid     bool
		protocols []string
	}{
		{name: "OpenAI explicit zero write", baseURLs: map[string]string{"openai": "https://example.com"}, valid: true, protocols: []string{"openai_decisions"}},
		{name: "OpenAI omitted write", baseURLs: map[string]string{"openai": "https://example.com"}, mutate: func(o *SupplyOffer) { o.CacheWritePrice = nil }},
		{name: "OpenAI omitted ceiling", baseURLs: map[string]string{"openai": "https://example.com"}, mutate: func(o *SupplyOffer) { o.MaxBillableInputTokens = nil }},
		{name: "OpenAI zero ceiling", baseURLs: map[string]string{"openai": "https://example.com"}, mutate: func(o *SupplyOffer) { zero := int64(0); o.MaxBillableInputTokens = &zero }},
		{name: "OpenAI nonzero output", baseURLs: map[string]string{"openai": "https://example.com"}, mutate: func(o *SupplyOffer) { o.OutputPrice = price("1") }},
		{name: "TypeSafe without write", baseURLs: map[string]string{"typesafe": "https://example.com"}, mutate: func(o *SupplyOffer) { o.Protocols, o.CacheWritePrice = []string{"typesafe_systemone"}, nil }, valid: true, protocols: []string{"typesafe_systemone"}},
		{name: "ordinary import stays ordinary", baseURLs: map[string]string{"openai": "https://example.com"}, mutate: func(o *SupplyOffer) {
			o.Protocols, o.OutputPrice, o.CacheWritePrice, o.MaxBillableInputTokens = nil, price("2"), nil, nil
		}, valid: true, protocols: []string{"openai_chat_completions", "openai_responses", "openai_embeddings"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &supplyRepoProbe{credentials: &SupplyProvider{BaseURLs: tc.baseURLs}}
			uc := &SupplyUsecase{repo: repo, identities: NewIdentityUsecase(routingIdentityRepo{RoleAdmin})}
			offer := base
			if tc.mutate != nil {
				tc.mutate(&offer)
			}
			_, err := uc.ImportModels(context.Background(), 1, 3, []SupplyImportEntry{{SupplyOffer: offer}})
			if tc.valid {
				if err != nil || len(repo.imported) != 1 {
					t.Fatalf("valid import was rejected: %v", err)
				}
				got := repo.imported[0].Protocols
				if len(got) != len(tc.protocols) {
					t.Fatalf("protocols=%v want=%v", got, tc.protocols)
				}
				for i := range got {
					if got[i] != tc.protocols[i] {
						t.Fatalf("protocols=%v want=%v", got, tc.protocols)
					}
				}
			} else if apierr.From(err).Code != apierr.ValidationFailed || repo.imported != nil {
				t.Fatalf("unsafe decision import reached repository: err=%v imported=%v", err, repo.imported)
			}
		})
	}
}
