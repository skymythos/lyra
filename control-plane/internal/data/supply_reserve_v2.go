package data

import (
	"encoding/json"
	"reflect"
	"slices"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// supplyCandidateRoute runs inside the existing offer-weight ordering. One
// offer prefers its native route, then Gateway's ordered prechecked conversions;
// a lower-weight native offer never outranks a higher-weight convertible offer.
// A missing conversion contract returns no converted route for legacy callers.
func supplyCandidateRoute(candidate *supplyCandidate, in biz.SupplyReserveInput) (string, string) {
	provider := SupplyProvider{Protocol: candidate.ProviderProtocol, BaseURL: candidate.BaseURL, BaseURLs: candidate.BaseURLs}
	selectProtocol := func(protocol string) (string, string) {
		if !supplyOfferProtocol(candidate.Protocols, candidate.ProviderProtocol, protocol) {
			return "", ""
		}
		url := supplyBaseURLForProtocol(provider, protocol)
		if url == "" {
			return "", ""
		}
		return protocol, url
	}
	if protocol, url := selectProtocol(in.Protocol); url != "" {
		return protocol, url
	}
	if in.ContractVersion == 2 && (in.ConversionContract == biz.SupplyConversionTextV1 || in.ConversionContract == biz.SupplyConversionDecisionTextV1) {
		for _, candidate := range in.CandidateProtocols {
			if candidate != in.Protocol &&
				(in.ConversionContract != biz.SupplyConversionDecisionTextV1 || biz.SupplyDecisionConversionAllowed(in.Protocol, candidate)) {
				if protocol, url := selectProtocol(candidate); url != "" {
					return protocol, url
				}
			}
		}
	}
	return "", ""
}

// validateSupplyV2Target rechecks the frozen protocol and live dispatch target.
// Offer price changes retain the accepted quote; disabling the offer or changing
// its upstream model, protocol support, URL, or credential blocks dispatch.
// Provider locks precede offer locks in both Reserve and Claim.
func validateSupplyV2Target(tx *gorm.DB, row *SupplyReservation, provider *SupplyProvider) (supplyV2Contract, error) {
	var contract supplyV2Contract
	invalid := func() (supplyV2Contract, error) {
		return contract, apierr.New(apierr.Conflict, "reservation target or protocol changed")
	}
	if row.EntryProtocol == nil || row.UpstreamProtocol == nil || row.TargetBaseURL == nil || row.TargetCredentialDigest == nil ||
		json.Unmarshal(row.RequestContract, &contract) != nil {
		return invalid()
	}
	in := biz.SupplyReserveInput{ContractVersion: 2, Protocol: *row.EntryProtocol, CandidateProtocols: contract.Candidates,
		Stream: contract.Stream, ConversionContract: contract.Conversion, BudgetMode: contract.BudgetMode, InputBound: contract.InputBound, MaxOutputTokens: contract.MaxOutputTokens}
	in.CacheWriteTTL = contract.CacheWriteTTL
	var candidates []string
	decision := contract.BudgetMode == biz.SupplyBudgetDecisionInput
	inputMatches := decision || (contract.InputBound != nil && row.MaxInputTokens == *contract.InputBound)
	outputMatches := (decision && row.MaxOutputTokens == 0) || (!decision && row.MaxOutputTokens > 0 && (contract.MaxOutputTokens == nil || *contract.MaxOutputTokens == row.MaxOutputTokens))
	if biz.ValidateSupplyReserveV2(in) != nil || json.Unmarshal(row.CandidateProtocols, &candidates) != nil ||
		!reflect.DeepEqual(candidates, contract.Candidates) || !slices.Contains(contract.Candidates, *row.UpstreamProtocol) ||
		(*row.UpstreamProtocol != *row.EntryProtocol && contract.Conversion != biz.SupplyConversionTextV1 &&
			(contract.Conversion != biz.SupplyConversionDecisionTextV1 || !biz.SupplyDecisionConversionAllowed(*row.EntryProtocol, *row.UpstreamProtocol))) ||
		row.Protocol != supplyProtocolFamily(*row.UpstreamProtocol) || !inputMatches || !outputMatches {
		return invalid()
	}
	if !provider.Enabled || provider.APIKeyEncrypted == "" || credentialDigest(provider.APIKeyEncrypted) != *row.TargetCredentialDigest ||
		supplyBaseURLForProtocol(*provider, *row.UpstreamProtocol) != *row.TargetBaseURL {
		return invalid()
	}
	var offer SupplyModelOffer
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id=?", row.OfferID).Take(&offer).Error; err != nil {
		return contract, err
	}
	if !offer.Enabled || offer.ProviderID != row.ProviderID || offer.UpstreamModel != row.UpstreamModel ||
		!supplyOfferProtocol(offer.Protocols, provider.Protocol, *row.UpstreamProtocol) {
		return invalid()
	}
	if decision && (offer.MaxBillableInputTokens == nil || *offer.MaxBillableInputTokens != row.MaxInputTokens ||
		offer.OutputPrice.Sign() != 0 || row.OutputPrice.Sign() != 0 || row.EmployeeOutputPrice.Sign() != 0) {
		return invalid()
	}
	if decision && *row.UpstreamProtocol == "openai_decisions" && (row.CacheWritePrice == nil || row.EmployeeCacheWritePrice == nil) {
		return invalid()
	}
	return contract, nil
}
