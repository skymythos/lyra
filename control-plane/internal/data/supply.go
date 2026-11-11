package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type supplyRepo struct {
	data                      *Data
	crypt                     *configcrypt.Manager
	decisionProjectionEnabled bool
}

// SupplyRepoOptions freezes startup-only supply projection controls.
type SupplyRepoOptions struct {
	DecisionProjectionEnabled bool
}

func NewSupplyRepo(data *Data, crypt *configcrypt.Manager, options ...SupplyRepoOptions) biz.SupplyRepo {
	repo := &supplyRepo{data: data, crypt: crypt}
	if len(options) > 0 {
		repo.decisionProjectionEnabled = options[0].DecisionProjectionEnabled
	}
	return repo
}

func (r *supplyRepo) SupplyProjection(ctx context.Context) (bool, []string, map[string][]string, error) {
	var providerCount, modelCount int64
	if err := r.data.primaryDB().WithContext(ctx).Model(&SupplyProvider{}).Count(&providerCount).Error; err != nil {
		return false, nil, nil, err
	}
	if err := r.data.primaryDB().WithContext(ctx).Model(&SupplyModel{}).Count(&modelCount).Error; err != nil {
		return false, nil, nil, err
	}
	type row struct {
		Slug, Protocol                           string
		Protocols, BaseURLs, ExposedProtocols    []byte
		Modalities                               []byte
		BaseURL                                  string
		Weight                                   int
		MaxInputTokens                           int64
		MaxBillableInputTokens                   *int64
		OutputPrice, EmployeeOutputPrice         money.Decimal
		CacheWritePrice, EmployeeCacheWritePrice *money.Decimal
		CacheWritePricingContract                string
		CacheWrite5mPrice                        *money.Decimal `gorm:"column:cache_write_5m_price"`
		CacheWrite1hPrice                        *money.Decimal `gorm:"column:cache_write_1h_price"`
		CacheWrite30mPrice                       *money.Decimal `gorm:"column:cache_write_30m_price"`
		CacheWrite12hPrice                       *money.Decimal `gorm:"column:cache_write_12h_price"`
		EmployeeCacheWrite5mPrice                *money.Decimal `gorm:"column:employee_cache_write_5m_price"`
		EmployeeCacheWrite1hPrice                *money.Decimal `gorm:"column:employee_cache_write_1h_price"`
		EmployeeCacheWrite30mPrice               *money.Decimal `gorm:"column:employee_cache_write_30m_price"`
		EmployeeCacheWrite12hPrice               *money.Decimal `gorm:"column:employee_cache_write_12h_price"`
	}
	var rows []row
	// Zero-weight offers and keyless or zero-balance providers cannot serve traffic, so their offers
	// are excluded up front: a model whose every provider fails these checks
	// drops out of the gateway snapshot entirely instead of admitting requests
	// that would fail at dispatch.
	if err := r.data.primaryDB().WithContext(ctx).Table("supply_models AS m").Select("DISTINCT m.slug, m.modalities, p.protocol, p.base_url, p.base_urls, o.protocols, m.exposed_protocols, o.weight, o.max_input_tokens, o.max_billable_input_tokens, o.output_price, o.cache_write_price, m.employee_output_price, m.employee_cache_write_price, o.cache_write_pricing_contract, o.cache_write_5m_price, o.cache_write_1h_price, o.cache_write_30m_price, o.cache_write_12h_price, m.employee_cache_write_5m_price, m.employee_cache_write_1h_price, m.employee_cache_write_30m_price, m.employee_cache_write_12h_price").Joins("LEFT JOIN supply_model_offers AS o ON o.model_id=m.id").Joins("LEFT JOIN supply_providers AS p ON p.id=o.provider_id").Where("o.enabled=true AND o.weight>0 AND p.enabled=true AND p.api_key_encrypted <> '' AND p.available_balance > 0").Order("m.slug").Scan(&rows).Error; err != nil {
		return false, nil, nil, err
	}
	slugs := make([]string, 0)
	protocols := map[string][]string{}
	seen := map[string]bool{}
	for _, row := range rows {
		exposed, err := decodeExposedProtocols(row.ExposedProtocols)
		if err != nil {
			return false, nil, nil, err
		}
		provider := SupplyProvider{Protocol: row.Protocol, BaseURL: row.BaseURL, BaseURLs: row.BaseURLs}
		quote := decisionProjectionQuote{Enabled: r.decisionProjectionEnabled && supplyModelSupportsText(row.Modalities), Weight: row.Weight, MaxInputTokens: row.MaxInputTokens,
			MaxBillableInputTokens: row.MaxBillableInputTokens, OutputPrice: row.OutputPrice, EmployeeOutputPrice: row.EmployeeOutputPrice,
			CacheWritePrice: row.CacheWritePrice, EmployeeCacheWritePrice: row.EmployeeCacheWritePrice, CacheWritePricingContract: row.CacheWritePricingContract,
			CacheWrite5mPrice: row.CacheWrite5mPrice, CacheWrite1hPrice: row.CacheWrite1hPrice, CacheWrite30mPrice: row.CacheWrite30mPrice, CacheWrite12hPrice: row.CacheWrite12hPrice,
			EmployeeCacheWrite5mPrice: row.EmployeeCacheWrite5mPrice, EmployeeCacheWrite1hPrice: row.EmployeeCacheWrite1hPrice, EmployeeCacheWrite30mPrice: row.EmployeeCacheWrite30mPrice, EmployeeCacheWrite12hPrice: row.EmployeeCacheWrite12hPrice}
		protocols[row.Slug] = appendUniqueSupply(protocols[row.Slug], supplyProjectedProtocols(provider, row.Protocols, exposed, quote)...)
		if len(protocols[row.Slug]) == 0 {
			delete(protocols, row.Slug)
			continue
		}
		if len(protocols[row.Slug]) > 0 && !seen[row.Slug] {
			seen[row.Slug] = true
			slugs = append(slugs, row.Slug)
		}
	}
	return providerCount > 0 || modelCount > 0, slugs, protocols, nil
}

func appendUniqueSupply(values []string, additions ...string) []string {
	for _, a := range additions {
		found := false
		for _, v := range values {
			if v == a {
				found = true
				break
			}
		}
		if !found {
			values = append(values, a)
		}
	}
	return values
}

func supplyDecimal(value decimal.Decimal) (money.Decimal, error) {
	return money.ParseDecimal(value.String())
}

func supplyProvider(row *SupplyProvider, decrypted bool, key string) biz.SupplyProvider {
	baseURLs := decodeSupplyBaseURLs(row.BaseURLs)
	if len(baseURLs) == 0 && strings.TrimSpace(row.BaseURL) != "" && supplyProtocolFamilyValid(row.Protocol) {
		baseURLs[row.Protocol] = row.BaseURL
	}
	protocols := biz.SupplyProtocolsForBaseURLs(baseURLs)
	return biz.SupplyProvider{ID: row.ID, Name: row.Name, Slug: row.Slug, Vendor: row.Vendor, Protocols: protocols, Protocol: row.Protocol, BaseURLs: baseURLs,
		BaseURL: row.BaseURL, APIKey: key, APIKeyConfigured: row.APIKeyEncrypted != "", Enabled: row.Enabled,
		AvailableBalance: row.AvailableBalance.String(), CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}

func (r *supplyRepo) ListProviders(ctx context.Context) ([]biz.SupplyProvider, error) {
	var rows []SupplyProvider
	if err := r.data.primaryDB().WithContext(ctx).Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]biz.SupplyProvider, 0, len(rows))
	for i := range rows {
		out = append(out, supplyProvider(&rows[i], false, ""))
	}
	return out, nil
}

