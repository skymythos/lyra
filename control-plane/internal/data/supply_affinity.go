package data

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type supplyCandidate struct {
	SupplyModelOffer
	ProviderProtocol, BaseURL, APIKeyEncrypted string
	BaseURLs                                   []byte
	AvailableBalance                           money.Decimal
}

type supplyV2Contract struct {
	Candidates      []string `json:"candidate_protocols"`
	BudgetMode      string   `json:"budget_mode,omitempty"`
	Stream          bool     `json:"stream"`
	Conversion      string   `json:"conversion_contract"`
	CacheWriteTTL   string   `json:"cache_write_ttl,omitempty"`
	InputBound      *int64   `json:"input_bound"`
	MaxOutputTokens *int64   `json:"max_output_tokens"`
	RequireAffinity bool     `json:"require_affinity"`
	PreviousStatus  uint16   `json:"previous_status"`
}

func reserveContract(in biz.SupplyReserveInput) supplyV2Contract {
	return supplyV2Contract{
		Candidates: in.CandidateProtocols, BudgetMode: in.BudgetMode, Stream: in.Stream, Conversion: in.ConversionContract, CacheWriteTTL: in.CacheWriteTTL,
		InputBound: in.InputBound, MaxOutputTokens: in.MaxOutputTokens,
		RequireAffinity: in.RequireAffinity, PreviousStatus: in.PreviousStatus,
	}
}

func supplyDecisionEntryAllowed(exposed []string, in biz.SupplyReserveInput) bool {
	if in.ContractVersion != 2 || in.BudgetMode != biz.SupplyBudgetDecisionInput || exposed == nil {
		return false
	}
	for _, protocol := range exposed {
		if protocol == in.Protocol {
			return true
		}
	}
	return false
}

func decisionBudgetMode(raw []byte) string {
	var contract supplyV2Contract
	if json.Unmarshal(raw, &contract) != nil {
		return ""
	}
	return contract.BudgetMode
}
func reservationMatches(row *SupplyReservation, in biz.SupplyReserveInput, parent bool) bool {
	if in.ContractVersion != 2 {
		return (row.ContractVersion == 1 || row.ContractVersion == 0) && protocolCompatible(row.Protocol, in.Protocol)
	}
	if row.ContractVersion != 2 || row.EntryProtocol == nil || *row.EntryProtocol != in.Protocol || row.ModelSlug != in.Model {
		return false
	}
	var stored supplyV2Contract
	if json.Unmarshal(row.RequestContract, &stored) != nil {
		return false
	}
	want := reserveContract(in)
	if parent {
		stored.PreviousStatus = 0
		want.PreviousStatus = 0
	}
	return reflect.DeepEqual(stored, want)
}
func credentialDigest(ciphertext string) string {
	sum := sha256.Sum256([]byte(ciphertext))
	return hex.EncodeToString(sum[:])
}

