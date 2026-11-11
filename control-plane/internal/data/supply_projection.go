package data

import (
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

type decisionProjectionQuote struct {
	Enabled                                                                                                      bool
	Weight                                                                                                       int
	MaxInputTokens                                                                                               int64
	MaxBillableInputTokens                                                                                       *int64
	OutputPrice                                                                                                  money.Decimal
	EmployeeOutputPrice                                                                                          money.Decimal
	CacheWritePrice                                                                                              *money.Decimal
	EmployeeCacheWritePrice                                                                                      *money.Decimal
	CacheWritePricingContract                                                                                    string
	CacheWrite5mPrice, CacheWrite1hPrice, CacheWrite30mPrice, CacheWrite12hPrice                                 *money.Decimal
	EmployeeCacheWrite5mPrice, EmployeeCacheWrite1hPrice, EmployeeCacheWrite30mPrice, EmployeeCacheWrite12hPrice *money.Decimal
}

func (q decisionProjectionQuote) supportsText(upstream string) bool {
	if q.CacheWritePricingContract != "ttl_split_v1" {
		return true
	}
	switch upstream {
	case "anthropic_messages":
		return q.CacheWrite5mPrice != nil && q.CacheWrite1hPrice != nil && q.EmployeeCacheWrite5mPrice != nil && q.EmployeeCacheWrite1hPrice != nil
	case "openai_responses":
		return q.CacheWrite30mPrice != nil && q.CacheWrite12hPrice != nil && q.EmployeeCacheWrite30mPrice != nil && q.EmployeeCacheWrite12hPrice != nil
	case "openai_chat_completions":
		return false
	default:
		return true
	}
}

func (q decisionProjectionQuote) supports(upstream string) bool {
	if !q.Enabled || q.Weight <= 0 || q.MaxInputTokens <= 0 || q.MaxBillableInputTokens == nil || *q.MaxBillableInputTokens <= 0 ||
		q.OutputPrice.Sign() != 0 || q.EmployeeOutputPrice.Sign() != 0 {
		return false
	}
	return upstream != "openai_decisions" || (q.CacheWritePrice != nil && q.EmployeeCacheWritePrice != nil)
}

// supplyProjectedProtocols inherits only existing public protocols when exposure
// is unset. Explicit decision entries require an enabled, priced offer for the
// actual upstream; the entry need not be an offer protocol.
func supplyProjectedProtocols(provider SupplyProvider, rawProtocols []byte, exposed []string, decision ...decisionProjectionQuote) []string {
	declared := decodeAllowedModels(rawProtocols)
	if len(declared) == 0 {
		baseURLs := decodeSupplyBaseURLs(provider.BaseURLs)
		if len(baseURLs) == 0 && supplyProtocolFamilyValid(provider.Protocol) && strings.TrimSpace(provider.BaseURL) != "" {
			baseURLs[provider.Protocol] = provider.BaseURL
		}
		declared = biz.SupplyProtocolsForBaseURLs(baseURLs)
	}
	var native, inherited []string
	for _, protocol := range declared {
		if !supplyOfferProtocol(rawProtocols, provider.Protocol, protocol) || supplyBaseURLForProtocol(provider, protocol) == "" {
			continue
		}
		if len(decision) > 0 && !decision[0].supportsText(protocol) {
			continue
		}
		if supplyPublicProtocolAllowed(nil, protocol) {
			native = appendUniqueSupply(native, protocol)
			inherited = appendUniqueSupply(inherited, protocol)
		} else if len(decision) > 0 && decision[0].supports(protocol) &&
			(protocol == "openai_decisions" || protocol == "typesafe_systemone") {
			native = appendUniqueSupply(native, protocol)
		}
	}
	if exposed == nil {
		return inherited
	}
	var result []string
	for _, entry := range exposed {
		decisionEntry := len(decision) > 0 && decision[0].Enabled && (entry == "openai_decisions" || entry == "typesafe_systemone")
		if !supplyPublicProtocolAllowed(exposed, entry) && !decisionEntry {
			continue
		}
		for _, upstream := range native {
			if entry == upstream || biz.SupplyTextConversionAllowed(entry, upstream, false) ||
				(decisionEntry && biz.SupplyDecisionConversionAllowed(entry, upstream)) {
				result = appendUniqueSupply(result, entry)
				break
			}
		}
	}
	return result
}
