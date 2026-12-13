package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func supplyJSON(values []string) []byte {
	if values == nil {
		values = []string{}
	}
	raw, _ := json.Marshal(values)
	return raw
}
func supplyBaseURLsJSON(values map[string]string) []byte {
	if values == nil {
		values = map[string]string{}
	}
	raw, _ := json.Marshal(values)
	return raw
}
func decodeSupplyModalities(raw []byte) []string {
	values := []string{}
	if len(raw) != 0 {
		_ = json.Unmarshal(raw, &values)
	}
	if len(values) == 0 {
		return []string{"text"}
	}
	return values
}

func decodeSupplyBaseURLs(raw []byte) map[string]string {
	values := map[string]string{}
	if len(raw) != 0 {
		_ = json.Unmarshal(raw, &values)
	}
	for family, baseURL := range values {
		if !supplyProtocolFamilyValid(family) || strings.TrimSpace(baseURL) == "" {
			delete(values, family)
		}
	}
	return values
}
func supplyProtocolFamilyValid(family string) bool {
	return family == "openai" || family == "anthropic" || family == "gemini" || family == "typesafe"
}
func supplyBaseURLForProtocol(provider SupplyProvider, protocol string) string {
	family := supplyProtocolFamily(protocol)
	if values := decodeSupplyBaseURLs(provider.BaseURLs); len(values) > 0 {
		return values[family]
	}
	if provider.Protocol == family {
		return strings.TrimSpace(provider.BaseURL)
	}
	return ""
}
func supplyStoredSlug(in biz.SupplyProvider) string {
	if in.Slug != "" {
		return in.Slug
	}
	return fmt.Sprintf("provider-%d", idcodec.New())
}
func supplyPriceHold(input, output, cached money.Decimal, maxInput, maxOutput int64) decimal.Decimal {
	ip, _ := decimal.NewFromString(input.String())
	cp, _ := decimal.NewFromString(cached.String())
	op, _ := decimal.NewFromString(output.String())
	if cp.GreaterThan(ip) {
		ip = cp
	}
	return ip.Mul(decimal.NewFromInt(maxInput)).Add(op.Mul(decimal.NewFromInt(maxOutput))).Div(decimal.NewFromInt(1_000_000))
}

func supplyFlatPriceHold(input, output, cached, flat money.Decimal, maxInput, maxOutput int64) decimal.Decimal {
	ip := decimal.RequireFromString(input.String())
	cp := decimal.RequireFromString(cached.String())
	fp := decimal.RequireFromString(flat.String())
	if cp.GreaterThan(ip) {
		ip = cp
	}
	if fp.GreaterThan(ip) {
		ip = fp
	}
	op := decimal.RequireFromString(output.String())
	return ip.Mul(decimal.NewFromInt(maxInput)).Add(op.Mul(decimal.NewFromInt(maxOutput))).Div(decimal.NewFromInt(1_000_000))
}

func supplyTTLPriceHold(input, output, cached money.Decimal, first, second *money.Decimal, maxInput, maxOutput int64) decimal.Decimal {
	max := *first
	if second.Cmp(max) > 0 {
		max = *second
	}
	return supplyFlatPriceHold(input, output, cached, max, maxInput, maxOutput)
}