func (r *supplyRepo) Reserve(ctx context.Context, in biz.SupplyReserveInput) (*biz.SupplyReservation, error) {
	if in.ContractVersion != 2 && (in.Protocol == "openai_decisions" || in.Protocol == "typesafe_systemone" || in.BudgetMode != "") {
		return nil, apierr.New(apierr.ValidationFailed, "decision protocols require the v2 decision_input contract")
	}
	if in.ContractVersion == 2 {
		if err := biz.ValidateSupplyReserveV2(in); err != nil {
			return nil, err
		}
	}
	if _, err := r.ReapPrepared(ctx, time.Now().UTC(), 100); err != nil {
		return nil, fmt.Errorf("release expired prepared reservations: %w", err)
	}
	var out biz.SupplyReservation
	var committedErr error
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var key APIKey
		if err := tx.Where("id=? AND status=?", in.APIKeyID, biz.APIKeyActive).Take(&key).Error; err != nil {
			return apierr.New(apierr.PermissionDenied, "api key is invalid or inactive")
		}
		allowed, err := supplyAPIKeyAllowsModel(tx, in.APIKeyID, in.Model)
		if err != nil {
			return err
		}
		if !allowed {
			return apierr.New(apierr.PermissionDenied, "model is not allowed for api key")
		}
		var model SupplyModel
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("slug=?", in.Model).Take(&model).Error; err != nil {
			return err
		}
		if in.BudgetMode == biz.SupplyBudgetDecisionInput && !supplyModelSupportsText(model.Modalities) {
			return apierr.New(apierr.ModelProtocolUnsupported, "decision model requires text modality")
		}
		exposed, err := decodeExposedProtocols(model.ExposedProtocols)
		if err != nil {
			return err
		}
		if !supplyPublicProtocolAllowed(exposed, in.Protocol) && !supplyDecisionEntryAllowed(exposed, in) {
			return apierr.New(apierr.ModelProtocolUnsupported, "model protocol is not exposed")
		}
		lockKey := fmt.Sprintf("%d:%d", in.APIKeyID, model.ID)
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", lockKey).Error; err != nil {
			return err
		}

		if in.PreviousReservationID == "" {
			var existing SupplyReservation
			if err := tx.Where("api_key_id=? AND request_id=?", in.APIKeyID, in.RequestID).Order("attempt DESC").Take(&existing).Error; err == nil {
				if existing.APIKeyID != in.APIKeyID || existing.ModelSlug != in.Model || !reservationMatches(&existing, in, false) {
					return apierr.New(apierr.Conflict, "request_id belongs to a different reservation")
				}
				return r.supplyReservationView(tx, &existing, exposed, &out)
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}

		var affinity SupplyAffinity
		affinityFound := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("api_key_id=? AND model_id=?", in.APIKeyID, model.ID).Take(&affinity).Error == nil
		attempt, affinityVersion := 1, int64(1)
		var previous *SupplyReservation
		var rootDecisionInputBound int64
		staleRetry := false
		failedProviders := []int64{}
		if in.PreviousReservationID != "" {
			var p SupplyReservation
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND api_key_id=? AND request_id=?", in.PreviousReservationID, in.APIKeyID, in.RequestID).Take(&p).Error; err != nil {
				return apierr.New(apierr.Conflict, "previous reservation does not belong to request")
			}
			if p.APIKeyID != in.APIKeyID || p.ModelSlug != in.Model || !reservationMatches(&p, in, true) {
				return apierr.New(apierr.Conflict, "previous reservation does not match retry")
			}
			var child SupplyReservation
			if err := tx.Where("previous_reservation_id=?", p.ID).Take(&child).Error; err == nil {
				if !reservationMatches(&child, in, false) {
					return apierr.New(apierr.Conflict, "retry request differs from reservation")
				}
				return r.supplyReservationView(tx, &child, exposed, &out)
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if p.Status != "reserved" || p.DispatchStatus != "dispatched" {
				return apierr.New(apierr.Conflict, "previous reservation is already finalized")
			}
			previous = &p
			if in.BudgetMode == biz.SupplyBudgetDecisionInput {
				rootID := p.ID
				if p.RootReservationID != nil {
					rootID = *p.RootReservationID
				}
				var root SupplyReservation
				if err := tx.Select("max_input_tokens").Where("id=?", rootID).Take(&root).Error; err != nil {
					return err
				}
				if root.MaxInputTokens <= 0 {
					return apierr.New(apierr.Conflict, "root decision budget is invalid")
				}
				rootDecisionInputBound = root.MaxInputTokens
			}
			staleRetry = !affinityFound || affinity.OfferID == nil || affinity.Version != p.AffinityVersion || *affinity.OfferID != p.OfferID
			attempt = p.Attempt + 1
			var chain []SupplyReservation
			if err := tx.Where("api_key_id=? AND request_id=?", in.APIKeyID, in.RequestID).Find(&chain).Error; err != nil {
				return err
			}
			for i := range chain {
				failedProviders = append(failedProviders, chain[i].ProviderID)
			}
		}

		candidates, err := selectSupplyCandidates(tx, in, model.ID, affinity, affinityFound, failedProviders)
		if err != nil {
			return err
		}
		providerIDs := make([]int64, 0, len(candidates)+1)
		for i := range candidates {
			providerIDs = append(providerIDs, candidates[i].ProviderID)
		}
		if previous != nil {
			providerIDs = append(providerIDs, previous.ProviderID)
		}
		if err := lockSupplyProvidersTx(tx, providerIDs); err != nil {
			return err
		}
		if in.ContractVersion == 2 {
			offerIDs := make([]int64, 0, len(candidates))
			for _, candidate := range candidates {
				offerIDs = append(offerIDs, candidate.ID)
			}
			sort.Slice(offerIDs, func(i, j int) bool { return offerIDs[i] < offerIDs[j] })
			versions := make(map[int64]int64, len(candidates))
			for _, candidate := range candidates {
				versions[candidate.ID] = candidate.Version
			}
			for _, id := range offerIDs {
				var offer SupplyModelOffer
				if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id=?", id).Take(&offer).Error; err != nil {
					return err
				}
				if offer.Version != versions[id] {
					return apierr.New(apierr.Conflict, "offer changed during reservation")
				}
			}
		}
		if previous != nil {
			if err := releaseSupplyAttemptTx(tx, previous, biz.SupplyOutcomeFailed); err != nil {
				return err
			}
			now := time.Now().UTC()
			cooldown := SupplyOfferCooldown{OfferID: previous.OfferID, RetryAfter: now.Add(30 * time.Second), LastStatus: int(in.PreviousStatus), UpdatedAt: now}
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "offer_id"}}, DoUpdates: clause.AssignmentColumns([]string{"retry_after", "last_status", "updated_at"})}).Create(&cooldown).Error; err != nil {
				return err
			}
		}
		if in.RequireAffinity && (!affinityFound || affinity.OfferID == nil || len(candidates) == 0 || candidates[0].ID != *affinity.OfferID) {
			return apierr.New(apierr.ModelNotAvailable, "request requires an existing available affinity")
		}
		if in.RequireAffinity {
			candidates = candidates[:1]
		}
		outputBound := in.MaxOutputTokens
		// An omitted v2 limit is resolved by the first offer. Failover retains that
		// ceiling without changing the original request contract or root spend hold.
		if in.ContractVersion == 2 && outputBound == nil && previous != nil {
			outputBound = &previous.MaxOutputTokens
		}
		routeFound := false
		for i := range candidates {
			c := &candidates[i]
			if staleRetry && (affinity.OfferID == nil || c.ID != *affinity.OfferID) {
				return apierr.New(apierr.Conflict, "affinity changed before retry")
			}
			if in.ContractVersion == 2 {
				var lockedOffer SupplyModelOffer
				if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id=?", c.ID).Take(&lockedOffer).Error; err != nil {
					return err
				}
				if lockedOffer.Version != c.Version {
					return apierr.New(apierr.Conflict, "offer changed during reservation")
				}
				var lockedProvider SupplyProvider
				if err := tx.Where("id=?", c.ProviderID).Take(&lockedProvider).Error; err != nil {
					return err
				}
				if !lockedProvider.Enabled || lockedProvider.APIKeyEncrypted == "" {
					continue
				}
				c.ProviderProtocol, c.BaseURL, c.BaseURLs, c.APIKeyEncrypted = lockedProvider.Protocol, lockedProvider.BaseURL, lockedProvider.BaseURLs, lockedProvider.APIKeyEncrypted
			}
			upstreamProtocol, selectedURL := supplyCandidateRoute(c, in)
			if selectedURL == "" || (exposed == nil && upstreamProtocol != in.Protocol) {
				continue
			}
			if in.ContractVersion != 2 && c.CacheWritePricingContract == "ttl_split_v1" {
				continue
			}
			pricingContract := ""
			if in.ContractVersion == 2 && upstreamProtocol == "openai_chat_completions" && c.CacheWritePricingContract == "flat_total_v1" {
				pricingContract = "flat_total_v1"
				// Older or externally written incomplete quotes must not reserve
				// against ordinary input prices when flat writes may arrive.
				if c.CacheWriteFlatPrice == nil || (previous == nil && model.EmployeeCacheWriteFlatPrice == nil) {
					continue
				}
			}
			if in.ContractVersion == 2 && c.CacheWritePricingContract == "ttl_split_v1" {
				switch upstreamProtocol {
				case "anthropic_messages":
					if c.CacheWrite5mPrice == nil || c.CacheWrite1hPrice == nil || previous == nil && (model.EmployeeCacheWrite5mPrice == nil || model.EmployeeCacheWrite1hPrice == nil) {
						continue
					}
					pricingContract = "ttl_split_v1"
				case "openai_responses":
					if c.CacheWrite30mPrice == nil || c.CacheWrite12hPrice == nil || previous == nil && (model.EmployeeCacheWrite30mPrice == nil || model.EmployeeCacheWrite12hPrice == nil) {
						continue
					}
					pricingContract = "ttl_split_v1"
				case "openai_chat_completions":
					continue
				}
			}
			// Decisions currently supports only 30m cache writes. A missing
			// purchase or retail rate cannot be treated as the ordinary input rate.
			if upstreamProtocol == "openai_decisions" && (in.BudgetMode != biz.SupplyBudgetDecisionInput || in.CacheWriteTTL != "30m" || c.CacheWritePrice == nil || model.EmployeeCacheWritePrice == nil) {
				continue
			}
			if in.BudgetMode == biz.SupplyBudgetDecisionInput &&
				(c.MaxBillableInputTokens == nil || *c.MaxBillableInputTokens <= 0 || c.OutputPrice.Sign() != 0 || model.EmployeeOutputPrice.Sign() != 0 ||
					(upstreamProtocol != in.Protocol && (in.ConversionContract != biz.SupplyConversionDecisionTextV1 || !biz.SupplyDecisionConversionAllowed(in.Protocol, upstreamProtocol)))) {
				continue
			}
			maxInput, maxOutput := c.MaxInputTokens, c.MaxOutputTokens
			if in.BudgetMode == biz.SupplyBudgetDecisionInput {
				maxInput, maxOutput = *c.MaxBillableInputTokens, 0
				if previous != nil && maxInput > rootDecisionInputBound {
					continue
				}
			}
			if in.InputBound != nil {
				if *in.InputBound > maxInput {
					continue
				}
				maxInput = *in.InputBound
			}
			if outputBound != nil && *outputBound > 0 {
				if *outputBound > maxOutput {
					continue
				}
				maxOutput = *outputBound
			}
			routeFound = true
			purchaseHold := supplyPriceHold(c.InputPrice, c.OutputPrice, c.CachedInputPrice, maxInput, maxOutput)
			if upstreamProtocol == "openai_decisions" {
				purchaseHold = supplyDecisionsPriceHold(c.InputPrice, c.OutputPrice, c.CachedInputPrice, c.CacheWritePrice, maxInput, maxOutput)
			}
			if pricingContract == "ttl_split_v1" {
				if upstreamProtocol == "anthropic_messages" {
					purchaseHold = supplyTTLPriceHold(c.InputPrice, c.OutputPrice, c.CachedInputPrice, c.CacheWrite5mPrice, c.CacheWrite1hPrice, maxInput, maxOutput)
				} else {
					purchaseHold = supplyTTLPriceHold(c.InputPrice, c.OutputPrice, c.CachedInputPrice, c.CacheWrite30mPrice, c.CacheWrite12hPrice, maxInput, maxOutput)
				}
			}
			var provider SupplyProvider
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", c.ProviderID).Take(&provider).Error; err != nil {
				return err
			}
			balance := decimal.RequireFromString(provider.AvailableBalance.String())
			employeeInput, employeeOutput, employeeCached, employeeWrite := model.EmployeeInputPrice, model.EmployeeOutputPrice, model.EmployeeCachedInputPrice, model.EmployeeCacheWritePrice
			employeeFlat := model.EmployeeCacheWriteFlatPrice
			employee5m, employee1h := model.EmployeeCacheWrite5mPrice, model.EmployeeCacheWrite1hPrice
			employee30m, employee12h := model.EmployeeCacheWrite30mPrice, model.EmployeeCacheWrite12hPrice
			rootID, previousID := (*string)(nil), (*string)(nil)
			var root SupplyReservation
			if previous != nil {
				previousID = &previous.ID
				rootID = previous.RootReservationID
				if rootID == nil {
					v := previous.ID
					rootID = &v
				}
				if err := tx.Where("id=?", *rootID).Take(&root).Error; err != nil {
					return err
				}
				employeeInput, employeeOutput, employeeCached, employeeWrite = root.EmployeeInputPrice, root.EmployeeOutputPrice, root.EmployeeCachedInputPrice, root.EmployeeCacheWritePrice
				employeeFlat = root.EmployeeCacheWriteFlatPrice
				employee5m, employee1h = root.EmployeeCacheWrite5mPrice, root.EmployeeCacheWrite1hPrice
				employee30m, employee12h = root.EmployeeCacheWrite30mPrice, root.EmployeeCacheWrite12hPrice
				if root.CacheWritePricingContract != pricingContract || pricingContract == "ttl_split_v1" && (root.UpstreamProtocol == nil || *root.UpstreamProtocol != upstreamProtocol) {
					continue
				}
				if pricingContract == "flat_total_v1" && employeeFlat == nil {
					continue
				}
			}
			if pricingContract == "ttl_split_v1" && (upstreamProtocol == "anthropic_messages" && (employee5m == nil || employee1h == nil) || upstreamProtocol == "openai_responses" && (employee30m == nil || employee12h == nil)) {
				continue
			}
			if pricingContract == "flat_total_v1" && c.CacheWriteFlatPrice != nil && employeeFlat != nil {
				purchaseHold = supplyFlatPriceHold(c.InputPrice, c.OutputPrice, c.CachedInputPrice, *c.CacheWriteFlatPrice, maxInput, maxOutput)
			}
			employeeHold := supplyPriceHold(employeeInput, employeeOutput, employeeCached, maxInput, maxOutput)
			if upstreamProtocol == "openai_decisions" {
				if employeeWrite == nil {
					continue
				}
				employeeHold = supplyDecisionsPriceHold(employeeInput, employeeOutput, employeeCached, employeeWrite, maxInput, maxOutput)
			}
			if pricingContract == "ttl_split_v1" {
				if upstreamProtocol == "anthropic_messages" {
					employeeHold = supplyTTLPriceHold(employeeInput, employeeOutput, employeeCached, employee5m, employee1h, maxInput, maxOutput)
				} else {
					employeeHold = supplyTTLPriceHold(employeeInput, employeeOutput, employeeCached, employee30m, employee12h, maxInput, maxOutput)
				}
			}
			if pricingContract == "flat_total_v1" && c.CacheWriteFlatPrice != nil && employeeFlat != nil {
				employeeHold = supplyFlatPriceHold(employeeInput, employeeOutput, employeeCached, *employeeFlat, maxInput, maxOutput)
			}
			if previous != nil && employeeHold.GreaterThan(decimal.RequireFromString(root.EmployeeReservedAmount.String())) {
				continue
			}
			if balance.LessThan(purchaseHold) {
				continue
			}
			purchaseValue, _ := supplyDecimal(purchaseHold)
			employeeValue, _ := supplyDecimal(employeeHold)
			afterValue, _ := supplyDecimal(balance.Sub(purchaseHold))
			if affinityFound {
				affinityVersion = affinity.Version
				if affinity.OfferID == nil || *affinity.OfferID != c.ID {
					affinityVersion++
					if err := tx.Model(&affinity).Updates(map[string]any{"offer_id": c.ID, "version": affinityVersion, "updated_at": time.Now().UTC()}).Error; err != nil {
						return err
					}
				}
			} else {
				offerID := c.ID
				affinity = SupplyAffinity{APIKeyID: in.APIKeyID, ModelID: model.ID, OfferID: &offerID, Version: 1, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
				if err := tx.Create(&affinity).Error; err != nil {
					return err
				}
				affinityFound = true
			}
			rid := uuid.NewString()
			now := time.Now().UTC()
			reservation := SupplyReservation{ContractVersion: 1, ID: rid, APIKeyID: in.APIKeyID, RequestID: in.RequestID, RootReservationID: rootID, PreviousReservationID: previousID, Attempt: attempt, AffinityVersion: affinityVersion, ModelSlug: in.Model, ProviderID: c.ProviderID, OfferID: c.ID, OfferVersion: c.Version, Protocol: supplyProtocolFamily(upstreamProtocol), EntryProtocol: &in.Protocol, UpstreamModel: c.UpstreamModel, InputPrice: c.InputPrice, OutputPrice: c.OutputPrice, CachedInputPrice: c.CachedInputPrice, CacheWritePrice: c.CacheWritePrice, CacheWriteFlatPrice: c.CacheWriteFlatPrice, CacheWritePricingContract: pricingContract, CacheWrite5mPrice: c.CacheWrite5mPrice, CacheWrite1hPrice: c.CacheWrite1hPrice, CacheWrite30mPrice: c.CacheWrite30mPrice, CacheWrite12hPrice: c.CacheWrite12hPrice, MaxInputTokens: maxInput, MaxOutputTokens: maxOutput, EmployeeInputPrice: employeeInput, EmployeeOutputPrice: employeeOutput, EmployeeCachedInputPrice: employeeCached, EmployeeCacheWritePrice: employeeWrite, EmployeeCacheWriteFlatPrice: employeeFlat, EmployeeCacheWrite5mPrice: employee5m, EmployeeCacheWrite1hPrice: employee1h, EmployeeCacheWrite30mPrice: employee30m, EmployeeCacheWrite12hPrice: employee12h, EmployeeReservedAmount: employeeValue, ReservedAmount: purchaseValue, Status: "reserved", DispatchStatus: "prepared", CreatedAt: now, PreparedExpiresAt: now.Add(30 * time.Second)}
			if in.ContractVersion == 2 {
				contract, err := json.Marshal(reserveContract(in))
				if err != nil {
					return err
				}
				candidateJSON, err := json.Marshal(in.CandidateProtocols)
				if err != nil {
					return err
				}
				upstream, target, digest := upstreamProtocol, selectedURL, credentialDigest(c.APIKeyEncrypted)
				reservation.ContractVersion, reservation.CandidateProtocols, reservation.RequestContract = 2, candidateJSON, contract
				reservation.UpstreamProtocol, reservation.TargetBaseURL, reservation.TargetCredentialDigest = &upstream, &target, &digest
			}
			if err := tx.Model(&provider).Updates(map[string]any{"available_balance": afterValue, "updated_at": now}).Error; err != nil {
				return err
			}
			if err := tx.Create(&reservation).Error; err != nil {
				return err
			}
			if previous == nil {
				if err := ReserveSpendBudgetTx(tx, SpendBudgetReserveInput{ReservationID: rid, RequestID: in.RequestID, APIKeyID: in.APIKeyID, Amount: employeeHold, Now: now}); err != nil {
					return err
				}
			}
			ledger := SupplyLedger{ID: idcodec.New(), ProviderID: c.ProviderID, Kind: "reserve", Amount: mustNegative(purchaseValue), BalanceAfter: afterValue, ReservationID: &rid, CreatedAt: now}
			if err := tx.Create(&ledger).Error; err != nil {
				return err
			}
			plain, err := r.crypt.Decrypt(c.APIKeyEncrypted)
			if err != nil {
				return err
			}
			out = biz.SupplyReservation{ContractVersion: reservation.ContractVersion, EntryProtocol: in.Protocol, UpstreamProtocol: upstreamProtocol, Stream: in.Stream, ConversionContract: in.ConversionContract, BudgetMode: in.BudgetMode, ReservationID: rid, ProviderID: c.ProviderID, OfferID: c.ID, Protocol: reservation.Protocol, BaseURL: selectedURL, APIKey: plain, UpstreamModel: c.UpstreamModel, MaxInputTokens: maxInput, MaxOutputTokens: maxOutput, Attempt: attempt, AffinityVersion: affinityVersion}
			return nil
		}
		if previous != nil {
			root := previous.ID
			if previous.RootReservationID != nil {
				root = *previous.RootReservationID
			}
			if err := SettleSpendBudgetTx(tx, root, decimal.Zero, biz.SupplyOutcomeFailed, time.Now().UTC()); err != nil {
				return err
			}
			committedErr = apierr.New(apierr.ModelNotAvailable, "no failover provider is available")
			return nil
		}
		if in.ContractVersion == 2 && !routeFound {
			return apierr.New(apierr.ModelNotAvailable, "no compatible protocol route is available")
		}
		return apierr.New(apierr.InsufficientBalance, "no compatible provider has sufficient balance")
	})
	if err != nil {
		return nil, err
	}
	if committedErr != nil {
		return nil, committedErr
	}
	return &out, nil
}