func (r *supplyRepo) UpsertProvider(ctx context.Context, in biz.SupplyProvider) (*biz.SupplyProvider, error) {
	if len(in.BaseURLs) == 0 && supplyProtocolFamilyValid(in.Protocol) && strings.TrimSpace(in.BaseURL) != "" {
		in.BaseURLs = map[string]string{in.Protocol: strings.TrimSpace(in.BaseURL)}
	}
	if len(in.BaseURLs) > 0 {
		in.Protocols = biz.SupplyProtocolsForBaseURLs(in.BaseURLs)
		if !supplyProtocolFamilyValid(in.Protocol) || strings.TrimSpace(in.BaseURLs[in.Protocol]) == "" {
			for _, family := range []string{"openai", "anthropic", "gemini", "typesafe"} {
				if strings.TrimSpace(in.BaseURLs[family]) != "" {
					in.Protocol = family
					break
				}
			}
		}
		in.BaseURL = strings.TrimSpace(in.BaseURLs[in.Protocol])
	}
	now := time.Now().UTC()
	var stored SupplyProvider
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if in.ID == 0 {
			if strings.TrimSpace(in.APIKey) == "" {
				return fmt.Errorf("api_key is required for a new provider")
			}
			encrypted, err := r.crypt.Encrypt(in.APIKey)
			if err != nil {
				return err
			}
			stored = SupplyProvider{ID: idcodec.New(), Name: in.Name, Slug: supplyStoredSlug(in), Vendor: in.Vendor, Protocols: supplyJSON(in.Protocols), Protocol: in.Protocol, BaseURL: in.BaseURL, BaseURLs: supplyBaseURLsJSON(in.BaseURLs), APIKeyEncrypted: encrypted, Enabled: in.Enabled, AvailableBalance: money.ZeroDecimal(), CreatedAt: now, UpdatedAt: now}
			return tx.Create(&stored).Error
		}
		if err := tx.Where("id = ?", in.ID).Take(&stored).Error; err != nil {
			return err
		}
		if in.Slug != "" && in.Slug != stored.Slug {
			return apierr.New(apierr.ValidationFailed, "provider slug is immutable")
		}
		var bindings []SupplyModelOffer
		if err := tx.Where("provider_id=?", in.ID).Find(&bindings).Error; err != nil {
			return err
		}
		proposed := stored
		proposed.Protocols = supplyJSON(in.Protocols)
		proposed.BaseURLs = supplyBaseURLsJSON(in.BaseURLs)
		for _, binding := range bindings {
			if err := validateProviderOffer(proposed, biz.SupplyOffer{Protocols: decodeAllowedModels(binding.Protocols)}); err != nil {
				return apierr.New(apierr.ProviderProtocolInUse, "provider protocols are still used by model bindings")
			}
		}
		updates := map[string]any{"vendor": in.Vendor, "protocols": supplyJSON(in.Protocols), "name": in.Name, "protocol": in.Protocol, "base_url": in.BaseURL, "base_urls": supplyBaseURLsJSON(in.BaseURLs), "enabled": in.Enabled, "updated_at": now}
		if strings.TrimSpace(in.APIKey) != "" {
			encrypted, err := r.crypt.Encrypt(in.APIKey)
			if err != nil {
				return err
			}
			updates["api_key_encrypted"] = encrypted
		}
		if err := tx.Model(&stored).Updates(updates).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", in.ID).Take(&stored).Error
	})
	if err != nil {
		return nil, err
	}
	out := supplyProvider(&stored, false, "")
	return &out, nil
}

func toSupplyLedger(row *SupplyLedger) biz.SupplyLedgerEntry {
	out := biz.SupplyLedgerEntry{ID: row.ID, ProviderID: row.ProviderID, Kind: row.Kind, Amount: row.Amount.String(), BalanceAfter: row.BalanceAfter.String(), CreatedAt: row.CreatedAt}
	if row.IdempotencyKey != nil {
		out.IdempotencyKey = *row.IdempotencyKey
	}
	if row.ReservationID != nil {
		out.ReservationID = *row.ReservationID
	}
	if row.SettledCost != nil {
		out.SettledCost = row.SettledCost.String()
	}
	return out
}

func (r *supplyRepo) CreditProvider(ctx context.Context, providerID int64, amount money.Decimal, key string) (*biz.SupplyLedgerEntry, error) {
	return r.applyProviderBalanceChange(ctx, providerID, amount, key, "credit")
}

// AdjustProvider sets the balance to an exact target (e.g. the amount
// reported by the upstream probe) and records the computed signed delta as an
// 'adjustment' ledger entry. Computing the delta inside the locked
// transaction keeps the audit amount exact instead of trusting a client-side
// rounded value.
func (r *supplyRepo) AdjustProvider(ctx context.Context, providerID int64, target money.Decimal, key string) (*biz.SupplyLedgerEntry, error) {
	var stored SupplyLedger
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var provider SupplyProvider
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", providerID).Take(&provider).Error; err != nil {
			return err
		}
		// Idempotency replays match on the recorded target balance: resending
		// the same key with the same target is a no-op.
		if err := tx.Where("provider_id = ? AND idempotency_key = ?", providerID, key).Take(&stored).Error; err == nil {
			if stored.BalanceAfter.String() != target.String() {
				return apierr.New(apierr.IdempotencyPayloadMismatch, "idempotency key was used for a different target balance")
			}
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		current, err := decimal.NewFromString(provider.AvailableBalance.String())
		if err != nil {
			return err
		}
		targetValue, err := decimal.NewFromString(target.String())
		if err != nil {
			return err
		}
		delta := targetValue.Sub(current)
		balanceValue, err := supplyDecimal(targetValue)
		if err != nil {
			return err
		}
		if delta.IsZero() {
			stored = SupplyLedger{ProviderID: providerID, Kind: "adjustment", BalanceAfter: balanceValue, CreatedAt: time.Now().UTC()}
			return nil
		}
		if err := tx.Model(&provider).Updates(map[string]any{"available_balance": balanceValue, "updated_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		deltaValue, err := supplyDecimal(delta)
		if err != nil {
			return err
		}
		idem := key
		stored = SupplyLedger{ID: idcodec.New(), ProviderID: providerID, Kind: "adjustment", Amount: deltaValue, BalanceAfter: balanceValue, IdempotencyKey: &idem, CreatedAt: time.Now().UTC()}
		return tx.Create(&stored).Error
	})
	if err != nil {
		return nil, err
	}
	out := toSupplyLedger(&stored)
	return &out, nil
}

