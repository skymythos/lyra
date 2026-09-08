package biz

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

const (
	billingItemInput          = "input"
	billingItemOutput         = "output"
	billingItemCachedInput    = "cached_input"
	billingItemCachedOutput   = "cached_output"
	billingItemInputAudio     = "input_audio"
	billingItemOutputAudio    = "output_audio"
	billingItemInputImage     = "input_image"
	billingItemOutputImage    = "output_image"
	billingItemReasoning      = "reasoning"
	billingItemCacheWrite5m   = "cache_write_5m"
	billingItemCacheWrite1h   = "cache_write_1h"
	billingItemCacheWrite     = "cache_write"
	priceUnitPerMillionTokens = "/1M"
)

type modelPricingHeadline struct {
	InputUSDPer1M        *money.Decimal            `json:"input_usd_per_1m"`
	OutputUSDPer1M       *money.Decimal            `json:"output_usd_per_1m"`
	ReasoningUSDPer1M    *money.Decimal            `json:"reasoning_usd_per_1m"`
	CachedInputUSDPer1M  *money.Decimal            `json:"cached_input_usd_per_1m"`
	CachedOutputUSDPer1M *money.Decimal            `json:"cached_output_usd_per_1m"`
	InputAudioUSDPer1M   *money.Decimal            `json:"input_audio_usd_per_1m"`
	OutputAudioUSDPer1M  *money.Decimal            `json:"output_audio_usd_per_1m"`
	InputImageUSDPer1M   *money.Decimal            `json:"input_image_usd_per_1m"`
	OutputImageUSDPer1M  *money.Decimal            `json:"output_image_usd_per_1m"`
	CacheWrite5mUSDPer1M *money.Decimal            `json:"cache_write_5m_usd_per_1m"`
	CacheWrite1hUSDPer1M *money.Decimal            `json:"cache_write_1h_usd_per_1m"`
	CacheWriteUSDPer1M   *money.Decimal            `json:"cache_write_usd_per_1m"`
	AboveThreshold       *thresholdPricingHeadline `json:"above_threshold,omitempty"`
}

type thresholdPricingHeadline struct {
	ThresholdTokens     *int64         `json:"threshold_tokens"`
	InputUSDPer1M       *money.Decimal `json:"input_usd_per_1m"`
	OutputUSDPer1M      *money.Decimal `json:"output_usd_per_1m"`
	CachedInputUSDPer1M *money.Decimal `json:"cached_input_usd_per_1m"`
	InputAudioUSDPer1M  *money.Decimal `json:"input_audio_usd_per_1m"`
	InputImageUSDPer1M  *money.Decimal `json:"input_image_usd_per_1m"`
	CacheWriteUSDPer1M  *money.Decimal `json:"cache_write_usd_per_1m"`
}

type catalogPriceItem struct {
	ID        string         `json:"id"`
	Price     *money.Decimal `json:"price"`
	Unit      string         `json:"unit"`
	Condition string         `json:"condition,omitempty"`
}

// ValidateModelPricing validates catalog price metadata without using it to
// settle usage. Official LLM amounts arrive later through billing.finalized.
func ValidateModelPricing(m *CatalogModel) error {
	if m == nil {
		return fmt.Errorf("pricing model is missing")
	}
	if len(m.PriceItems) > 0 && string(m.PriceItems) != "null" && string(m.PriceItems) != "[]" {
		if err := validatePriceItems(m); err != nil {
			return err
		}
	} else if err := validatePricingHeadline(m); err != nil {
		return err
	}
	for _, timeRange := range m.TimeRangePrices {
		if strings.TrimSpace(timeRange.RangeGroupID) == "" || strings.TrimSpace(timeRange.Name) == "" {
			return fmt.Errorf("model %q has a time-range price without range_group_id or name", m.Slug)
		}
		if timeRange.StartMinute < 0 || timeRange.StartMinute > 1440 || timeRange.EndMinute < 0 || timeRange.EndMinute > 1440 || timeRange.StartMinute == timeRange.EndMinute {
			return fmt.Errorf("model %q time-range price %q has invalid minute bounds", m.Slug, timeRange.RangeGroupID)
		}
		if err := ValidatePricingWeekdays(timeRange.Weekdays); err != nil {
			return fmt.Errorf("model %q time-range price %q has invalid weekdays: %w", m.Slug, timeRange.RangeGroupID, err)
		}
		rangeModel := &CatalogModel{Slug: m.Slug + ":" + timeRange.RangeGroupID, PricingHeadline: timeRange.PricingHeadline, PriceItems: timeRange.PriceItems}
		if err := ValidateModelPricing(rangeModel); err != nil {
			return err
		}
	}
	return nil
}

