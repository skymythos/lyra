package data

import (
	"context"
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
		slugs = append(slugs, slug)
	}
	sort.Strings(slugs)
	var models []SupplyModel
	if err := w.data.primaryDB().WithContext(ctx).Select("slug", "manufacturer", "context_window", "created_at").Where("slug IN ?", slugs).Find(&models).Error; err != nil {
		return fmt.Errorf("load supply model metadata: %w", err)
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
		if model.ContextWindow > 0 && int64(int(model.ContextWindow)) == model.ContextWindow {
			value.ContextWindow = int(model.ContextWindow)
		}
		metadata[model.Slug] = value
	}
	return nil
}