func supplyDecisionsPriceHold(input, output, cached money.Decimal, write *money.Decimal, maxInput, maxOutput int64) decimal.Decimal {
	// Reserve validates the explicit write price before calling this function.
	bound := supplyPriceHold(input, output, cached, maxInput, maxOutput)
	ip := decimal.RequireFromString(input.String())
	cp := decimal.RequireFromString(cached.String())
	wp := decimal.RequireFromString(write.String())
	if wp.LessThanOrEqual(ip) || wp.LessThanOrEqual(cp) {
		return bound
	}
	return wp.Mul(decimal.NewFromInt(maxInput)).Add(decimal.RequireFromString(output.String()).Mul(decimal.NewFromInt(maxOutput))).Div(decimal.NewFromInt(1_000_000))
}
func supplyProtocolFamily(protocol string) string {
	switch protocol {
	case "anthropic":
		return "anthropic"
	case "anthropic_messages":
		return "anthropic"
	case "gemini":
		return "gemini"
	case "gemini_generate_content":
		return "gemini"
	case "typesafe", "typesafe_systemone":
		return "typesafe"
	case "openai":
		return "openai"
	default:
		return "openai"
	}
}
func supplyOfferProtocol(raw []byte, family, request string) bool {
	protocols := decodeAllowedModels(raw)
	if len(protocols) == 0 {
		if request == "openai_decisions" {
			return false
		}
		return protocolCompatible(family, request)
	}
	for _, p := range protocols {
		if p == request {
			return true
		}
	}
	return false
}
func validateProviderOffer(provider SupplyProvider, offer biz.SupplyOffer) error {
	baseURLs := decodeSupplyBaseURLs(provider.BaseURLs)
	if len(baseURLs) == 0 && supplyProtocolFamilyValid(provider.Protocol) && strings.TrimSpace(provider.BaseURL) != "" {
		baseURLs[provider.Protocol] = provider.BaseURL
	}
	supported := biz.SupplyProtocolsForBaseURLs(baseURLs)
	if baseURLs["openai"] != "" {
		supported = append(supported, "openai_decisions")
	}
	for _, p := range offer.Protocols {
		found := false
		for _, allowed := range supported {
			if p == allowed {
				found = true
			}
		}
		if !found {
			return apierr.New(apierr.ModelProtocolUnsupported, "model protocol is not supported by provider")
		}
	}
	return nil
}
func (r *supplyRepo) ProviderCredentials(ctx context.Context, providerID int64) (*biz.SupplyProvider, error) {
	var row SupplyProvider
	if err := r.data.primaryDB().WithContext(ctx).Where("id=?", providerID).Take(&row).Error; err != nil {
		return nil, err
	}
	key, err := r.crypt.Decrypt(row.APIKeyEncrypted)
	if err != nil {
		return nil, err
	}
	result := supplyProvider(&row, true, key)
	result.CatalogRevision = supplyCatalogRevision(row)
	return &result, nil
}

func supplyCatalogRevision(provider SupplyProvider) string {
	return credentialDigest(provider.Protocol + "\x00" + provider.BaseURL + "\x00" + string(provider.BaseURLs) + "\x00" + provider.APIKeyEncrypted)
}

