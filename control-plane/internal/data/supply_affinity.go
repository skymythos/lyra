package data

import (
	"context"
	"errors"
	"fmt"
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

func (r *supplyRepo) Reserve(ctx context.Context, in biz.SupplyReserveInput) (*biz.SupplyReservation, error) {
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
		if err := tx.Where("slug=?", in.Model).Take(&model).Error; err != nil {
			return err
		}
		lockKey := fmt.Sprintf("%d:%d", in.APIKeyID, model.ID)
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", lockKey).Error; err != nil {
			return err
		}

		if in.PreviousReservationID == "" {
			var existing SupplyReservation
			if err := tx.Where("api_key_id=? AND request_id=?", in.APIKeyID, in.RequestID).Order("attempt DESC").Take(&existing).Error; err == nil {
				if existing.APIKeyID != in.APIKeyID || existing.ModelSlug != in.Model || !protocolCompatible(existing.Protocol, in.Protocol) {
					return apierr.New(apierr.Conflict, "request_id belongs to a different reservation")
				}
				return r.supplyReservationView(tx, &existing, true, &out)
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}

		var affinity SupplyAffinity
		affinityFound := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("api_key_id=? AND model_id=?", in.APIKeyID, model.ID).Take(&affinity).Error == nil
		attempt, affinityVersion := 1, int64(1)
		var previous *SupplyReservation
		staleRetry := false
		failedProviders := []int64{}
		if in.PreviousReservationID != "" {
			var p SupplyReservation
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND api_key_id=? AND request_id=?", in.PreviousReservationID, in.APIKeyID, in.RequestID).Take(&p).Error; err != nil {
				return apierr.New(apierr.Conflict, "previous reservation does not belong to request")
			}
			if p.APIKeyID != in.APIKeyID || p.ModelSlug != in.Model || !protocolCompatible(p.Protocol, in.Protocol) {
				return apierr.New(apierr.Conflict, "previous reservation does not match retry")
			}
			var child SupplyReservation
			if err := tx.Where("previous_reservation_id=?", p.ID).Take(&child).Error; err == nil {
				return r.supplyReservationView(tx, &child, true, &out)
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if p.Status != "reserved" || p.DispatchStatus != "dispatched" {
				return apierr.New(apierr.Conflict, "previous reservation is already finalized")
			}
			previous = &p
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
		for i := range candidates {
			c := &candidates[i]
			if staleRetry && (affinity.OfferID == nil || c.ID != *affinity.OfferID) {
				return apierr.New(apierr.Conflict, "affinity changed before retry")
			}
			selectedURL := supplyBaseURLForProtocol(SupplyProvider{Protocol: c.ProviderProtocol, BaseURL: c.BaseURL, BaseURLs: c.BaseURLs}, in.Protocol)
			if selectedURL == "" || !supplyOfferProtocol(c.Protocols, c.ProviderProtocol, in.Protocol) {
				continue
			}
			maxInput, maxOutput := c.MaxInputTokens, c.MaxOutputTokens
			if in.InputBound != nil {
				if *in.InputBound > maxInput {
					continue
				}
				maxInput = *in.InputBound
			}
			if in.MaxOutputTokens != nil {
				if *in.MaxOutputTokens > maxOutput {
					continue
				}
				maxOutput = *in.MaxOutputTokens
			}
			purchaseHold := supplyPriceHold(c.InputPrice, c.OutputPrice, c.CachedInputPrice, maxInput, maxOutput)
			var provider SupplyProvider
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", c.ProviderID).Take(&provider).Error; err != nil {
				return err
			}
			balance := decimal.RequireFromString(provider.AvailableBalance.String())
			if balance.LessThan(purchaseHold) {
				continue
			}
			employeeInput, employeeOutput, employeeCached := model.EmployeeInputPrice, model.EmployeeOutputPrice, model.EmployeeCachedInputPrice
			rootID, previousID := (*string)(nil), (*string)(nil)
			if previous != nil {
				previousID = &previous.ID
				rootID = previous.RootReservationID
				if rootID == nil {
					v := previous.ID
					rootID = &v
				}
				var root SupplyReservation
				if err := tx.Where("id=?", *rootID).Take(&root).Error; err != nil {
					return err
				}
				employeeInput, employeeOutput, employeeCached = root.EmployeeInputPrice, root.EmployeeOutputPrice, root.EmployeeCachedInputPrice
			}
			employeeHold := supplyPriceHold(employeeInput, employeeOutput, employeeCached, maxInput, maxOutput)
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
			reservation := SupplyReservation{ID: rid, APIKeyID: in.APIKeyID, RequestID: in.RequestID, RootReservationID: rootID, PreviousReservationID: previousID, Attempt: attempt, AffinityVersion: affinityVersion, ModelSlug: in.Model, ProviderID: c.ProviderID, OfferID: c.ID, OfferVersion: c.Version, Protocol: supplyProtocolFamily(in.Protocol), UpstreamModel: c.UpstreamModel, InputPrice: c.InputPrice, OutputPrice: c.OutputPrice, CachedInputPrice: c.CachedInputPrice, MaxInputTokens: maxInput, MaxOutputTokens: maxOutput, EmployeeInputPrice: employeeInput, EmployeeOutputPrice: employeeOutput, EmployeeCachedInputPrice: employeeCached, EmployeeReservedAmount: employeeValue, ReservedAmount: purchaseValue, Status: "reserved", DispatchStatus: "prepared", CreatedAt: now, PreparedExpiresAt: now.Add(30 * time.Second)}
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
			out = biz.SupplyReservation{ReservationID: rid, ProviderID: c.ProviderID, OfferID: c.ID, Protocol: reservation.Protocol, BaseURL: selectedURL, APIKey: plain, UpstreamModel: c.UpstreamModel, MaxInputTokens: maxInput, MaxOutputTokens: maxOutput, Attempt: attempt, AffinityVersion: affinityVersion}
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
	q := tx.Table("supply_model_offers AS o").Select("o.*,p.protocol AS provider_protocol,p.base_url,p.base_urls,p.api_key_encrypted,p.available_balance").Joins("JOIN supply_providers AS p ON p.id=o.provider_id").Joins("LEFT JOIN supply_offer_cooldowns AS cd ON cd.offer_id=o.id AND cd.retry_after>now()").Where("o.model_id=? AND o.enabled=true AND p.enabled=true AND o.weight>0 AND cd.offer_id IS NULL", modelID)
	if len(failed) > 0 {
		q = q.Where("o.provider_id NOT IN ?", failed)
		if affinityFound && affinity.OfferID != nil {
			q = q.Clauses(clause.OrderBy{Expression: clause.Expr{SQL: "CASE WHEN o.id=? THEN 0 ELSE 1 END, o.weight DESC, random()", Vars: []any{*affinity.OfferID}}})
		} else {
			q = q.Order("o.weight DESC, random()")
		}
	} else if affinityFound && affinity.OfferID != nil {
		q = q.Clauses(clause.OrderBy{Expression: clause.Expr{SQL: "CASE WHEN o.id=? THEN 0 ELSE 1 END, o.weight DESC, random()", Vars: []any{*affinity.OfferID}}})
	} else {
		q = q.Order("-ln(GREATEST(random(),0.000000001))/o.weight")
	}
	err := q.Scan(&rows).Error
	return rows, err
}

func (r *supplyRepo) supplyReservationView(tx *gorm.DB, row *SupplyReservation, replayed bool, out *biz.SupplyReservation) error {
	var p SupplyProvider
	if err := tx.Where("id=?", row.ProviderID).Take(&p).Error; err != nil {
		return err
	}
	plain, err := r.crypt.Decrypt(p.APIKeyEncrypted)
	if err != nil {
		return err
	}
	*out = biz.SupplyReservation{ReservationID: row.ID, ProviderID: row.ProviderID, OfferID: row.OfferID, Protocol: row.Protocol, BaseURL: supplyBaseURLForProtocol(p, row.Protocol), APIKey: plain, UpstreamModel: row.UpstreamModel, MaxInputTokens: row.MaxInputTokens, MaxOutputTokens: row.MaxOutputTokens, Attempt: row.Attempt, AffinityVersion: row.AffinityVersion, Replayed: replayed}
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

func (r *supplyRepo) ResetAffinity(ctx context.Context, apiKeyID, modelID int64) (bool, error) {
	var deleted bool
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", fmt.Sprintf("%d:%d", apiKeyID, modelID)).Error; err != nil {
			return err
		}
		var n int64
		if err := tx.Model(&APIKey{}).Where("id=?", apiKeyID).Count(&n).Error; err != nil || n != 1 {
			if err != nil {
				return err
			}
			return apierr.New(apierr.ResourceNotFound, "api key not found")
		}
		if err := tx.Model(&SupplyModel{}).Where("id=?", modelID).Count(&n).Error; err != nil || n != 1 {
			if err != nil {
				return err
			}
			return apierr.New(apierr.ResourceNotFound, "logical model not found")
		}
		res := tx.Model(&SupplyAffinity{}).Where("api_key_id=? AND model_id=?", apiKeyID, modelID).Updates(map[string]any{"offer_id": nil, "version": gorm.Expr("version + 1"), "updated_at": time.Now().UTC()})
		deleted = res.RowsAffected > 0
		return res.Error
	})
	return deleted, err
}

func (r *supplyRepo) Claim(ctx context.Context, in biz.SupplyClaimInput) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row SupplyReservation
		if err := tx.Where("id=? AND api_key_id=? AND request_id=?", in.ReservationID, in.APIKeyID, in.RequestID).Take(&row).Error; err != nil {
			return apierr.New(apierr.Conflict, "reservation cannot be claimed")
		}
		var model SupplyModel
		if err := tx.Where("slug=?", row.ModelSlug).Take(&model).Error; err != nil {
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
