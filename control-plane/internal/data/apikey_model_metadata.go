package data

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/data/apikeycache"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

// modelMetadata projects catalog details only for models in the final protocol inventory.
func modelMetadata(models []*biz.CatalogModel, inventory map[string][]string) map[string]apikeycache.ModelMetadata {
	out := make(map[string]apikeycache.ModelMetadata)
	for _, m := range models {
		if m == nil {
			continue
		}
		if _, ok := inventory[m.Slug]; !ok {
			continue
		}
		owner := strings.TrimSpace(m.Family)
		if owner == "" {
			owner = "unknown"
		}
		created := m.PublishTimestamp
		if created < 0 {
			created = 0
		}
		ranges := make([]apikeycache.ModelTimeRangePrice, 0, len(m.TimeRangePrices))
		for _, p := range m.TimeRangePrices {
			ranges = append(ranges, apikeycache.ModelTimeRangePrice{
				RangeGroupID:    p.RangeGroupID,
				Name:            p.Name,
				Weekdays:        append([]int{}, p.Weekdays...),
				StartMinute:     p.StartMinute,
				EndMinute:       p.EndMinute,
				PricingHeadline: p.PricingHeadline,
				PriceItems:      p.PriceItems,
			})
		}
		out[m.Slug] = apikeycache.ModelMetadata{
			Created:         created,
			OwnedBy:         owner,
			Capabilities:    append([]string{}, m.Capabilities...),
			ContextWindow:   max(0, m.ContextWindow),
			MaxInputTokens:  max(0, m.MaxInputTokens),
			MaxOutputTokens: max(0, m.MaxOutputTokens),
			ModalityInput:   append([]string{}, m.ModalityInput...),
			ModalityOutput:  append([]string{}, m.ModalityOutput...),
			BillingUnit:     m.BillingUnit,
			PricingHeadline: m.PricingHeadline,
			PriceItems:      m.PriceItems,
			TimeZone:        m.PricingTimeZone,
			UTCOffset:       m.PricingUTCOffset,
			TimeRangePrices: ranges,
		}
	}
	return out
}