func (r *supplyRepo) applyProviderBalanceChange(ctx context.Context, providerID int64, amount money.Decimal, key, kind string) (*biz.SupplyLedgerEntry, error) {
	var stored SupplyLedger
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var provider SupplyProvider
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", providerID).Take(&provider).Error; err != nil {
			return err
		}
		if err := tx.Where("provider_id = ? AND idempotency_key = ?", providerID, key).Take(&stored).Error; err == nil {
			if stored.Amount.String() != amount.String() {
				return apierr.New(apierr.IdempotencyPayloadMismatch, "idempotency key was used for a different amount")
			}
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		current, err := decimal.NewFromString(provider.AvailableBalance.String())
		if err != nil {
			return err
		}
		delta, err := decimal.NewFromString(amount.String())
		if err != nil {
			return err
		}
		balance := current.Add(delta)
		if balance.IsNegative() {
			return apierr.New(apierr.ValidationFailed, "adjustment would take the balance below zero")
		}
		balanceValue, err := supplyDecimal(balance)
		if err != nil {
			return err
		}
		if err := tx.Model(&provider).Updates(map[string]any{"available_balance": balanceValue, "updated_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
		idem := key
		stored = SupplyLedger{ID: idcodec.New(), ProviderID: providerID, Kind: kind, Amount: amount, BalanceAfter: balanceValue, IdempotencyKey: &idem, CreatedAt: time.Now().UTC()}
		return tx.Create(&stored).Error
	})
	if err != nil {
		return nil, err
	}
	out := toSupplyLedger(&stored)
	return &out, nil
}

func (r *supplyRepo) ListLedger(ctx context.Context, providerID int64) ([]biz.SupplyLedgerEntry, error) {
	var rows []SupplyLedger
	if err := r.data.primaryDB().WithContext(ctx).Where("provider_id = ?", providerID).Order("created_at DESC, id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]biz.SupplyLedgerEntry, 0, len(rows))
	for i := range rows {
		out = append(out, toSupplyLedger(&rows[i]))
	}
	return out, nil
}

func toSupplyOffer(row *SupplyModelOffer, providerName, protocol string) biz.SupplyOffer {
	return biz.SupplyOffer{Protocols: decodeAllowedModels(row.Protocols), ID: row.ID, ModelID: row.ModelID, ProviderID: row.ProviderID, ProviderName: providerName, Protocol: protocol, UpstreamModel: row.UpstreamModel, InputPrice: row.InputPrice, OutputPrice: row.OutputPrice, CachedInputPrice: row.CachedInputPrice, CacheWritePrice: row.CacheWritePrice, CacheWriteFlatPrice: row.CacheWriteFlatPrice, CacheWritePricingContract: row.CacheWritePricingContract, CacheWrite5mPrice: row.CacheWrite5mPrice, CacheWrite1hPrice: row.CacheWrite1hPrice, CacheWrite30mPrice: row.CacheWrite30mPrice, CacheWrite12hPrice: row.CacheWrite12hPrice, Weight: row.Weight, MaxInputTokens: row.MaxInputTokens, MaxOutputTokens: row.MaxOutputTokens, MaxBillableInputTokens: row.MaxBillableInputTokens, Enabled: row.Enabled, Version: row.Version, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}
}

func (r *supplyRepo) ListModels(ctx context.Context) ([]biz.SupplyModel, error) {
	var models []SupplyModel
	if err := r.data.primaryDB().WithContext(ctx).Order("slug").Find(&models).Error; err != nil {
		return nil, err
	}
	type joined struct {
		SupplyModelOffer
		ProviderName string
		Protocol     string
	}
	var offers []joined
	if err := r.data.primaryDB().WithContext(ctx).Table("supply_model_offers AS o").Select("o.*, p.name AS provider_name, p.protocol").Joins("JOIN supply_providers AS p ON p.id=o.provider_id").Order("o.weight DESC, o.id").Scan(&offers).Error; err != nil {
		return nil, err
	}
	byModel := map[int64][]biz.SupplyOffer{}
	for i := range offers {
		byModel[offers[i].ModelID] = append(byModel[offers[i].ModelID], toSupplyOffer(&offers[i].SupplyModelOffer, offers[i].ProviderName, offers[i].Protocol))
	}
	out := make([]biz.SupplyModel, 0, len(models))
	for i := range models {
		exposed, err := decodeExposedProtocols(models[i].ExposedProtocols)
		if err != nil {
			return nil, err
		}
		out = append(out, biz.SupplyModel{ExposedProtocols: exposed, EmployeeInputPrice: &models[i].EmployeeInputPrice, EmployeeOutputPrice: &models[i].EmployeeOutputPrice, EmployeeCachedInputPrice: &models[i].EmployeeCachedInputPrice, EmployeeCacheWritePrice: models[i].EmployeeCacheWritePrice, EmployeeCacheWriteFlatPrice: models[i].EmployeeCacheWriteFlatPrice, EmployeeCacheWrite5mPrice: models[i].EmployeeCacheWrite5mPrice, EmployeeCacheWrite1hPrice: models[i].EmployeeCacheWrite1hPrice, EmployeeCacheWrite30mPrice: models[i].EmployeeCacheWrite30mPrice, EmployeeCacheWrite12hPrice: models[i].EmployeeCacheWrite12hPrice, ID: models[i].ID, Slug: models[i].Slug, DisplayName: models[i].DisplayName, Modalities: decodeSupplyModalities(models[i].Modalities), ContextWindow: models[i].ContextWindow, Manufacturer: models[i].Manufacturer, ManufacturerSource: models[i].ManufacturerSource, Offers: byModel[models[i].ID], CreatedAt: models[i].CreatedAt, UpdatedAt: models[i].UpdatedAt})
	}
	return out, nil
}

func (r *supplyRepo) GetModel(ctx context.Context, id int64) (*biz.SupplyModel, error) {
	var row SupplyModel
	if err := r.data.primaryDB().WithContext(ctx).Where("id=?", id).Take(&row).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, apierr.New(apierr.ResourceNotFound, "model not found")
		}
		return nil, err
	}
	exposed, err := decodeExposedProtocols(row.ExposedProtocols)
	if err != nil {
		return nil, err
	}
	return &biz.SupplyModel{ExposedProtocols: exposed, EmployeeInputPrice: &row.EmployeeInputPrice, EmployeeOutputPrice: &row.EmployeeOutputPrice, EmployeeCachedInputPrice: &row.EmployeeCachedInputPrice, EmployeeCacheWritePrice: row.EmployeeCacheWritePrice, EmployeeCacheWriteFlatPrice: row.EmployeeCacheWriteFlatPrice, EmployeeCacheWrite5mPrice: row.EmployeeCacheWrite5mPrice, EmployeeCacheWrite1hPrice: row.EmployeeCacheWrite1hPrice, EmployeeCacheWrite30mPrice: row.EmployeeCacheWrite30mPrice, EmployeeCacheWrite12hPrice: row.EmployeeCacheWrite12hPrice, ID: row.ID, Slug: row.Slug, DisplayName: row.DisplayName, Modalities: decodeSupplyModalities(row.Modalities), ContextWindow: row.ContextWindow, Manufacturer: row.Manufacturer, ManufacturerSource: row.ManufacturerSource, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt}, nil
}