// ValidatePricingTimeZone accepts canonical IANA zone IDs used by catalog and
// immutable settlement snapshots. Local is process-specific and is never valid.
func ValidatePricingTimeZone(value string) error {
	if value == "" || value == "Local" || strings.TrimSpace(value) != value {
		return fmt.Errorf("timezone must be a canonical IANA zone")
	}
	if _, err := time.LoadLocation(value); err != nil {
		return fmt.Errorf("timezone must be a canonical IANA zone")
	}
	return nil
}

// ParsePricingUTCOffset validates ±HH:MM and returns the signed offset seconds.
func ParsePricingUTCOffset(value string) (int, error) {
	if len(value) != 6 || (value[0] != '+' && value[0] != '-') || value[3] != ':' {
		return 0, fmt.Errorf("UTC offset must use +HH:MM or -HH:MM")
	}
	if value == "-00:00" {
		return 0, fmt.Errorf("UTC offset must use canonical +00:00 for zero")
	}
	digit := func(b byte) (int, bool) {
		if b < '0' || b > '9' {
			return 0, false
		}
		return int(b - '0'), true
	}
	h1, ok1 := digit(value[1])
	h2, ok2 := digit(value[2])
	m1, ok3 := digit(value[4])
	m2, ok4 := digit(value[5])
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return 0, fmt.Errorf("UTC offset must use +HH:MM or -HH:MM")
	}
	hours, minutes := h1*10+h2, m1*10+m2
	if hours > 14 || minutes > 59 || (hours == 14 && minutes != 0) {
		return 0, fmt.Errorf("UTC offset is outside the supported range")
	}
	seconds := hours*60*60 + minutes*60
	if value[0] == '-' {
		seconds = -seconds
	}
	return seconds, nil
}

// ValidatePricingWeekdays enforces the upstream ISO-8601 weekday contract.
func ValidatePricingWeekdays(weekdays []int) error {
	if len(weekdays) == 0 {
		return fmt.Errorf("weekdays must be non-empty")
	}
	previous := 0
	for _, weekday := range weekdays {
		if weekday < 1 || weekday > 7 {
			return fmt.Errorf("weekday must be between 1 and 7")
		}
		if weekday <= previous {
			return fmt.Errorf("weekdays must be unique and sorted")
		}
		previous = weekday
	}
	return nil
}

func validatePriceItems(m *CatalogModel) error {
	var items []catalogPriceItem
	if err := json.Unmarshal(m.PriceItems, &items); err != nil {
		return fmt.Errorf("model %q has invalid price_items: %w", m.Slug, err)
	}
	seen := make(map[string]struct{}, len(items))
	var aboveThreshold int64
	for _, item := range items {
		id, above, known := canonicalPriceItemID(item.ID)
		if !known {
			if isKnownNonRealtimePriceItem(item.ID) {
				continue
			}
			return fmt.Errorf("model %q has unknown price item %q", m.Slug, item.ID)
		}
		if _, duplicate := seen[item.ID]; duplicate {
			return fmt.Errorf("model %q has duplicate price item %q", m.Slug, item.ID)
		}
		seen[item.ID] = struct{}{}
		if !validPerMillionItem(item) {
			return fmt.Errorf("model %q price item %q has unsupported unit or price", m.Slug, item.ID)
		}
		if err := validateCatalogPrice(m.Slug, id, item.Price); err != nil {
			return err
		}
		if above {
			threshold, err := parseThresholdCondition(item.Condition)
			if err != nil {
				return fmt.Errorf("model %q price item %q: %w", m.Slug, item.ID, err)
			}
			if aboveThreshold != 0 && aboveThreshold != threshold {
				return fmt.Errorf("model %q has inconsistent above-threshold conditions", m.Slug)
			}
			aboveThreshold = threshold
		}
	}
	return nil
}

func isKnownNonRealtimePriceItem(id string) bool {
	switch id {
	case "batch_input", "batch_output", "grounding", "generation":
		return true
	default:
		return false
	}
}

