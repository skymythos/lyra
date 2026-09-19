package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	return family == "openai" || family == "anthropic" || family == "gemini"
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
	case "openai":
		return "openai"
	default:
		return "openai"
	}
}
func supplyOfferProtocol(raw []byte, family, request string) bool {
	protocols := decodeAllowedModels(raw)
	if len(protocols) == 0 {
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
	return &result, nil
}

func (r *supplyRepo) ImportModels(ctx context.Context, providerID int64, entries []biz.SupplyImportEntry) ([]biz.SupplyModel, error) {
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var provider SupplyProvider
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", providerID).Take(&provider).Error; err != nil {
			return err
		}
		for _, entry := range entries {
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
					model = SupplyModel{ID: idcodec.New(), Slug: entry.ModelSlug, DisplayName: entry.ModelDisplayName, Modalities: supplyJSON([]string{"text"}), EmployeeInputPrice: offer.InputPrice, EmployeeOutputPrice: offer.OutputPrice, EmployeeCachedInputPrice: offer.CachedInputPrice, Manufacturer: entry.Manufacturer, ManufacturerSource: entry.ManufacturerSource, CreatedAt: now, UpdatedAt: now}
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
			row := SupplyModelOffer{ID: idcodec.New(), ModelID: model.ID, ProviderID: providerID, UpstreamModel: offer.UpstreamModel, Protocols: supplyJSON(offer.Protocols), InputPrice: offer.InputPrice, OutputPrice: offer.OutputPrice, CachedInputPrice: offer.CachedInputPrice, Weight: offer.Weight, MaxInputTokens: offer.MaxInputTokens, MaxOutputTokens: offer.MaxOutputTokens, Enabled: offer.Enabled, Version: 1, CreatedAt: now, UpdatedAt: now}
			// Re-import keeps existing bindings and administrator prices unchanged.
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "model_id"}, {Name: "provider_id"}}, DoNothing: true}).Create(&row).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r.ListModels(ctx)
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