func (r *supplyRepo) CountProviderOffers(ctx context.Context, providerID int64) (int64, error) {
	var n int64
	err := r.data.primaryDB().WithContext(ctx).Model(&SupplyModelOffer{}).Where("provider_id=?", providerID).Count(&n).Error
	return n, err
}

func (r *supplyRepo) CountProviderLedger(ctx context.Context, providerID int64) (int64, error) {
	var n int64
	err := r.data.primaryDB().WithContext(ctx).Model(&SupplyLedger{}).Where("provider_id=?", providerID).Count(&n).Error
	return n, err
}

func (r *supplyRepo) CountModelOffers(ctx context.Context, modelID int64) (int64, error) {
	var n int64
	err := r.data.primaryDB().WithContext(ctx).Model(&SupplyModelOffer{}).Where("model_id=?", modelID).Count(&n).Error
	return n, err
}

func (r *supplyRepo) CountOfferReservations(ctx context.Context, offerID int64) (int64, error) {
	var n int64
	err := r.data.primaryDB().WithContext(ctx).Model(&SupplyReservation{}).Where("offer_id=?", offerID).Count(&n).Error
	return n, err
}

func (r *supplyRepo) DeleteProvider(ctx context.Context, providerID int64) error {
	res := r.data.primaryDB().WithContext(ctx).Where("id=?", providerID).Delete(&SupplyProvider{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

func (r *supplyRepo) DeleteModel(ctx context.Context, modelID int64) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("model_id=?", modelID).Delete(&SupplyAffinity{}).Error; err != nil {
			return err
		}
		res := tx.Where("id=?", modelID).Delete(&SupplyModel{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
}

func (r *supplyRepo) DeleteOffer(ctx context.Context, offerID int64) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("offer_id=?", offerID).Delete(&SupplyAffinity{}).Error; err != nil {
			return err
		}
		if err := tx.Where("offer_id=?", offerID).Delete(&SupplyOfferCooldown{}).Error; err != nil {
			return err
		}
		res := tx.Where("id=?", offerID).Delete(&SupplyModelOffer{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
}

func (r *supplyRepo) UpsertModel(ctx context.Context, in biz.SupplyModel) (*biz.SupplyModel, error) {
	now := time.Now().UTC()
	price := func(value *money.Decimal) money.Decimal {
		if value == nil {
			return money.ZeroDecimal()
		}
		return *value
	}
	row := SupplyModel{ID: in.ID, Slug: in.Slug, DisplayName: in.DisplayName, Modalities: supplyJSON(in.Modalities), ContextWindow: in.ContextWindow, EmployeeInputPrice: price(in.EmployeeInputPrice), EmployeeOutputPrice: price(in.EmployeeOutputPrice), EmployeeCachedInputPrice: price(in.EmployeeCachedInputPrice), EmployeeCacheWritePrice: in.EmployeeCacheWritePrice, EmployeeCacheWriteFlatPrice: in.EmployeeCacheWriteFlatPrice, EmployeeCacheWrite5mPrice: in.EmployeeCacheWrite5mPrice, EmployeeCacheWrite1hPrice: in.EmployeeCacheWrite1hPrice, EmployeeCacheWrite30mPrice: in.EmployeeCacheWrite30mPrice, EmployeeCacheWrite12hPrice: in.EmployeeCacheWrite12hPrice, Manufacturer: in.Manufacturer, ManufacturerSource: in.ManufacturerSource, CreatedAt: now, UpdatedAt: now}
	if in.ExposedProtocols != nil {
		row.ExposedProtocols = supplyJSON(in.ExposedProtocols)
	}
	if len(row.Modalities) == 0 || string(row.Modalities) == "[]" {
		row.Modalities = supplyJSON([]string{"text"})
	}
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if row.ID == 0 {
			if err := lockSupplyModelSlugsTx(tx, []string{row.Slug}); err != nil {
				return err
			}
			row.ID = idcodec.New()
			return tx.Create(&row).Error
		}
		var identity SupplyModel
		if err := tx.Select("slug").Where("id=?", row.ID).Take(&identity).Error; err != nil {
			return err
		}
		if identity.Slug != row.Slug {
			return apierr.New(apierr.ValidationFailed, "model id is immutable")
		}
		if err := lockSupplyModelSlugsTx(tx, []string{identity.Slug}); err != nil {
			return err
		}
		var existing SupplyModel
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", row.ID).Take(&existing).Error; err != nil {
			return err
		}
		if existing.Slug != row.Slug {
			return apierr.New(apierr.ValidationFailed, "model id is immutable")
		}
		effective := existing
		effective.Modalities = row.Modalities
		effective.EmployeeOutputPrice = row.EmployeeOutputPrice
		if in.EmployeeCacheWritePriceSet || in.EmployeeCacheWritePrice != nil {
			effective.EmployeeCacheWritePrice = row.EmployeeCacheWritePrice
		}
		if in.EmployeeCacheWriteFlatPriceSet || in.EmployeeCacheWriteFlatPrice != nil {
			effective.EmployeeCacheWriteFlatPrice = row.EmployeeCacheWriteFlatPrice
		}
		for _, field := range []struct {
			set    bool
			value  *money.Decimal
			target **money.Decimal
		}{
			{in.EmployeeCacheWrite5mPriceSet, in.EmployeeCacheWrite5mPrice, &effective.EmployeeCacheWrite5mPrice},
			{in.EmployeeCacheWrite1hPriceSet, in.EmployeeCacheWrite1hPrice, &effective.EmployeeCacheWrite1hPrice},
			{in.EmployeeCacheWrite30mPriceSet, in.EmployeeCacheWrite30mPrice, &effective.EmployeeCacheWrite30mPrice},
			{in.EmployeeCacheWrite12hPriceSet, in.EmployeeCacheWrite12hPrice, &effective.EmployeeCacheWrite12hPrice},
		} {
			if field.set || field.value != nil {
				*field.target = field.value
			}
		}
		if err := validateDecisionModelUpdateTx(tx, effective); err != nil {
			return err
		}
		// An empty manufacturer keeps the stored value (untouched field in
		// the console drawer); a provided one always wins as a manual edit.
		updates := map[string]any{"slug": row.Slug, "display_name": row.DisplayName, "modalities": row.Modalities, "context_window": row.ContextWindow, "employee_input_price": row.EmployeeInputPrice, "employee_output_price": row.EmployeeOutputPrice, "employee_cached_input_price": row.EmployeeCachedInputPrice, "updated_at": now}
		if in.EmployeeCacheWritePriceSet || in.EmployeeCacheWritePrice != nil {
			updates["employee_cache_write_price"] = row.EmployeeCacheWritePrice
		}
		if in.EmployeeCacheWriteFlatPriceSet || in.EmployeeCacheWriteFlatPrice != nil {
			updates["employee_cache_write_flat_price"] = row.EmployeeCacheWriteFlatPrice
		}
		for _, field := range []struct {
			name  string
			set   bool
			value *money.Decimal
		}{
			{"employee_cache_write_5m_price", in.EmployeeCacheWrite5mPriceSet, in.EmployeeCacheWrite5mPrice},
			{"employee_cache_write_1h_price", in.EmployeeCacheWrite1hPriceSet, in.EmployeeCacheWrite1hPrice},
			{"employee_cache_write_30m_price", in.EmployeeCacheWrite30mPriceSet, in.EmployeeCacheWrite30mPrice},
			{"employee_cache_write_12h_price", in.EmployeeCacheWrite12hPriceSet, in.EmployeeCacheWrite12hPrice},
		} {
			if field.set || field.value != nil {
				updates[field.name] = field.value
			}
		}
		if in.ExposedProtocolsSet || in.ExposedProtocols != nil {
			if in.ExposedProtocols == nil {
				updates["exposed_protocols"] = nil
			} else {
				updates["exposed_protocols"] = row.ExposedProtocols
			}
		}
		if in.Manufacturer != "" {
			updates["manufacturer"] = in.Manufacturer
			updates["manufacturer_source"] = biz.ManufacturerSourceManual
		}
		res := tx.Model(&SupplyModel{}).Where("id = ?", row.ID).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	items, err := r.ListModels(ctx)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if items[i].ID == row.ID {
			return &items[i], nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

// All model and offer writers acquire these locks before provider row locks.
// Slugs are immutable; sorting also gives multi-model imports a stable order.
func lockSupplyModelSlugsTx(tx *gorm.DB, slugs []string) error {
	ordered := append([]string(nil), slugs...)
	sort.Strings(ordered)
	last := ""
	for _, slug := range ordered {
		if slug == last {
			continue
		}
		last = slug
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "supply-model:"+slug).Error; err != nil {
			return err
		}
	}
	return nil
}

func supplyModelSupportsText(raw []byte) bool {
	for _, modality := range decodeSupplyModalities(raw) {
		if modality == "text" {
			return true
		}
	}
	return false
}

func validateDecisionModelUpdateTx(tx *gorm.DB, model SupplyModel) error {
	var offers []struct {
		Protocol                  string
		Protocols                 []byte
		CacheWritePricingContract string
	}
	if err := tx.Table("supply_model_offers AS o").Select("p.protocol, o.protocols, o.cache_write_pricing_contract").
		Joins("JOIN supply_providers AS p ON p.id=o.provider_id").Where("o.model_id=?", model.ID).Scan(&offers).Error; err != nil {
		return err
	}
	for _, offer := range offers {
		if offer.CacheWritePricingContract == "ttl_split_v1" {
			anthropic := supplyOfferProtocol(offer.Protocols, offer.Protocol, "anthropic_messages")
			responses := supplyOfferProtocol(offer.Protocols, offer.Protocol, "openai_responses")
			if anthropic && (model.EmployeeCacheWrite5mPrice == nil || model.EmployeeCacheWrite1hPrice == nil) ||
				responses && (model.EmployeeCacheWrite30mPrice == nil || model.EmployeeCacheWrite12hPrice == nil) {
				return apierr.New(apierr.ValidationFailed, "TTL cache-write offer requires both employee bucket prices")
			}
		}
		if offer.CacheWritePricingContract == "flat_total_v1" &&
			supplyOfferProtocol(offer.Protocols, offer.Protocol, "openai_chat_completions") &&
			model.EmployeeCacheWriteFlatPrice == nil {
			return apierr.New(apierr.ValidationFailed, "flat cache-write offer requires an explicit employee flat price")
		}
		openAI := supplyOfferProtocol(offer.Protocols, offer.Protocol, "openai_decisions")
		typeSafe := supplyOfferProtocol(offer.Protocols, offer.Protocol, "typesafe_systemone")
		if !openAI && !typeSafe {
			continue
		}
		if !supplyModelSupportsText(model.Modalities) || model.EmployeeOutputPrice.Sign() != 0 {
			return apierr.New(apierr.ValidationFailed, "decision model requires text modality and zero employee output price")
		}
		if openAI && model.EmployeeCacheWritePrice == nil {
			return apierr.New(apierr.ValidationFailed, "OpenAI Decisions requires an explicit employee 30m write price")
		}
	}
	return nil
}

func (r *supplyRepo) UpsertOffer(ctx context.Context, in biz.SupplyOffer) (*biz.SupplyOffer, error) {
	now := time.Now().UTC()
	row := SupplyModelOffer{Protocols: supplyJSON(in.Protocols), ID: in.ID, ModelID: in.ModelID, ProviderID: in.ProviderID, UpstreamModel: strings.TrimSpace(in.UpstreamModel), InputPrice: in.InputPrice, OutputPrice: in.OutputPrice, CachedInputPrice: in.CachedInputPrice, CacheWritePrice: in.CacheWritePrice, CacheWriteFlatPrice: in.CacheWriteFlatPrice, CacheWritePricingContract: in.CacheWritePricingContract, CacheWrite5mPrice: in.CacheWrite5mPrice, CacheWrite1hPrice: in.CacheWrite1hPrice, CacheWrite30mPrice: in.CacheWrite30mPrice, CacheWrite12hPrice: in.CacheWrite12hPrice, Weight: in.Weight, MaxInputTokens: in.MaxInputTokens, MaxOutputTokens: in.MaxOutputTokens, MaxBillableInputTokens: in.MaxBillableInputTokens, Enabled: in.Enabled, Version: 1, CreatedAt: now, UpdatedAt: now}
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var model SupplyModel
		if err := tx.Select("slug").Where("id=?", in.ModelID).Take(&model).Error; err != nil {
			return err
		}
		if err := lockSupplyModelSlugsTx(tx, []string{model.Slug}); err != nil {
			return err
		}
		var n int64
		if err := tx.Model(&SupplyModel{}).Where("id=?", in.ModelID).Count(&n).Error; err != nil || n != 1 {
			if err != nil {
				return err
			}
			return gorm.ErrRecordNotFound
		}
		if err := tx.Model(&SupplyProvider{}).Where("id=?", in.ProviderID).Count(&n).Error; err != nil || n != 1 {
			if err != nil {
				return err
			}
			return gorm.ErrRecordNotFound
		}
		var provider SupplyProvider
		if err := tx.Where("id=?", in.ProviderID).Take(&provider).Error; err != nil {
			return err
		}
		if err := tx.Where("id=?", in.ModelID).Take(&model).Error; err != nil {
			return err
		}
		effective := in
		if row.ID != 0 {
			var existing SupplyModelOffer
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", row.ID).Take(&existing).Error; err != nil {
				return err
			}
			if !in.CacheWriteFlatPriceSet && in.CacheWriteFlatPrice == nil {
				effective.CacheWriteFlatPrice = existing.CacheWriteFlatPrice
			}
			if !in.CacheWritePricingContractSet {
				effective.CacheWritePricingContract = existing.CacheWritePricingContract
			}
			if !in.CacheWrite5mPriceSet && in.CacheWrite5mPrice == nil {
				effective.CacheWrite5mPrice = existing.CacheWrite5mPrice
			}
			if !in.CacheWrite1hPriceSet && in.CacheWrite1hPrice == nil {
				effective.CacheWrite1hPrice = existing.CacheWrite1hPrice
			}
			if !in.CacheWrite30mPriceSet && in.CacheWrite30mPrice == nil {
				effective.CacheWrite30mPrice = existing.CacheWrite30mPrice
			}
			if !in.CacheWrite12hPriceSet && in.CacheWrite12hPrice == nil {
				effective.CacheWrite12hPrice = existing.CacheWrite12hPrice
			}
		}
		if len(in.Protocols) > 0 {
			if err := validateProviderOffer(provider, in); err != nil {
				return err
			}
			if err := validateDecisionOfferModelPricing(model, in); err != nil {
				return err
			}
		}
		if err := validateFlatOfferModelPricing(model, effective, provider); err != nil {
			return err
		}
		if err := validateTTLOfferModelPricing(model, effective, provider); err != nil {
			return err
		}
		if row.ID == 0 {
			row.ID = idcodec.New()
			return tx.Create(&row).Error
		}
		updates := map[string]any{"protocols": row.Protocols, "model_id": row.ModelID, "provider_id": row.ProviderID, "upstream_model": row.UpstreamModel, "input_price": row.InputPrice, "output_price": row.OutputPrice, "cached_input_price": row.CachedInputPrice, "weight": row.Weight, "max_input_tokens": row.MaxInputTokens, "max_output_tokens": row.MaxOutputTokens, "max_billable_input_tokens": row.MaxBillableInputTokens, "enabled": row.Enabled, "version": gorm.Expr("version + 1"), "updated_at": now}
		if in.CacheWritePriceSet || in.CacheWritePrice != nil {
			updates["cache_write_price"] = row.CacheWritePrice
		}
		if in.CacheWriteFlatPriceSet || in.CacheWriteFlatPrice != nil {
			updates["cache_write_flat_price"] = row.CacheWriteFlatPrice
		}
		if in.CacheWritePricingContractSet {
			updates["cache_write_pricing_contract"] = row.CacheWritePricingContract
		}
		for _, field := range []struct {
			name  string
			set   bool
			value *money.Decimal
		}{
			{"cache_write_5m_price", in.CacheWrite5mPriceSet, in.CacheWrite5mPrice},
			{"cache_write_1h_price", in.CacheWrite1hPriceSet, in.CacheWrite1hPrice},
			{"cache_write_30m_price", in.CacheWrite30mPriceSet, in.CacheWrite30mPrice},
			{"cache_write_12h_price", in.CacheWrite12hPriceSet, in.CacheWrite12hPrice},
		} {
			if field.set || field.value != nil {
				updates[field.name] = field.value
			}
		}
		res := tx.Model(&SupplyModelOffer{}).Where("id=?", row.ID).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return tx.Where("id=?", row.ID).Take(&row).Error
	})
	if err != nil {
		return nil, err
	}
	out := toSupplyOffer(&row, "", "")
	return &out, nil
}

func validateDecisionOfferModelPricing(model SupplyModel, offer biz.SupplyOffer) error {
	for _, protocol := range offer.Protocols {
		if protocol != "openai_decisions" && protocol != "typesafe_systemone" {
			continue
		}
		if !supplyModelSupportsText(model.Modalities) {
			return apierr.New(apierr.ValidationFailed, "decision offer requires a text-capable model")
		}
		if offer.MaxBillableInputTokens == nil || *offer.MaxBillableInputTokens <= 0 || offer.OutputPrice.Sign() != 0 || model.EmployeeOutputPrice.Sign() != 0 {
			return apierr.New(apierr.ValidationFailed, "decision offer requires an explicit billable input ceiling and zero purchase and retail output prices")
		}
		if protocol == "openai_decisions" && (offer.CacheWritePrice == nil || model.EmployeeCacheWritePrice == nil) {
			return apierr.New(apierr.ValidationFailed, "OpenAI Decisions requires explicit purchase and retail 30m write prices")
		}
	}
	return nil
}

func validateFlatOfferModelPricing(model SupplyModel, offer biz.SupplyOffer, provider SupplyProvider) error {
	if offer.CacheWritePricingContract != "flat_total_v1" ||
		!supplyOfferProtocol(supplyJSON(offer.Protocols), provider.Protocol, "openai_chat_completions") {
		return nil
	}
	if offer.CacheWriteFlatPrice == nil || model.EmployeeCacheWriteFlatPrice == nil {
		return apierr.New(apierr.ValidationFailed, "flat cache-write offer requires explicit purchase and employee flat prices")
	}
	return nil
}

func validateTTLOfferModelPricing(model SupplyModel, offer biz.SupplyOffer, provider SupplyProvider) error {
	if offer.CacheWritePricingContract != "ttl_split_v1" {
		return nil
	}
	protocols := supplyJSON(offer.Protocols)
	anthropic := supplyOfferProtocol(protocols, provider.Protocol, "anthropic_messages")
	responses := supplyOfferProtocol(protocols, provider.Protocol, "openai_responses")
	if !anthropic && !responses {
		return apierr.New(apierr.ValidationFailed, "TTL cache-write contract requires Messages or Responses")
	}
	if anthropic && (offer.CacheWrite5mPrice == nil || offer.CacheWrite1hPrice == nil || model.EmployeeCacheWrite5mPrice == nil || model.EmployeeCacheWrite1hPrice == nil) ||
		responses && (offer.CacheWrite30mPrice == nil || offer.CacheWrite12hPrice == nil || model.EmployeeCacheWrite30mPrice == nil || model.EmployeeCacheWrite12hPrice == nil) {
		return apierr.New(apierr.ValidationFailed, "TTL cache-write contract requires both purchase and employee bucket prices")
	}
	return nil
}

// SetOfferEnabled flips a quote's enabled flag without touching pricing or
// routing fields, so a status toggle can never corrupt procurement data.
func (r *supplyRepo) SetOfferEnabled(ctx context.Context, id int64, enabled bool) (*biz.SupplyOffer, error) {
	var row SupplyModelOffer
	var provider SupplyProvider
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&SupplyModelOffer{}).Where("id=?", id).Updates(map[string]any{"enabled": enabled, "version": gorm.Expr("version + 1"), "updated_at": time.Now().UTC()})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		if err := tx.Where("id=?", id).Take(&row).Error; err != nil {
			return err
		}
		return tx.Select("name", "protocol").Where("id=?", row.ProviderID).Take(&provider).Error
	})
	if err != nil {
		return nil, err
	}
	out := toSupplyOffer(&row, provider.Name, provider.Protocol)
	return &out, nil
}