// supplyModelMetadata adds display details without changing the authorized inventory.
func (w *APIKeyCacheWriter) supplyModelMetadata(ctx context.Context, inventory map[string][]string, metadata map[string]apikeycache.ModelMetadata) error {
	if len(inventory) == 0 {
		return nil
	}
	slugs := make([]string, 0, len(inventory))
	for slug := range inventory {
		// Gateway dispatches Lyra-prefixed models to Lyra before supply routing.
		if strings.HasPrefix(strings.ToLower(slug), "lyra/") {
			continue
		}
		slugs = append(slugs, slug)
	}
	if len(slugs) == 0 {
		return nil
	}
	sort.Strings(slugs)
	var models []SupplyModel
	if err := w.data.primaryDB().WithContext(ctx).Select("id", "slug", "manufacturer", "context_window", "employee_input_price", "employee_output_price", "employee_cached_input_price", "employee_cache_write_price", "created_at").Where("slug IN ?", slugs).Find(&models).Error; err != nil {
		return fmt.Errorf("load supply model metadata: %w", err)
	}
	type offerRow struct {
		Slug, Protocol, BaseURL                  string
		Protocols, BaseURLs, ExposedProtocols    []byte
		MaxInputTokens, MaxOutputTokens          int64
		Weight                                   int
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
	var offers []offerRow
	if err := w.data.primaryDB().WithContext(ctx).Table("supply_model_offers AS o").
		Select("m.slug, p.protocol, p.base_url, p.base_urls, o.protocols, o.max_input_tokens, o.max_output_tokens, o.max_billable_input_tokens, o.weight, o.output_price, o.cache_write_price, m.employee_output_price, m.employee_cache_write_price, m.exposed_protocols, o.cache_write_pricing_contract, o.cache_write_5m_price, o.cache_write_1h_price, o.cache_write_30m_price, o.cache_write_12h_price, m.employee_cache_write_5m_price, m.employee_cache_write_1h_price, m.employee_cache_write_30m_price, m.employee_cache_write_12h_price").
		Joins("JOIN supply_models AS m ON m.id=o.model_id").Joins("JOIN supply_providers AS p ON p.id=o.provider_id").
		Where("m.slug IN ? AND o.enabled=true AND o.weight>0 AND p.enabled=true AND p.api_key_encrypted <> '' AND p.available_balance > 0", slugs).
		Scan(&offers).Error; err != nil {
		return fmt.Errorf("load supply offer metadata: %w", err)
	}
	limits := make(map[string][2]int64)
	protocolLimits := make(map[string]map[string][]apikeycache.ModelProtocolLimits)
	for _, offer := range offers {
		provider := SupplyProvider{Protocol: offer.Protocol, BaseURL: offer.BaseURL, BaseURLs: offer.BaseURLs}
		exposed, err := decodeExposedProtocols(offer.ExposedProtocols)
		if err != nil {
			return err
		}
		quote := decisionProjectionQuote{Enabled: containsAnyString(inventory[offer.Slug], "openai_decisions", "typesafe_systemone"),
			Weight: offer.Weight, MaxInputTokens: offer.MaxInputTokens, MaxBillableInputTokens: offer.MaxBillableInputTokens,
			OutputPrice: offer.OutputPrice, EmployeeOutputPrice: offer.EmployeeOutputPrice,
			CacheWritePrice: offer.CacheWritePrice, EmployeeCacheWritePrice: offer.EmployeeCacheWritePrice, CacheWritePricingContract: offer.CacheWritePricingContract,
			CacheWrite5mPrice: offer.CacheWrite5mPrice, CacheWrite1hPrice: offer.CacheWrite1hPrice, CacheWrite30mPrice: offer.CacheWrite30mPrice, CacheWrite12hPrice: offer.CacheWrite12hPrice,
			EmployeeCacheWrite5mPrice: offer.EmployeeCacheWrite5mPrice, EmployeeCacheWrite1hPrice: offer.EmployeeCacheWrite1hPrice, EmployeeCacheWrite30mPrice: offer.EmployeeCacheWrite30mPrice, EmployeeCacheWrite12hPrice: offer.EmployeeCacheWrite12hPrice}
		eligible, decisionEligible, textEligible := false, false, false
		for _, protocol := range supplyProjectedProtocols(provider, offer.Protocols, exposed, quote) {
			if containsString(inventory[offer.Slug], protocol) {
				eligible = true
				if protocol == "openai_decisions" || protocol == "typesafe_systemone" {
					decisionEligible = true
				} else {
					textEligible = true
				}
				if nativeLyraOffer(protocol, provider, offer.Protocols, exposed, quote) {
					if protocolLimits[offer.Slug] == nil {
						protocolLimits[offer.Slug] = make(map[string][]apikeycache.ModelProtocolLimits)
					}
					current := protocolLimits[offer.Slug][protocol]
					protocolLimits[offer.Slug][protocol] = addProtocolLimit(current, apikeycache.ModelProtocolLimits{
						MaxInputTokens: offer.MaxInputTokens, MaxOutputTokens: offer.MaxOutputTokens,
					})
				}
			}
		}
		if eligible {
			prev := limits[offer.Slug]
			inputLimit, outputLimit := offer.MaxInputTokens, offer.MaxOutputTokens
			if decisionEligible && offer.MaxBillableInputTokens != nil && *offer.MaxBillableInputTokens < inputLimit {
				inputLimit = *offer.MaxBillableInputTokens
			}
			if decisionEligible && !textEligible {
				outputLimit = 0
			}
			for i, candidate := range [2]int64{inputLimit, outputLimit} {
				if candidate > 0 && (prev[i] == 0 || candidate < prev[i]) {
					prev[i] = candidate
				}
			}
			limits[offer.Slug] = prev
		}
	}
	for _, model := range models {
		if _, ok := inventory[model.Slug]; !ok {
			continue
		}
		value, exists := metadata[model.Slug]
		if !exists {
			created := model.CreatedAt.Unix()
			if model.CreatedAt.IsZero() || created < 0 {
				created = 0
			}
			value = apikeycache.ModelMetadata{
				Created:         created,
				OwnedBy:         "unknown",
				Capabilities:    []string{},
				ModalityInput:   []string{},
				ModalityOutput:  []string{},
				TimeRangePrices: []apikeycache.ModelTimeRangePrice{},
			}
		}
		native := protocolLimits[model.Slug]
		if native == nil {
			native = make(map[string][]apikeycache.ModelProtocolLimits)
		}
		for _, offers := range native {
			slices.SortFunc(offers, func(a, b apikeycache.ModelProtocolLimits) int {
				return cmp.Compare(a.MaxInputTokens, b.MaxInputTokens)
			})
		}
		value.ProtocolLimits = &native
		if manufacturer := strings.TrimSpace(model.Manufacturer); manufacturer != "" {
			value.OwnedBy = manufacturer
		}
		value.ContextWindow, value.MaxInputTokens, value.MaxOutputTokens = 0, 0, 0
		if model.ContextWindow > 0 && int64(int(model.ContextWindow)) == model.ContextWindow {
			value.ContextWindow = int(model.ContextWindow)
		}
		limit := limits[model.Slug]
		if limit[0] > 0 && int64(int(limit[0])) == limit[0] {
			value.MaxInputTokens = int(limit[0])
			if model.ContextWindow == 0 {
				value.ContextWindow = int(limit[0])
			}
		}
		if limit[1] > 0 && int64(int(limit[1])) == limit[1] {
			value.MaxOutputTokens = int(limit[1])
		}
		value.BillingUnit = "per_1m_tokens"
		// Supply prices are the actual user-facing rates; catalog schedules and
		// supplier procurement costs must not be presented as those rates.
		value.TimeZone, value.UTCOffset = "", ""
		value.TimeRangePrices = []apikeycache.ModelTimeRangePrice{}
		var err error
		value.PricingHeadline, err = json.Marshal(map[string]any{
			"input_usd_per_1m":                  model.EmployeeInputPrice,
			"output_usd_per_1m":                 model.EmployeeOutputPrice,
			"cached_input_usd_per_1m":           model.EmployeeCachedInputPrice,
			"cache_write_usd_per_1m":            model.EmployeeCacheWritePrice,
			"effective_input_usd_per_1m":        model.EmployeeInputPrice,
			"effective_output_usd_per_1m":       model.EmployeeOutputPrice,
			"effective_cached_input_usd_per_1m": model.EmployeeCachedInputPrice,
		})
		if err != nil {
			return fmt.Errorf("encode supply model pricing: %w", err)
		}
		items := []mappedPriceItem{
			{ID: "input", Price: model.EmployeeInputPrice, Unit: "/1M", Tags: []string{"input", "required"}},
			{ID: "output", Price: model.EmployeeOutputPrice, Unit: "/1M", Tags: []string{"output", "required"}},
			{ID: "cached_input", Price: model.EmployeeCachedInputPrice, Unit: "/1M", Tags: []string{"cached_input", "optional"}},
		}
		if model.EmployeeCacheWritePrice != nil {
			items = append(items, mappedPriceItem{ID: "cache_write", Price: *model.EmployeeCacheWritePrice, Unit: "/1M", Tags: []string{"cache_write", "optional"}})
		}
		value.PriceItems, err = json.Marshal(items)
		if err != nil {
			return fmt.Errorf("encode supply model price items: %w", err)
		}
		metadata[model.Slug] = value
	}
	return nil
}

// addProtocolLimit drops only offers dominated on both axes by one real offer.
// For example, (100, 20) and (20, 100) remain separate ceilings.
func addProtocolLimit(offers []apikeycache.ModelProtocolLimits, limit apikeycache.ModelProtocolLimits) []apikeycache.ModelProtocolLimits {
	for _, offer := range offers {
		if offer.MaxInputTokens >= limit.MaxInputTokens && offer.MaxOutputTokens >= limit.MaxOutputTokens {
			return offers
		}
	}
	offers = slices.DeleteFunc(offers, func(offer apikeycache.ModelProtocolLimits) bool {
		return limit.MaxInputTokens >= offer.MaxInputTokens && limit.MaxOutputTokens >= offer.MaxOutputTokens
	})
	return append(offers, limit)
}