func (r *supplyRepo) ImportModels(ctx context.Context, providerID int64, entries []biz.SupplyImportEntry) ([]biz.SupplyModel, error) {
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		slugs := make([]string, 0, len(entries))
		for _, entry := range entries {
			if entry.ModelID <= 0 {
				slugs = append(slugs, entry.ModelSlug)
				continue
			}
			var model SupplyModel
			if err := tx.Select("slug").Where("id=?", entry.ModelID).Take(&model).Error; err != nil {
				return err
			}
			slugs = append(slugs, model.Slug)
		}
		if err := lockSupplyModelSlugsTx(tx, slugs); err != nil {
			return err
		}
		// Reserve locks a model before its provider. Follow the same row-lock
		// order so a concurrent reserve cannot deadlock with this import.
		slices.Sort(slugs)
		previous := ""
		for _, slug := range slugs {
			if slug == previous {
				continue
			}
			previous = slug
			var existing SupplyModel
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("slug=?", slug).Take(&existing).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		var provider SupplyProvider
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", providerID).Take(&provider).Error; err != nil {
			return err
		}
		revision := supplyCatalogRevision(provider)
		for _, entry := range entries {
			if entry.FromCatalog && entry.CatalogRevision != revision {
				return apierr.New(apierr.Conflict, "provider credentials or base URLs changed during catalog import")
			}
			offer := entry.SupplyOffer
			if err := validateProviderOffer(provider, offer); err != nil {
				return err
			}
			now := time.Now().UTC()
			var model SupplyModel
			if offer.ModelID > 0 {
				if err := tx.Where("id=?", offer.ModelID).Take(&model).Error; err != nil {
					return err
				}
			} else {
				// Reuse the same-slug logical model or create it inside the
				// import transaction, with employee prices defaulting to the
				// procurement prices.
				err := tx.Where("slug=?", entry.ModelSlug).Take(&model).Error
				if errors.Is(err, gorm.ErrRecordNotFound) {
					modalities := entry.ModelModalities
					if modalities == nil {
						modalities = []string{"text"}
					}
					model = SupplyModel{ID: idcodec.New(), Slug: entry.ModelSlug, DisplayName: entry.ModelDisplayName, Modalities: supplyJSON(modalities), EmployeeInputPrice: importEmployeePrice(entry.EmployeeInputPrice, offer.InputPrice), EmployeeOutputPrice: importEmployeePrice(entry.EmployeeOutputPrice, offer.OutputPrice), EmployeeCachedInputPrice: importEmployeePrice(entry.EmployeeCachedInputPrice, offer.CachedInputPrice), EmployeeCacheWritePrice: offer.CacheWritePrice, EmployeeCacheWriteFlatPrice: offer.CacheWriteFlatPrice, EmployeeCacheWrite5mPrice: offer.CacheWrite5mPrice, EmployeeCacheWrite1hPrice: offer.CacheWrite1hPrice, EmployeeCacheWrite30mPrice: offer.CacheWrite30mPrice, EmployeeCacheWrite12hPrice: offer.CacheWrite12hPrice, Manufacturer: entry.Manufacturer, ManufacturerSource: entry.ManufacturerSource, CreatedAt: now, UpdatedAt: now}
					if entry.EmployeeCacheWritePriceSet {
						model.EmployeeCacheWritePrice = entry.EmployeeCacheWritePrice
					}
					if entry.EmployeeCacheWriteFlatPriceSet {
						model.EmployeeCacheWriteFlatPrice = entry.EmployeeCacheWriteFlatPrice
					}
					if entry.EmployeeCacheWrite5mPriceSet {
						model.EmployeeCacheWrite5mPrice = entry.EmployeeCacheWrite5mPrice
					}
					if entry.EmployeeCacheWrite1hPriceSet {
						model.EmployeeCacheWrite1hPrice = entry.EmployeeCacheWrite1hPrice
					}
					if entry.EmployeeCacheWrite30mPriceSet {
						model.EmployeeCacheWrite30mPrice = entry.EmployeeCacheWrite30mPrice
					}
					if entry.EmployeeCacheWrite12hPriceSet {
						model.EmployeeCacheWrite12hPrice = entry.EmployeeCacheWrite12hPrice
					}
					if err := tx.Create(&model).Error; err != nil {
						return err
					}
				} else if err != nil {
					return err
				} else if entry.Manufacturer != "" && model.ManufacturerSource != biz.ManufacturerSourceManual &&
					(model.Manufacturer != entry.Manufacturer || model.ManufacturerSource != entry.ManufacturerSource) {
					// Re-import refreshes inferred labels; manual ones stick.
					if err := tx.Model(&SupplyModel{}).Where("id=?", model.ID).Updates(map[string]any{"manufacturer": entry.Manufacturer, "manufacturer_source": entry.ManufacturerSource, "updated_at": now}).Error; err != nil {
						return err
					}
				}
			}
			if err := validateImportModelFields(model, entry); err != nil {
				return err
			}
			if err := validateDecisionOfferModelPricing(model, offer); err != nil {
				return err
			}
			if err := validateFlatOfferModelPricing(model, offer, provider); err != nil {
				return err
			}
			if err := validateTTLOfferModelPricing(model, offer, provider); err != nil {
				return err
			}
			row := SupplyModelOffer{ID: idcodec.New(), ModelID: model.ID, ProviderID: providerID, UpstreamModel: offer.UpstreamModel, Protocols: supplyJSON(offer.Protocols), InputPrice: offer.InputPrice, OutputPrice: offer.OutputPrice, CachedInputPrice: offer.CachedInputPrice, CacheWritePrice: offer.CacheWritePrice, CacheWriteFlatPrice: offer.CacheWriteFlatPrice, CacheWritePricingContract: offer.CacheWritePricingContract, CacheWrite5mPrice: offer.CacheWrite5mPrice, CacheWrite1hPrice: offer.CacheWrite1hPrice, CacheWrite30mPrice: offer.CacheWrite30mPrice, CacheWrite12hPrice: offer.CacheWrite12hPrice, Weight: offer.Weight, MaxInputTokens: offer.MaxInputTokens, MaxOutputTokens: offer.MaxOutputTokens, MaxBillableInputTokens: offer.MaxBillableInputTokens, Enabled: offer.Enabled, Version: 1, CreatedAt: now, UpdatedAt: now}
			// Re-import keeps existing bindings and administrator prices unchanged.
			result := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "model_id"}, {Name: "provider_id"}}, DoNothing: true}).Create(&row)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 && (importContainsDecision(offer.Protocols) || offer.CacheWritePricingContract == "ttl_split_v1") {
				var existing SupplyModelOffer
				if err := tx.Where("model_id=? AND provider_id=?", model.ID, providerID).Take(&existing).Error; err != nil {
					return err
				}
				for _, protocol := range offer.Protocols {
					if (protocol == "openai_decisions" || protocol == "typesafe_systemone") && !supplyOfferProtocol(existing.Protocols, provider.Protocol, protocol) {
						return apierr.New(apierr.ValidationFailed, "existing import binding does not contain the requested decision protocol")
					}
				}
				if err := validateDecisionOfferModelPricing(model, biz.SupplyOffer{Protocols: offer.Protocols, OutputPrice: existing.OutputPrice, CacheWritePrice: existing.CacheWritePrice, MaxBillableInputTokens: existing.MaxBillableInputTokens}); err != nil {
					return err
				}
				if offer.CacheWritePricingContract == "ttl_split_v1" {
					if existing.CacheWritePricingContract != "ttl_split_v1" {
						return apierr.New(apierr.ValidationFailed, "existing import binding has a different cache-write contract")
					}
					stored := toSupplyOffer(&existing, "", "")
					if err := validateTTLOfferModelPricing(model, stored, provider); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.ListModels(ctx)
}

func importEmployeePrice(explicit *money.Decimal, fallback money.Decimal) money.Decimal {
	if explicit != nil {
		return *explicit
	}
	return fallback
}

func validateImportModelFields(model SupplyModel, entry biz.SupplyImportEntry) error {
	conflict := func() error {
		return apierr.New(apierr.ValidationFailed, "existing logical model conflicts with explicit import fields")
	}
	if entry.ModelModalities != nil {
		stored := decodeSupplyModalities(model.Modalities)
		requested := append([]string(nil), entry.ModelModalities...)
		slices.Sort(stored)
		slices.Sort(requested)
		if !slices.Equal(stored, requested) {
			return conflict()
		}
	}
	for _, pair := range []struct {
		requested *money.Decimal
		stored    money.Decimal
	}{
		{entry.EmployeeInputPrice, model.EmployeeInputPrice},
		{entry.EmployeeOutputPrice, model.EmployeeOutputPrice},
		{entry.EmployeeCachedInputPrice, model.EmployeeCachedInputPrice},
	} {
		if pair.requested != nil && pair.requested.Cmp(pair.stored) != 0 {
			return conflict()
		}
	}
	if entry.EmployeeCacheWritePriceSet {
		if (entry.EmployeeCacheWritePrice == nil) != (model.EmployeeCacheWritePrice == nil) {
			return conflict()
		}
		if entry.EmployeeCacheWritePrice != nil && entry.EmployeeCacheWritePrice.Cmp(*model.EmployeeCacheWritePrice) != 0 {
			return conflict()
		}
	}
	if entry.EmployeeCacheWriteFlatPriceSet {
		if (entry.EmployeeCacheWriteFlatPrice == nil) != (model.EmployeeCacheWriteFlatPrice == nil) {
			return conflict()
		}
		if entry.EmployeeCacheWriteFlatPrice != nil && entry.EmployeeCacheWriteFlatPrice.Cmp(*model.EmployeeCacheWriteFlatPrice) != 0 {
			return conflict()
		}
	}
	for _, pair := range []struct {
		set               bool
		requested, stored *money.Decimal
	}{
		{entry.EmployeeCacheWrite5mPriceSet, entry.EmployeeCacheWrite5mPrice, model.EmployeeCacheWrite5mPrice},
		{entry.EmployeeCacheWrite1hPriceSet, entry.EmployeeCacheWrite1hPrice, model.EmployeeCacheWrite1hPrice},
		{entry.EmployeeCacheWrite30mPriceSet, entry.EmployeeCacheWrite30mPrice, model.EmployeeCacheWrite30mPrice},
		{entry.EmployeeCacheWrite12hPriceSet, entry.EmployeeCacheWrite12hPrice, model.EmployeeCacheWrite12hPrice},
	} {
		if pair.set && ((pair.requested == nil) != (pair.stored == nil) || pair.requested != nil && pair.requested.Cmp(*pair.stored) != 0) {
			return conflict()
		}
	}
	return nil
}

func importContainsDecision(protocols []string) bool {
	for _, protocol := range protocols {
		if protocol == "openai_decisions" || protocol == "typesafe_systemone" {
			return true
		}
	}
	return false
}

func (r *supplyRepo) KeyModels(ctx context.Context, keyID, actorUserID int64, allUsers bool) ([]biz.SupplyKeyModel, error) {
	db := r.data.primaryDB().WithContext(ctx)
	var key APIKey
	query := db.Where("id=? AND status <> 'deleted'", keyID)
	if !allUsers {
		query = query.Where("scope_type=? AND scope_id=?", biz.APIKeyScopeUser, actorUserID)
	}
	if err := query.Take(&key).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, apierr.New(apierr.PermissionDenied, "key is outside your scope")
		}
		return nil, err
	}
	_, ids, protocols, err := r.SupplyProjection(ctx)
	if err != nil {
		return nil, err
	}
	result := make([]biz.SupplyKeyModel, 0, len(ids))
	for _, id := range ids {
		allowed, err := supplyAPIKeyAllowsModel(db, keyID, id)
		if err != nil {
			return nil, err
		}
		if allowed {
			result = append(result, biz.SupplyKeyModel{ID: id, Protocols: protocols[id]})
		}
	}
	return result, nil
}