func protocolCompatible(provider, request string) bool {
	switch provider {
	case "openai":
		return request != "openai_decisions" && strings.HasPrefix(request, "openai_")
	case "anthropic":
		return request == "anthropic_messages"
	case "gemini":
		return request == "gemini_generate_content"
	case "typesafe":
		return request == "typesafe_systemone"
	}
	return false
}

func mustNegative(v money.Decimal) money.Decimal {
	d, _ := money.ParseDecimal("-" + v.String())
	return d
}

func (r *supplyRepo) Settle(ctx context.Context, in biz.SupplySettleInput) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error { return settleSupplyTx(tx, in) })
}

func settleSupplyTx(tx *gorm.DB, in biz.SupplySettleInput) error {
	var res SupplyReservation
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND request_id=?", in.ReservationID, in.RequestID).Take(&res).Error; err != nil {
		return err
	}
	if in.CacheWriteTokens > 0 && !reservationCanPriceWrite(&res) {
		return apierr.New(apierr.ValidationFailed, "cache-write usage requires a frozen pricing contract")
	}
	if err := validateNativeTTLWriteUsage(&res, in); err != nil {
		return apierr.New(apierr.ValidationFailed, err.Error())
	}
	if res.UpstreamProtocol != nil && *res.UpstreamProtocol == "openai_decisions" && (in.CacheWrite5mTokens > 0 || in.CacheWrite1hTokens > 0) {
		return apierr.New(apierr.ValidationFailed, "Anthropic cache-write usage is invalid for Decisions")
	}
	budgetReservationID := res.ID
	if res.RootReservationID != nil {
		budgetReservationID = *res.RootReservationID
	}
	if res.DispatchStatus == "prepared" && supplyHasBillableUsage(in) {
		return apierr.New(apierr.Conflict, "unclaimed reservation cannot report delivered usage")
	}
	if res.Status == "released" {
		// A final report for a released previous attempt proves the retry response
		// was not acted on. Release the unexecuted child admitted in that retry.
		var child SupplyReservation
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("previous_reservation_id=? AND status='reserved' AND dispatch_status='prepared'", res.ID).Take(&child).Error; err == nil {
			if in.Outcome != biz.SupplyOutcomeFailed || supplyHasBillableUsage(in) {
				return apierr.New(apierr.Conflict, "released attempt cannot report delivered usage")
			}
			if err := releaseSupplyAttemptTx(tx, &child, biz.SupplyOutcomeFailed); err != nil {
				return err
			}
			return SettleSpendBudgetTx(tx, budgetReservationID, decimal.Zero, biz.SupplyOutcomeFailed, time.Now().UTC())
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		return nil
	}
	if res.Status == "settled" {
		return nil
	}
	if res.Status == "unknown" && in.Outcome == biz.SupplyOutcomeUnknown {
		return nil
	}
	if in.Outcome == biz.SupplyOutcomeUnknown {
		if err := SettleSpendBudgetTx(tx, budgetReservationID, decimal.Zero, biz.SupplyOutcomeUnknown, time.Now().UTC()); err != nil {
			return err
		}
		if err := tx.Model(&res).Updates(map[string]any{"status": "unknown", "outcome": in.Outcome}).Error; err != nil {
			return err
		}
		zero := money.ZeroDecimal()
		entry := SupplyLedger{ID: idcodec.New(), ProviderID: res.ProviderID, Kind: "unknown", Amount: zero, BalanceAfter: money.ZeroDecimal(), ReservationID: &res.ID, CreatedAt: time.Now().UTC()}
		var provider SupplyProvider
		if err := tx.Where("id=?", res.ProviderID).Take(&provider).Error; err != nil {
			return err
		}
		entry.BalanceAfter = provider.AvailableBalance
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&entry).Error
	}
	var provider SupplyProvider
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", res.ProviderID).Take(&provider).Error; err != nil {
		return err
	}
	reserved, _ := decimal.NewFromString(res.ReservedAmount.String())
	actual := decimal.Zero
	employeeActual := decimal.Zero
	employeeReserved, _ := decimal.NewFromString(res.EmployeeReservedAmount.String())
	status, kind := "released", "release"
	if supplyHasBillableUsage(in) {
		ordinary := in
		if reservationHasTTLWriteContract(&res) {
			ordinary.CacheWrite5mTokens, ordinary.CacheWrite1hTokens = 0, 0
		}
		actual = supplyCost(res.InputPrice, res.OutputPrice, res.CachedInputPrice, ordinary)
		employeeActual = supplyCost(res.EmployeeInputPrice, res.EmployeeOutputPrice, res.EmployeeCachedInputPrice, ordinary)
		if reservationHasTTLWriteContract(&res) {
			if *res.UpstreamProtocol == "anthropic_messages" {
				actual = actual.Add(supplyWriteCost(res.CacheWrite5mPrice, in.CacheWrite5mTokens)).Add(supplyWriteCost(res.CacheWrite1hPrice, in.CacheWrite1hTokens))
				employeeActual = employeeActual.Add(supplyWriteCost(res.EmployeeCacheWrite5mPrice, in.CacheWrite5mTokens)).Add(supplyWriteCost(res.EmployeeCacheWrite1hPrice, in.CacheWrite1hTokens))
			} else {
				actual = actual.Add(supplyWriteCost(res.CacheWrite30mPrice, in.CacheWrite30mTokens)).Add(supplyWriteCost(res.CacheWrite12hPrice, in.CacheWrite12hTokens))
				employeeActual = employeeActual.Add(supplyWriteCost(res.EmployeeCacheWrite30mPrice, in.CacheWrite30mTokens)).Add(supplyWriteCost(res.EmployeeCacheWrite12hPrice, in.CacheWrite12hTokens))
			}
		}
		if in.CacheWriteTokens > 0 {
			if reservationHasTTLWriteContract(&res) {
				// TTL buckets were charged above.
			} else if reservationHasFlatWriteContract(&res) {
				actual = actual.Add(supplyWriteCost(res.CacheWriteFlatPrice, in.CacheWriteTokens))
				employeeActual = employeeActual.Add(supplyWriteCost(res.EmployeeCacheWriteFlatPrice, in.CacheWriteTokens))
			} else {
				actual = actual.Add(supplyWriteCost(res.CacheWritePrice, in.CacheWriteTokens))
				employeeActual = employeeActual.Add(supplyWriteCost(res.EmployeeCacheWritePrice, in.CacheWriteTokens))
			}
		}
		status, kind = "settled", "settle"
	}
	inputOverrun := decisionInputUsageExceedsBound(&res, in) || flatInputUsageExceedsBound(&res, in) || ttlInputUsageExceedsBound(&res, in)
	if inputOverrun || actual.GreaterThan(reserved) || employeeActual.GreaterThan(employeeReserved) {
		budgetOutcome := "overrun"
		if inputOverrun {
			// Token bounds are independent of discount pricing. Keep the employee
			// hold unresolved even when the calculated charge fits its amount.
			budgetOutcome = biz.SupplyOutcomeUnknown
		}
		if err := SettleSpendBudgetTx(tx, budgetReservationID, employeeActual, budgetOutcome, time.Now().UTC()); err != nil {
			return err
		}
		if err := tx.Model(&res).Updates(map[string]any{"status": "unknown", "outcome": "overrun", "employee_settled_amount": actualValueOrZero(employeeActual), "settled_amount": actualValueOrZero(actual)}).Error; err != nil {
			return err
		}
		zero := money.ZeroDecimal()
		entry := SupplyLedger{ID: idcodec.New(), ProviderID: res.ProviderID, Kind: "unknown", Amount: zero, BalanceAfter: provider.AvailableBalance, SettledCost: ptrSupplyDecimal(actual), ReservationID: &res.ID, CreatedAt: time.Now().UTC()}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&entry).Error
	}
	refund := reserved.Sub(actual)
	balance, _ := decimal.NewFromString(provider.AvailableBalance.String())
	after := balance.Add(refund)
	afterValue, _ := supplyDecimal(after)
	actualValue, _ := supplyDecimal(actual)
	refundValue, _ := supplyDecimal(refund)
	now := time.Now().UTC()
	if err := SettleSpendBudgetTx(tx, budgetReservationID, employeeActual, in.Outcome, now); err != nil {
		return err
	}
	if err := tx.Model(&provider).Updates(map[string]any{"available_balance": afterValue, "updated_at": now}).Error; err != nil {
		return err
	}
	outcome := in.Outcome
	if err := tx.Model(&res).Updates(map[string]any{"status": status, "outcome": outcome, "employee_settled_amount": actualValueOrZero(employeeActual), "settled_amount": actualValue, "settled_at": now}).Error; err != nil {
		return err
	}
	amount := refundValue
	entry := SupplyLedger{ID: idcodec.New(), ProviderID: res.ProviderID, Kind: kind, Amount: amount, BalanceAfter: afterValue, ReservationID: &res.ID, CreatedAt: now}
	entry.SettledCost = &actualValue
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&entry).Error
}