func lockSupplyProvidersTx(tx *gorm.DB, providerIDs []int64) error {
	sort.Slice(providerIDs, func(i, j int) bool { return providerIDs[i] < providerIDs[j] })
	var last int64
	for _, id := range providerIDs {
		if id == last {
			continue
		}
		last = id
		var provider SupplyProvider
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id=?", id).Take(&provider).Error; err != nil {
			return err
		}
	}
	return nil
}

func selectSupplyCandidates(tx *gorm.DB, in biz.SupplyReserveInput, modelID int64, affinity SupplyAffinity, affinityFound bool, failed []int64) ([]supplyCandidate, error) {
	var rows []supplyCandidate
	// Keyless or zero-balance providers are filtered here as well: a model can
	// enter the snapshot through another healthy provider while this one would
	// still fail at dispatch. The per-candidate balance hold below remains the
	// precise check; the SQL one is an early exit for drained accounts.
	q := tx.Table("supply_model_offers AS o").Select("o.*,p.protocol AS provider_protocol,p.base_url,p.base_urls,p.api_key_encrypted,p.available_balance").Joins("JOIN supply_providers AS p ON p.id=o.provider_id").Joins("LEFT JOIN supply_offer_cooldowns AS cd ON cd.offer_id=o.id AND cd.retry_after>now()").Where("o.model_id=? AND o.enabled=true AND p.enabled=true AND o.weight>0 AND p.api_key_encrypted <> '' AND p.available_balance > 0 AND cd.offer_id IS NULL", modelID)
	if len(failed) > 0 {
		q = q.Where("o.provider_id NOT IN ?", failed)
	}
	// Default routing is purely offer-weight based: the highest weight wins and
	// ties break on the lowest offer ID, so every API key selects identically
	// and there is no per-key assignment. Only stateful requests
	// (RequireAffinity) prefer the offer that already holds their upstream
	// state, for example a previous response or conversation.
	if in.RequireAffinity && affinityFound && affinity.OfferID != nil {
		q = q.Clauses(clause.OrderBy{Expression: clause.Expr{SQL: "CASE WHEN o.id=? THEN 0 ELSE 1 END, o.weight DESC, o.id ASC", Vars: []any{*affinity.OfferID}}})
	} else {
		q = q.Order("o.weight DESC, o.id ASC")
	}
	err := q.Scan(&rows).Error
	return rows, err
}