func validatePricingHeadline(m *CatalogModel) error {
	var h modelPricingHeadline
	if len(m.PricingHeadline) > 0 {
		if err := json.Unmarshal(m.PricingHeadline, &h); err != nil {
			return fmt.Errorf("model %q has invalid pricing_headline: %w", m.Slug, err)
		}
	}
	headlinePrices := []struct {
		id    string
		price *money.Decimal
	}{
		{billingItemInput, h.InputUSDPer1M},
		{billingItemOutput, h.OutputUSDPer1M},
		{billingItemCachedInput, h.CachedInputUSDPer1M},
		{billingItemCachedOutput, h.CachedOutputUSDPer1M},
		{billingItemInputAudio, h.InputAudioUSDPer1M},
		{billingItemOutputAudio, h.OutputAudioUSDPer1M},
		{billingItemInputImage, h.InputImageUSDPer1M},
		{billingItemOutputImage, h.OutputImageUSDPer1M},
		{billingItemReasoning, h.ReasoningUSDPer1M},
		{billingItemCacheWrite5m, h.CacheWrite5mUSDPer1M},
		{billingItemCacheWrite1h, h.CacheWrite1hUSDPer1M},
		{billingItemCacheWrite, h.CacheWriteUSDPer1M},
	}
	for _, item := range headlinePrices {
		if err := validateCatalogPrice(m.Slug, item.id, item.price); err != nil {
			return err
		}
	}
	if tier := h.AboveThreshold; tier != nil && tier.ThresholdTokens != nil {
		tierPrices := []struct {
			id    string
			price *money.Decimal
		}{
			{billingItemInput, tier.InputUSDPer1M},
			{billingItemOutput, tier.OutputUSDPer1M},
			{billingItemCachedInput, tier.CachedInputUSDPer1M},
			{billingItemInputAudio, tier.InputAudioUSDPer1M},
			{billingItemInputImage, tier.InputImageUSDPer1M},
			{billingItemCacheWrite, tier.CacheWriteUSDPer1M},
		}
		for _, item := range tierPrices {
			if err := validateCatalogPrice(m.Slug, item.id, item.price); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateCatalogPrice(modelSlug, itemID string, price *money.Decimal) error {
	if price == nil {
		return nil
	}
	if price.Sign() < 0 {
		return fmt.Errorf("model %q price item %q cannot be negative", modelSlug, itemID)
	}
	if price.Scale() > 6 {
		return fmt.Errorf("model %q price item %q exceeds 6 decimal places", modelSlug, itemID)
	}
	if !price.FitsNumeric(38, 18) {
		return fmt.Errorf("model %q price item %q exceeds numeric(38,18)", modelSlug, itemID)
	}
	return nil
}

func canonicalPriceItemID(id string) (string, bool, bool) {
	switch id {
	case "input", "input_text":
		return billingItemInput, false, true
	case "output", "output_text":
		return billingItemOutput, false, true
	case "cache_read", "cached_input":
		return billingItemCachedInput, false, true
	case "cached_output":
		return billingItemCachedOutput, false, true
	case "input_audio":
		return billingItemInputAudio, false, true
	case "output_audio":
		return billingItemOutputAudio, false, true
	case "image", "input_image":
		return billingItemInputImage, false, true
	case "output_image":
		return billingItemOutputImage, false, true
	case "thoughts", "reasoning":
		return billingItemReasoning, false, true
	case "cache_write_5m":
		return billingItemCacheWrite5m, false, true
	case "cache_write_1h":
		return billingItemCacheWrite1h, false, true
	case "cache_write":
		return billingItemCacheWrite, false, true
	case "cache_write_above_threshold":
		return billingItemCacheWrite, true, true
	case "input_above_threshold", "input_text_long":
		return billingItemInput, true, true
	case "cached_input_above_threshold":
		return billingItemCachedInput, true, true
	case "output_above_threshold":
		return billingItemOutput, true, true
	case "input_image_above_threshold":
		return billingItemInputImage, true, true
	case "input_audio_above_threshold":
		return billingItemInputAudio, true, true
	default:
		return "", false, false
	}
}

func validPerMillionItem(item catalogPriceItem) bool {
	return item.Price != nil && item.Price.Sign() >= 0 && (item.Unit == "" || item.Unit == priceUnitPerMillionTokens)
}

func parseThresholdCondition(condition string) (int64, error) {
	parts := strings.Fields(condition)
	if len(parts) != 3 || parts[1] != ">" {
		return 0, fmt.Errorf("invalid threshold condition %q", condition)
	}
	field := parts[0]
	if field != "input_tokens" && field != "context" {
		return 0, fmt.Errorf("unsupported threshold field %q", field)
	}
	thresholdText := strings.ToUpper(parts[2])
	multiplier := int64(1)
	if strings.HasSuffix(thresholdText, "K") {
		multiplier = 1_000
		thresholdText = strings.TrimSuffix(thresholdText, "K")
	} else if strings.HasSuffix(thresholdText, "M") {
		multiplier = 1_000_000
		thresholdText = strings.TrimSuffix(thresholdText, "M")
	}
	threshold, err := strconv.ParseInt(thresholdText, 10, 64)
	if err != nil || threshold <= 0 || threshold > int64(^uint64(0)>>1)/multiplier {
		return 0, fmt.Errorf("invalid threshold condition %q", condition)
	}
	return threshold * multiplier, nil
}