// decisionInputUsageExceedsBound compares provider-reported billable input
// tokens with the frozen offer ceiling. Subtraction avoids integer overflow.
func decisionInputUsageExceedsBound(row *SupplyReservation, in biz.SupplySettleInput) bool {
	if row.ContractVersion != 2 || decisionBudgetMode(row.RequestContract) != biz.SupplyBudgetDecisionInput {
		return false
	}
	remaining := row.MaxInputTokens
	for _, count := range []int64{in.InputTokens, in.CachedInputTokens, in.CacheWriteTokens} {
		if count < 0 || count > remaining {
			return true
		}
		remaining -= count
	}
	return false
}

func flatInputUsageExceedsBound(row *SupplyReservation, in biz.SupplySettleInput) bool {
	if !reservationHasFlatWriteContract(row) {
		return false
	}
	remaining := row.MaxInputTokens
	for _, count := range []int64{in.InputTokens, in.CachedInputTokens, in.CacheWriteTokens, in.CacheWrite5mTokens, in.CacheWrite1hTokens} {
		if count < 0 || count > remaining {
			return true
		}
		remaining -= count
	}
	return false
}

func ttlInputUsageExceedsBound(row *SupplyReservation, in biz.SupplySettleInput) bool {
	if !reservationHasTTLWriteContract(row) {
		return false
	}
	write := in.CacheWriteTokens
	if *row.UpstreamProtocol == "anthropic_messages" {
		write = in.CacheWrite5mTokens + in.CacheWrite1hTokens
	}
	if in.InputTokens < 0 || in.CachedInputTokens < 0 || write < 0 {
		return true
	}
	if in.InputTokens > row.MaxInputTokens || in.CachedInputTokens > row.MaxInputTokens-in.InputTokens {
		return true
	}
	return write > row.MaxInputTokens-in.InputTokens-in.CachedInputTokens
}

