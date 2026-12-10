package apikeycache

import "encoding/json"

// ModelMetadata contains display metadata for one model in the gateway inventory.
type ModelMetadata struct {
	Created         int64                 `json:"created"`
	OwnedBy         string                `json:"owned_by"`
	Capabilities    []string              `json:"capabilities"`
	ContextWindow   int                   `json:"context_window"`
	MaxInputTokens  int                   `json:"max_input_tokens"`
	MaxOutputTokens int                   `json:"max_output_tokens"`
	ModalityInput   []string              `json:"modality_input"`
	ModalityOutput  []string              `json:"modality_output"`
	BillingUnit     string                `json:"billing_unit"`
	PricingHeadline json.RawMessage       `json:"pricing_headline"`
	PriceItems      json.RawMessage       `json:"price_items"`
	TimeZone        string                `json:"time_zone"`
	UTCOffset       string                `json:"utc_offset"`
	TimeRangePrices []ModelTimeRangePrice `json:"time_range_prices"`
	// ProtocolLimits is present for supply models. A key identifies a native
	// protocol and its list contains compatible input/output limits from real offers.
	ProtocolLimits *map[string][]ModelProtocolLimits `json:"protocol_limits,omitempty"`
}

// ModelProtocolLimits keeps both token ceilings of one offer together.
type ModelProtocolLimits struct {
	MaxInputTokens  int64 `json:"max_input_tokens"`
	MaxOutputTokens int64 `json:"max_output_tokens"`
}

// ModelTimeRangePrice describes a recurring pricing window and its display prices.
type ModelTimeRangePrice struct {
	RangeGroupID    string          `json:"range_group_id"`
	Name            string          `json:"name"`
	Weekdays        []int           `json:"weekdays"`
	StartMinute     int             `json:"start_minute"`
	EndMinute       int             `json:"end_minute"`
	PricingHeadline json.RawMessage `json:"pricing_headline"`
	PriceItems      json.RawMessage `json:"price_items"`
}