func validateSupplyEntryExposure(row *SupplyReservation, exposed []string) error {
	if row.EntryProtocol == nil {
		if exposed != nil {
			return apierr.New(apierr.ModelProtocolUnsupported, "legacy reservation protocol cannot be verified")
		}
	} else if exposed == nil && row.UpstreamProtocol != nil && *row.EntryProtocol != *row.UpstreamProtocol {
		return apierr.New(apierr.ModelProtocolUnsupported, "converted protocol is no longer exposed")
	} else if !supplyPublicProtocolAllowed(exposed, *row.EntryProtocol) && !supplyDecisionEntryAllowed(exposed, biz.SupplyReserveInput{ContractVersion: row.ContractVersion, Protocol: *row.EntryProtocol, BudgetMode: decisionBudgetMode(row.RequestContract)}) {
		return apierr.New(apierr.ModelProtocolUnsupported, "model protocol is not exposed")
	}
	return nil
}

func (r *supplyRepo) supplyReservationView(tx *gorm.DB, row *SupplyReservation, exposed []string, out *biz.SupplyReservation) error {
	if err := validateSupplyEntryExposure(row, exposed); err != nil {
		return err
	}
	var p SupplyProvider
	providerQuery := tx
	if row.ContractVersion == 2 {
		providerQuery = providerQuery.Clauses(clause.Locking{Strength: "SHARE"})
	}
	if err := providerQuery.Where("id=?", row.ProviderID).Take(&p).Error; err != nil {
		return err
	}
	var contract supplyV2Contract
	if row.ContractVersion == 2 {
		var err error
		contract, err = validateSupplyV2Target(tx, row, &p)
		if err != nil {
			return err
		}
	}
	plain, err := r.crypt.Decrypt(p.APIKeyEncrypted)
	if err != nil {
		return err
	}
	*out = biz.SupplyReservation{ContractVersion: row.ContractVersion, ReservationID: row.ID, ProviderID: row.ProviderID, OfferID: row.OfferID, Protocol: row.Protocol, BaseURL: supplyBaseURLForProtocol(p, row.Protocol), APIKey: plain, UpstreamModel: row.UpstreamModel, MaxInputTokens: row.MaxInputTokens, MaxOutputTokens: row.MaxOutputTokens, Attempt: row.Attempt, AffinityVersion: row.AffinityVersion, Replayed: true}
	if row.ContractVersion == 2 {
		out.EntryProtocol, out.UpstreamProtocol, out.BaseURL = *row.EntryProtocol, *row.UpstreamProtocol, *row.TargetBaseURL
		out.Stream, out.ConversionContract, out.BudgetMode = contract.Stream, contract.Conversion, contract.BudgetMode
	}
	return nil
}