func supplyHasBillableUsage(in biz.SupplySettleInput) bool {
	return in.Outcome == biz.SupplyOutcomeSucceeded || in.InputTokens > 0 || in.OutputTokens > 0 || in.CachedInputTokens > 0 || in.ReasoningTokens > 0 || in.CacheWrite5mTokens > 0 || in.CacheWrite1hTokens > 0 || in.CacheWriteTokens > 0
}

func supplyWriteCost(price *money.Decimal, tokens int64) decimal.Decimal {
	return decimal.RequireFromString(price.String()).Mul(decimal.NewFromInt(tokens)).Div(decimal.NewFromInt(1_000_000))
}

func supplyCost(inputPrice, outputPrice, cachedPrice money.Decimal, in biz.SupplySettleInput) decimal.Decimal {
	ip, _ := decimal.NewFromString(inputPrice.String())
	op, _ := decimal.NewFromString(outputPrice.String())
	cp, _ := decimal.NewFromString(cachedPrice.String())
	input := decimal.NewFromInt(in.InputTokens).
		Add(decimal.NewFromInt(in.CacheWrite5mTokens)).
		Add(decimal.NewFromInt(in.CacheWrite1hTokens))
	output := decimal.NewFromInt(in.OutputTokens).Add(decimal.NewFromInt(in.ReasoningTokens))
	return ip.Mul(input).Add(cp.Mul(decimal.NewFromInt(in.CachedInputTokens))).Add(op.Mul(output)).Div(decimal.NewFromInt(1_000_000))
}

