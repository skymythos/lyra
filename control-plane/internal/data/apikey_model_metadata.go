package data

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/data/apikeycache"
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
	if err := w.data.primaryDB().WithContext(ctx).Select("id", "slug", "manufacturer", "context_window", "employee_input_price", "employee_output_price", "employee_cached_input_price", "created_at").Where("slug IN ?", slugs).Find(&models).Error; err != nil {
		return fmt.Errorf("load supply model metadata: %w", err)
	}
	type offerRow struct {
		Slug, Protocol, BaseURL         string
		Protocols, BaseURLs             []byte
		MaxInputTokens, MaxOutputTokens int64
	}
	var offers []offerRow
	if err := w.data.primaryDB().WithContext(ctx).Table("supply_model_offers AS o").
		Select("m.slug, p.protocol, p.base_url, p.base_urls, o.protocols, o.max_input_tokens, o.max_output_tokens").
		Joins("JOIN supply_models AS m ON m.id=o.model_id").Joins("JOIN supply_providers AS p ON p.id=o.provider_id").
		Where("m.slug IN ? AND o.enabled=true AND o.weight>0 AND p.enabled=true AND p.api_key_encrypted <> '' AND p.available_balance > 0", slugs).
		Scan(&offers).Error; err != nil {
		return fmt.Errorf("load supply offer metadata: %w", err)
	}
	limits := make(map[string][2]int64)
	for _, offer := range offers {
		provider := SupplyProvider{Protocol: offer.Protocol, BaseURL: offer.BaseURL, BaseURLs: offer.BaseURLs}
		eligible := false
		for _, protocol := range inventory[offer.Slug] {
			if supplyBaseURLForProtocol(provider, protocol) != "" && supplyOfferProtocol(offer.Protocols, offer.Protocol, protocol) {
				eligible = true
				break
			}
		}
		if eligible {
			prev := limits[offer.Slug]
			for i, candidate := range [2]int64{offer.MaxInputTokens, offer.MaxOutputTokens} {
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
			"effective_input_usd_per_1m":        model.EmployeeInputPrice,
			"effective_output_usd_per_1m":       model.EmployeeOutputPrice,
			"effective_cached_input_usd_per_1m": model.EmployeeCachedInputPrice,
		})
		if err != nil {
			return fmt.Errorf("encode supply model pricing: %w", err)
		}
		value.PriceItems, err = json.Marshal([]mappedPriceItem{
			{ID: "input", Price: model.EmployeeInputPrice, Unit: "/1M", Tags: []string{"input", "required"}},
			{ID: "output", Price: model.EmployeeOutputPrice, Unit: "/1M", Tags: []string{"output", "required"}},
			{ID: "cached_input", Price: model.EmployeeCachedInputPrice, Unit: "/1M", Tags: []string{"cached_input", "optional"}},
		})
		if err != nil {
			return fmt.Errorf("encode supply model price items: %w", err)
		}
		metadata[model.Slug] = value
	}
	return nil
}