func releaseSupplyAttemptTx(tx *gorm.DB, row *SupplyReservation, outcome string) error {
	var p SupplyProvider
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", row.ProviderID).Take(&p).Error; err != nil {
		return err
	}
	reserved := decimal.RequireFromString(row.ReservedAmount.String())
	balance := decimal.RequireFromString(p.AvailableBalance.String()).Add(reserved)
	after, _ := supplyDecimal(balance)
	now := time.Now().UTC()
	if err := tx.Model(&p).Updates(map[string]any{"available_balance": after, "updated_at": now}).Error; err != nil {
		return err
	}
	zero := money.ZeroDecimal()
	if err := tx.Model(row).Updates(map[string]any{"status": "released", "outcome": outcome, "settled_amount": zero, "employee_settled_amount": zero, "settled_at": now}).Error; err != nil {
		return err
	}
	entry := SupplyLedger{ID: idcodec.New(), ProviderID: row.ProviderID, Kind: "release", Amount: row.ReservedAmount, BalanceAfter: after, SettledCost: &zero, ReservationID: &row.ID, CreatedAt: now}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&entry).Error
}

func (r *supplyRepo) Claim(ctx context.Context, in biz.SupplyClaimInput) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row SupplyReservation
		if err := tx.Where("id=? AND api_key_id=? AND request_id=?", in.ReservationID, in.APIKeyID, in.RequestID).Take(&row).Error; err != nil {
			return apierr.New(apierr.Conflict, "reservation cannot be claimed")
		}
		var model SupplyModel
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("slug=?", row.ModelSlug).Take(&model).Error; err != nil {
			return err
		}
		if decisionBudgetMode(row.RequestContract) == biz.SupplyBudgetDecisionInput && !supplyModelSupportsText(model.Modalities) {
			return apierr.New(apierr.ModelProtocolUnsupported, "decision model requires text modality")
		}
		exposed, err := decodeExposedProtocols(model.ExposedProtocols)
		if err != nil {
			return err
		}
		if err := validateSupplyEntryExposure(&row, exposed); err != nil {
			return err
		}
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", fmt.Sprintf("%d:%d", in.APIKeyID, model.ID)).Error; err != nil {
			return err
		}
		var affinity SupplyAffinity
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("api_key_id=? AND model_id=?", in.APIKeyID, model.ID).Take(&affinity).Error; err != nil {
			return apierr.New(apierr.Conflict, "reservation affinity is unavailable")
		}
		if affinity.OfferID == nil || *affinity.OfferID != row.OfferID || affinity.Version != row.AffinityVersion {
			return apierr.New(apierr.Conflict, "reservation affinity changed")
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND api_key_id=? AND request_id=?", in.ReservationID, in.APIKeyID, in.RequestID).Take(&row).Error; err != nil {
			return apierr.New(apierr.Conflict, "reservation cannot be claimed")
		}
		if row.Status != "reserved" || row.DispatchStatus != "prepared" || row.AffinityVersion != in.AffinityVersion || !time.Now().UTC().Before(row.PreparedExpiresAt) || affinity.OfferID == nil || *affinity.OfferID != row.OfferID || affinity.Version != row.AffinityVersion {
			return apierr.New(apierr.Conflict, "reservation cannot be claimed")
		}
		if row.ContractVersion == 2 {
			var provider SupplyProvider
			if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id=?", row.ProviderID).Take(&provider).Error; err != nil {
				return err
			}
			if _, err := validateSupplyV2Target(tx, &row, &provider); err != nil {
				return err
			}
		}
		res := tx.Model(&row).Where("dispatch_status='prepared'").Update("dispatch_status", "dispatched")
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return apierr.New(apierr.Conflict, "reservation was already claimed")
		}
		return nil
	})
}