func actualValueOrZero(v decimal.Decimal) money.Decimal { out, _ := supplyDecimal(v); return out }
func ptrSupplyDecimal(v decimal.Decimal) *money.Decimal { out := actualValueOrZero(v); return &out }

func decodeAllowedModels(raw []byte) []string {
	var out []string
	_ = json.Unmarshal(raw, &out)
	return out
}

func supplyAPIKeyAllowsModel(tx *gorm.DB, apiKeyID int64, model string) (bool, error) {
	type row struct{ AllowedModels []byte }
	var policy row
	err := tx.Table("routing_rules AS rr").Select("rr.allowed_models").
		Joins("LEFT JOIN routing_policy_bindings AS b ON b.policy_id=rr.id AND b.api_key_id=?", apiKeyID).
		Where("rr.status='active' AND (rr.api_key_scope='all' OR b.api_key_id IS NOT NULL)").
		Order("rr.priority DESC, rr.id ASC").Limit(1).Take(&policy).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	allowed := decodeAllowedModels(policy.AllowedModels)
	if len(allowed) == 0 {
		return true, nil
	}
	for _, value := range allowed {
		if strings.EqualFold(strings.TrimSpace(value), strings.TrimSpace(model)) {
			return true, nil
		}
	}
	return false, nil
}

func decodeExposedProtocols(raw []byte) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	var protocols []string
	if err := json.Unmarshal(raw, &protocols); err != nil {
		return nil, fmt.Errorf("decode exposed protocols: %w", err)
	}
	if protocols == nil {
		return nil, fmt.Errorf("invalid exposed protocols")
	}
	return protocols, nil
}

// supplyPublicProtocolAllowed admits only implemented public entry protocols.
func supplyPublicProtocolAllowed(exposed []string, protocol string) bool {
	switch protocol {
	case "openai_chat_completions", "openai_responses", "openai_embeddings", "anthropic_messages", "gemini_generate_content":
	default:
		return false
	}
	if exposed == nil {
		return true
	}
	for _, p := range exposed {
		if p == protocol {
			return true
		}
	}
	return false
}