func (r *supplyRepo) ReapPrepared(ctx context.Context, now time.Time, limit int) (int, error) {
	if limit <= 0 {
		limit = 100
	}
	var ids []string
	if err := r.data.primaryDB().WithContext(ctx).Model(&SupplyReservation{}).Where("status='reserved' AND dispatch_status='prepared' AND prepared_expires_at<=?", now).Order("prepared_expires_at").Limit(limit).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	count := 0
	for _, id := range ids {
		err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var snapshot SupplyReservation
			if err := tx.Where("id=?", id).Take(&snapshot).Error; err != nil {
				return err
			}
			var model SupplyModel
			if err := tx.Where("slug=?", snapshot.ModelSlug).Take(&model).Error; err != nil {
				return err
			}
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", fmt.Sprintf("%d:%d", snapshot.APIKeyID, model.ID)).Error; err != nil {
				return err
			}
			var affinity SupplyAffinity
			affinityErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("api_key_id=? AND model_id=?", snapshot.APIKeyID, model.ID).Take(&affinity).Error
			if affinityErr != nil && !errors.Is(affinityErr, gorm.ErrRecordNotFound) {
				return affinityErr
			}
			var row SupplyReservation
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND status='reserved' AND dispatch_status='prepared' AND prepared_expires_at<=?", id, now).Take(&row).Error; errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			} else if err != nil {
				return err
			}
			if err := releaseSupplyAttemptTx(tx, &row, biz.SupplyOutcomeFailed); err != nil {
				return err
			}
			root := row.ID
			if row.RootReservationID != nil {
				root = *row.RootReservationID
			}
			if err := SettleSpendBudgetTx(tx, root, decimal.Zero, biz.SupplyOutcomeFailed, now); err != nil {
				return err
			}
			count++
			return nil
		})
		if err != nil {
			return count, err
		}
	}
	return count, nil
}
