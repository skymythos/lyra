package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"github.com/shopspring/decimal"
)

var (
	ErrBillingFinalizedPermanent       = errors.New("billing finalized permanent failure")
	ErrBillingFinalizedTemporary       = errors.New("billing finalized temporary failure")
	ErrBillingFinalizedRequestNotFound = fmt.Errorf("%w: request not found", ErrBillingFinalizedTemporary)
	ErrBillingFinalizedInvalidMessage  = fmt.Errorf("%w: invalid message", ErrBillingFinalizedPermanent)
)

type BillingFinalizedOutcome string

const (
	BillingFinalizedOutcomeSettled     BillingFinalizedOutcome = "settled"
	BillingFinalizedOutcomeCaptured    BillingFinalizedOutcome = "captured"
	BillingFinalizedOutcomeUnavailable BillingFinalizedOutcome = "unavailable"
	BillingFinalizedOutcomeDuplicate   BillingFinalizedOutcome = "duplicate"

	BillingFinalizedReasonRequestNotFound = "request_not_found"
	BillingFinalizedReasonInvalidMessage  = "invalid_message"
	BillingFinalizedReasonPermanent       = "permanent_failure"
	BillingFinalizedReasonTemporary       = "temporary_failure"

	BillingFinalizedTargetUsage = "usage"
)

type BillingSettlementOutcome string

const (
	BillingSettlementOutcomeSettled     BillingSettlementOutcome = "SETTLED"
	BillingSettlementOutcomeUnavailable BillingSettlementOutcome = "UNAVAILABLE"
)

type BillingFinalizedHandleResult struct {
	Outcome   BillingFinalizedOutcome
	EventID   string
	RequestID string
}

type BillingFinalizedEvent struct {
	EventID       string                  `json:"eventId"`
	EventType     string                  `json:"eventType"`
	SchemaVersion int                     `json:"schemaVersion"`
	PublishedAt   time.Time               `json:"publishedAt"`
	Billing       BillingFinalizedPayload `json:"billing"`
	RawPayload    json.RawMessage         `json:"-"`
}

type BillingFinalizedPayload struct {
	SettlementOutcome BillingSettlementOutcome   `json:"settlementOutcome,omitempty"`
	RequestID         string                     `json:"requestId"`
	APIType           string                     `json:"apiType"`
	ModelCode         string                     `json:"modelCode"`
	PriceTimeRange    *BillingPriceTimeRange     `json:"priceTimeRange,omitempty"`
	RequestTime       time.Time                  `json:"requestTime"`
	BilledAt          time.Time                  `json:"billedAt"`
	TotalTokens       int64                      `json:"totalTokens"`
	Currency          string                     `json:"currency"`
	Items             []BillingFinalizedLineItem `json:"items"`
	TotalAmount       string                     `json:"totalAmount"`
}

// BillingPriceTimeRange is APIGO's immutable snapshot of the weekday-aware
// price range selected for this settlement. It is absent for default pricing.
type BillingPriceTimeRange struct {
	Name        string `json:"name"`
	Weekdays    []int  `json:"weekdays"`
	StartMinute int    `json:"startMinute"`
	EndMinute   int    `json:"endMinute"`
	TimeZone    string `json:"timeZone"`
	UTCOffset   string `json:"utcOffset"`
}

type BillingFinalizedLineItem struct {
	Type        string `json:"type"`
	TokenCount  int64  `json:"tokenCount"`
	UnitPrice   string `json:"unitPrice"`
	PriceUnit   string `json:"priceUnit"`
	Amount      string `json:"amount"`
	PricingType string `json:"pricingType"`
}

type BillingUsageContext struct {
	AlreadySettled      bool
	TargetKind          string
	Family              string
	DiscountSnapshot    []DiscountRule
	APIKeyID            int64
	UsageTS             time.Time
	ReportSchemaVersion int
	ToolBillingStatus   string
	ToolSuccessfulCalls int64
	ToolPricingSnapshot json.RawMessage
	ToolOriginalCostUSD string
	ToolCostUSD         string
}

// OfficialTokenUsage is the query projection derived from APIGO's immutable
// billing.finalized line items. It deliberately excludes provider_usage,
// which remains the Gateway's provider-native snapshot.
type OfficialTokenUsage struct {
	InputTokens        int64
	OutputTokens       int64
	CachedTokens       int64
	ReasoningTokens    int64
	CacheWrite5mTokens int64
	CacheWrite1hTokens int64
}

type BillingFinalizationInput struct {
	Event              BillingFinalizedEvent
	TargetKind         string
	AdmissionEventID   int64
	DiscountOffPercent string
	// ModelDiscountedTotalUSD is the discounted LLM component.
	// DiscountedTotalUSD remains the aggregate request projection for display.
	ModelDiscountedTotalUSD string
	// NewChargeUSD is the amount debited by this MQ transaction. For v3 it is
	// discounted LLM plus pending WebSearch; v2 already-settled tools are not
	// charged again.
	NewChargeUSD         string
	SettlePendingTool    bool
	ToolSuccessfulCalls  int64
	ToolOriginalCostUSD  string
	ToolCostUSD          string
	ToolBillingBreakdown json.RawMessage
	OriginalTotalUSD     string
	DiscountedTotalUSD   string
	BillingBreakdown     json.RawMessage
	TokenUsage           OfficialTokenUsage
}

type BillingUnavailableInput struct {
	Event                BillingFinalizedEvent
	TargetKind           string
	AdmissionEventID     int64
	NewChargeUSD         string
	SettlePendingTool    bool
	ToolSuccessfulCalls  int64
	ToolOriginalCostUSD  string
	ToolCostUSD          string
	ToolBillingBreakdown json.RawMessage
	BillingBreakdown     json.RawMessage
}

type BillingFinalizationRepo interface {
	LoadBillingContext(context.Context, BillingFinalizedEvent) (*BillingUsageContext, error)
	CommitBillingFinalization(context.Context, *BillingFinalizationInput) (applied bool, err error)
	CommitBillingUnavailable(context.Context, *BillingUnavailableInput) (applied bool, err error)
	MarkBillingFinalizationFailed(context.Context, BillingFinalizedEvent, string) error
}

// BillingSpendProjector updates the Redis daily spend projection after the
// authoritative PostgreSQL settlement commits.
type BillingSpendProjector interface {
	IncrSpend(context.Context, int64, int64, time.Time)
}

type BillingFinalizedUsecase struct {
	repo  BillingFinalizationRepo
	cache BillingSpendProjector
	log   *log.Helper
}

func NewBillingFinalizedUsecase(repo BillingFinalizationRepo, cache BillingSpendProjector, logger log.Logger) *BillingFinalizedUsecase {
	return &BillingFinalizedUsecase{repo: repo, cache: cache, log: log.NewHelper(logger)}
}

func (uc *BillingFinalizedUsecase) HandleBillingFinalized(ctx context.Context, body []byte) (BillingFinalizedHandleResult, error) {
	event, err := parseBillingFinalizedEvent(body)
	result := BillingFinalizedHandleResult{EventID: event.EventID, RequestID: event.Billing.RequestID}
	if err != nil {
		return result, fmt.Errorf("%w: %v", ErrBillingFinalizedInvalidMessage, err)
	}
	usage, err := uc.repo.LoadBillingContext(ctx, event)
	if err != nil {
		return result, uc.failBillingRequest(ctx, event, classifyBillingRepoError(err))
	}
	if usage.AlreadySettled {
		result.Outcome = BillingFinalizedOutcomeDuplicate
		return result, nil
	}
	if usage.TargetKind == "" {
		// Preserve compatibility with repositories and tests created before the
		// target kind became explicit.
		usage.TargetKind = BillingFinalizedTargetUsage
	}
	managedTool, err := storedManagedToolBilling(usage)
	if err != nil {
		return result, uc.failBillingRequest(ctx, event, fmt.Errorf("%w: %v", ErrBillingFinalizedPermanent, err))
	}
	if event.Billing.SettlementOutcome == BillingSettlementOutcomeUnavailable {
		toolBreakdown, err := buildUnavailableToolBreakdown(managedTool)
		if err != nil {
			return result, uc.failBillingRequest(ctx, event, fmt.Errorf("%w: encode unavailable tool snapshot: %v", ErrBillingFinalizedPermanent, err))
		}
		applied, err := uc.repo.CommitBillingUnavailable(ctx, &BillingUnavailableInput{
			Event: event, TargetKind: usage.TargetKind, AdmissionEventID: newID(),
			NewChargeUSD: managedTool.newCharge().String(), SettlePendingTool: managedTool.NeedsSettlement,
			ToolSuccessfulCalls: managedTool.SuccessfulCalls, ToolOriginalCostUSD: managedTool.Amount.String(),
			ToolCostUSD: managedTool.Amount.String(), ToolBillingBreakdown: toolBreakdown, BillingBreakdown: toolBreakdown,
		})
		if err != nil {
			return result, uc.failBillingRequest(ctx, event, classifyBillingRepoError(err))
		}
		if applied {
			result.Outcome = BillingFinalizedOutcomeUnavailable
		} else {
			result.Outcome = BillingFinalizedOutcomeDuplicate
		}
		if applied && usage.TargetKind == BillingFinalizedTargetUsage && uc.cache != nil && usage.APIKeyID > 0 && managedTool.NeedsSettlement && managedTool.Amount.IsPositive() {
			uc.cache.IncrSpend(ctx, usage.APIKeyID, managedTool.Amount.Mul(decimal.NewFromInt(100)).Ceil().IntPart(), usage.UsageTS)
		}
		return result, nil
	}
	model := &CatalogModel{Slug: event.Billing.ModelCode, Family: usage.Family}
	discount := ResolveDiscount(usage.DiscountSnapshot, model)
	if discount.Sign() < 0 || discount.Cmp(money.DecimalFromInt64(100)) > 0 {
		return result, uc.failBillingRequest(ctx, event, fmt.Errorf("%w: discount snapshot is outside 0..100", ErrBillingFinalizedPermanent))
	}
	discountText := discount.String()
	discountDecimal, err := decimal.NewFromString(discountText)
	if err != nil {
		return result, uc.failBillingRequest(ctx, event, fmt.Errorf("%w: invalid discount snapshot: %v", ErrBillingFinalizedPermanent, err))
	}
	official, _ := decimal.NewFromString(event.Billing.TotalAmount)
	factor := decimal.NewFromInt(100).Sub(discountDecimal).Div(decimal.NewFromInt(100))
	discountedModel := official.Mul(factor).Round(18)
	originalTotal := official.Add(managedTool.Amount).Round(18)
	discountedTotal := discountedModel.Add(managedTool.Amount).Round(18)
	tokenUsage, err := projectOfficialTokenUsage(event.Billing.Items)
	if err != nil {
		return result, uc.failBillingRequest(ctx, event, fmt.Errorf("%w: %v", ErrBillingFinalizedPermanent, err))
	}
	breakdown, err := buildBillingBreakdown(event, discountText, discountedModel.String(), managedTool)
	if err != nil {
		return result, uc.failBillingRequest(ctx, event, fmt.Errorf("%w: encode billing snapshot: %v", ErrBillingFinalizedPermanent, err))
	}
	for _, item := range event.Billing.Items {
		if _, known := billingFinalizedItemTypes[item.Type]; !known {
			uc.log.Warnw("msg", "billing finalized contains unknown item type", "event_id", event.EventID, "request_id", event.Billing.RequestID, "item_type", item.Type)
		}
	}
	newCharge := discountedModel
	if managedTool.NeedsSettlement {
		newCharge = newCharge.Add(managedTool.Amount).Round(18)
	}
	toolBreakdown, err := json.Marshal(managedTool.Billing)
	if err != nil {
		return result, uc.failBillingRequest(ctx, event, fmt.Errorf("%w: encode tool billing snapshot: %v", ErrBillingFinalizedPermanent, err))
	}
	applied, err := uc.repo.CommitBillingFinalization(ctx, &BillingFinalizationInput{
		Event: event, AdmissionEventID: newID(), DiscountOffPercent: discountText,
		TargetKind: usage.TargetKind, ModelDiscountedTotalUSD: discountedModel.String(), NewChargeUSD: newCharge.String(),
		SettlePendingTool: managedTool.NeedsSettlement, ToolSuccessfulCalls: managedTool.SuccessfulCalls,
		ToolOriginalCostUSD: managedTool.Amount.String(), ToolCostUSD: managedTool.Amount.String(), ToolBillingBreakdown: toolBreakdown,
		OriginalTotalUSD: originalTotal.String(), DiscountedTotalUSD: discountedTotal.String(), BillingBreakdown: breakdown, TokenUsage: tokenUsage,
	})
	if err != nil {
		return result, uc.failBillingRequest(ctx, event, classifyBillingRepoError(err))
	}
	if applied && usage.TargetKind == BillingFinalizedTargetUsage && uc.cache != nil && usage.APIKeyID > 0 && newCharge.IsPositive() {
		uc.cache.IncrSpend(ctx, usage.APIKeyID, newCharge.Mul(decimal.NewFromInt(100)).Ceil().IntPart(), usage.UsageTS)
	}
	if applied {
		result.Outcome = BillingFinalizedOutcomeSettled
	} else {
		result.Outcome = BillingFinalizedOutcomeDuplicate
	}
	return result, nil
}

const maxPostgresInteger = int64(1<<31 - 1)

func projectOfficialTokenUsage(items []BillingFinalizedLineItem) (OfficialTokenUsage, error) {
	var usage OfficialTokenUsage
	for _, item := range items {
		var bucket *int64
		switch item.Type {
		case "input_tokens", "input_audio_tokens":
			bucket = &usage.InputTokens
		case "output_tokens", "output_audio_tokens", "output_text_tokens", "output_image_tokens":
			bucket = &usage.OutputTokens
		case "cached_input_tokens", "cache_read_tokens", "output_cached_tokens":
			bucket = &usage.CachedTokens
		case "reasoning_tokens":
			bucket = &usage.ReasoningTokens
		case "cache_creation_5m_tokens", "cache_write_tokens":
			// APIGO's generic cache_write_tokens is the compatibility alias for
			// providers that do not expose a TTL-specific write tier.
			bucket = &usage.CacheWrite5mTokens
		case "cache_creation_1h_tokens":
			bucket = &usage.CacheWrite1hTokens
		default:
			continue
		}
		if item.TokenCount > maxPostgresInteger-*bucket {
			return OfficialTokenUsage{}, fmt.Errorf("official %s total exceeds PostgreSQL integer range", item.Type)
		}
		*bucket += item.TokenCount
	}
	return usage, nil
}

func BillingFinalizedFailureReason(err error) string {
	switch {
	case errors.Is(err, ErrBillingFinalizedRequestNotFound):
		return BillingFinalizedReasonRequestNotFound
	case errors.Is(err, ErrBillingFinalizedInvalidMessage):
		return BillingFinalizedReasonInvalidMessage
	case errors.Is(err, ErrBillingFinalizedPermanent):
		return BillingFinalizedReasonPermanent
	default:
		return BillingFinalizedReasonTemporary
	}
}

func (uc *BillingFinalizedUsecase) failBillingRequest(ctx context.Context, event BillingFinalizedEvent, err error) error {
	// A missing Usage row is an ordering gap, not a terminal billing failure.
	// Do not re-query and mark here: the Usage transaction may commit between
	// LoadBillingContext and MarkBillingFinalizationFailed.
	if errors.Is(err, ErrBillingFinalizedRequestNotFound) {
		return err
	}
	if err == nil || !errors.Is(err, ErrBillingFinalizedPermanent) {
		return err
	}
	if markErr := uc.repo.MarkBillingFinalizationFailed(ctx, event, err.Error()); markErr != nil {
		return fmt.Errorf("%w: mark permanent billing failure: %v (original: %v)", ErrBillingFinalizedTemporary, markErr, err)
	}
	return err
}

func classifyBillingRepoError(err error) error {
	if err == nil || errors.Is(err, ErrBillingFinalizedPermanent) || errors.Is(err, ErrBillingFinalizedTemporary) {
		return err
	}
	return fmt.Errorf("%w: %v", ErrBillingFinalizedTemporary, err)
}

func parseBillingFinalizedEvent(body []byte) (BillingFinalizedEvent, error) {
	var event BillingFinalizedEvent
	if len(body) == 0 {
		return event, errors.New("empty message")
	}
	if !utf8.Valid(body) {
		return event, errors.New("message is not valid UTF-8")
	}
	if err := json.Unmarshal(body, &event); err != nil {
		return event, fmt.Errorf("invalid json: %w", err)
	}
	var rawFields struct {
		PublishedAt string `json:"publishedAt"`
		Billing     struct {
			RequestTime       string          `json:"requestTime"`
			BilledAt          string          `json:"billedAt"`
			SettlementOutcome json.RawMessage `json:"settlementOutcome"`
			TotalTokens       json.RawMessage `json:"totalTokens"`
			Items             json.RawMessage `json:"items"`
			TotalAmount       json.RawMessage `json:"totalAmount"`
		} `json:"billing"`
	}
	if err := json.Unmarshal(body, &rawFields); err != nil {
		return event, fmt.Errorf("invalid timestamps: %w", err)
	}
	var err error
	if event.PublishedAt, err = parseExactUTC(rawFields.PublishedAt); err != nil {
		return event, fmt.Errorf("invalid publishedAt: %w", err)
	}
	if event.Billing.RequestTime, err = parseExactUTC(rawFields.Billing.RequestTime); err != nil {
		return event, fmt.Errorf("invalid billing.requestTime: %w", err)
	}
	if event.Billing.BilledAt, err = parseExactUTC(rawFields.Billing.BilledAt); err != nil {
		return event, fmt.Errorf("invalid billing.billedAt: %w", err)
	}
	event.RawPayload = append(json.RawMessage(nil), body...)
	if !decimalID(event.EventID) {
		return event, errors.New("eventId must be a decimal string")
	}
	if !opaqueBillingRequestID(event.Billing.RequestID) {
		return event, errors.New("billing.requestId must be a non-empty string of at most 512 characters")
	}
	if event.EventType != "billing.finalized" || (event.SchemaVersion != 1 && event.SchemaVersion != 2) {
		return event, errors.New("unsupported event type or schema version")
	}
	if _, ok := billingFinalizedAPITypes[event.Billing.APIType]; !ok {
		return event, errors.New("unsupported billing.apiType")
	}
	if strings.TrimSpace(event.Billing.ModelCode) == "" || len(event.Billing.ModelCode) > 128 {
		return event, errors.New("billing.modelCode is required")
	}
	if priceRange := event.Billing.PriceTimeRange; priceRange != nil {
		// Preserve schemaVersion=1 retries emitted by the previous UTC/daily
		// contract while making every normalized snapshot use the new shape.
		if len(priceRange.Weekdays) == 0 && priceRange.UTCOffset == "" && priceRange.TimeZone == "UTC" {
			priceRange.Weekdays = []int{1, 2, 3, 4, 5, 6, 7}
			priceRange.UTCOffset = "+00:00"
		}
		if strings.TrimSpace(priceRange.Name) == "" || len([]rune(priceRange.Name)) > 256 {
			return event, errors.New("billing.priceTimeRange.name is required")
		}
		if priceRange.StartMinute < 0 || priceRange.StartMinute > 1440 || priceRange.EndMinute < 0 || priceRange.EndMinute > 1440 || priceRange.StartMinute == priceRange.EndMinute {
			return event, errors.New("billing.priceTimeRange has invalid minute bounds")
		}
		if err := ValidatePricingWeekdays(priceRange.Weekdays); err != nil {
			return event, fmt.Errorf("billing.priceTimeRange.weekdays is invalid: %w", err)
		}
		if err := ValidatePricingTimeZone(priceRange.TimeZone); err != nil {
			return event, fmt.Errorf("billing.priceTimeRange.timeZone is invalid: %w", err)
		}
		offsetSeconds, err := ParsePricingUTCOffset(priceRange.UTCOffset)
		if err != nil {
			return event, fmt.Errorf("billing.priceTimeRange.utcOffset is invalid: %w", err)
		}
		location, _ := time.LoadLocation(priceRange.TimeZone)
		_, expectedOffset := event.Billing.BilledAt.In(location).Zone()
		if offsetSeconds != expectedOffset {
			return event, errors.New("billing.priceTimeRange.utcOffset does not match timeZone at billedAt")
		}
	}
	if event.Billing.Currency != "USD" {
		return event, errors.New("invalid currency")
	}
	switch event.SchemaVersion {
	case 1:
		if len(rawFields.Billing.SettlementOutcome) != 0 || event.Billing.SettlementOutcome != "" {
			return event, errors.New("schemaVersion=1 must not declare billing.settlementOutcome")
		}
	case 2:
		switch event.Billing.SettlementOutcome {
		case BillingSettlementOutcomeUnavailable:
			if !jsonNull(rawFields.Billing.TotalTokens) || len(rawFields.Billing.Items) == 0 || jsonNull(rawFields.Billing.Items) || len(event.Billing.Items) != 0 || !jsonNull(rawFields.Billing.TotalAmount) {
				return event, errors.New("billing UNAVAILABLE requires null totalTokens, empty items, and null totalAmount")
			}
			return event, nil
		case BillingSettlementOutcomeSettled:
			if len(rawFields.Billing.Items) == 0 || jsonNull(rawFields.Billing.Items) {
				return event, errors.New("billing SETTLED requires items")
			}
		default:
			return event, errors.New("unsupported billing.settlementOutcome")
		}
	}
	if len(rawFields.Billing.TotalTokens) == 0 || jsonNull(rawFields.Billing.TotalTokens) || event.Billing.TotalTokens < 0 || len(rawFields.Billing.TotalAmount) == 0 || jsonNull(rawFields.Billing.TotalAmount) {
		return event, errors.New("invalid totalTokens or currency")
	}
	total, err := billingDecimal(event.Billing.TotalAmount)
	if err != nil {
		return event, fmt.Errorf("invalid totalAmount: %w", err)
	}
	maxSettlementUSD := decimal.NewFromInt(math.MaxInt64).Div(decimal.NewFromInt(100))
	if total.GreaterThan(maxSettlementUSD) {
		return event, errors.New("totalAmount exceeds int64 cents compatibility range")
	}
	sum := decimal.Zero
	for i, item := range event.Billing.Items {
		if strings.TrimSpace(item.Type) == "" || len(item.Type) > 128 || item.TokenCount <= 0 {
			return event, fmt.Errorf("invalid items[%d] type or tokenCount", i)
		}
		if item.PriceUnit != "1M_tokens" {
			return event, fmt.Errorf("invalid items[%d].priceUnit", i)
		}
		if _, ok := billingFinalizedPricingTypes[item.PricingType]; !ok {
			return event, fmt.Errorf("invalid items[%d].pricingType", i)
		}
		if _, err := billingDecimal(item.UnitPrice); err != nil {
			return event, fmt.Errorf("invalid items[%d].unitPrice: %w", i, err)
		}
		amount, err := billingDecimal(item.Amount)
		if err != nil {
			return event, fmt.Errorf("invalid items[%d].amount: %w", i, err)
		}
		sum = sum.Add(amount)
	}
	if !sum.Equal(total) {
		return event, errors.New("items amount sum does not equal totalAmount")
	}
	return event, nil
}

func jsonNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func opaqueBillingRequestID(value string) bool {
	return value != "" && len([]rune(value)) <= maxUpstreamRequestIDRunes && !strings.ContainsRune(value, '\x00')
}

func billingDecimal(raw string) (decimal.Decimal, error) {
	if !decimalText(raw) {
		return decimal.Zero, errors.New("decimal must be a non-empty canonical string")
	}
	d, err := decimal.NewFromString(raw)
	if err != nil || d.IsNegative() {
		return decimal.Zero, errors.New("decimal must be non-negative")
	}
	// PostgreSQL numeric(38,18) permits at most 20 integer digits and 18
	// fractional digits. A 38-digit integer therefore does not fit even though
	// its standalone precision is 38.
	if d.Exponent() < -18 || !d.LessThan(decimal.New(1, 20)) {
		return decimal.Zero, errors.New("decimal exceeds numeric(38,18)")
	}
	return d, nil
}

func decimalID(v string) bool {
	if v == "" || len(v) > 32 {
		return false
	}
	nonzero := false
	for _, r := range v {
		if r < '0' || r > '9' {
			return false
		}
		nonzero = nonzero || r != '0'
	}
	return nonzero
}

func decimalText(v string) bool {
	if v == "" || strings.TrimSpace(v) != v {
		return false
	}
	dot := false
	digits := 0
	for _, r := range v {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == '.' && !dot:
			dot = true
		default:
			return false
		}
	}
	return digits > 0 && v[0] != '.' && v[len(v)-1] != '.'
}

func parseExactUTC(raw string) (time.Time, error) {
	if raw == "" || !strings.HasSuffix(raw, "Z") {
		return time.Time{}, errors.New("timestamp must use a Z suffix")
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || parsed.IsZero() {
		return time.Time{}, errors.New("timestamp must be ISO 8601 UTC")
	}
	return parsed.UTC(), nil
}

type managedToolBilling struct {
	SuccessfulCalls int64
	Amount          decimal.Decimal
	Billing         *BillingBreakdown
	NeedsSettlement bool
}

func (m managedToolBilling) newCharge() decimal.Decimal {
	if m.NeedsSettlement {
		return m.Amount
	}
	return decimal.Zero
}

func storedManagedToolBilling(usage *BillingUsageContext) (managedToolBilling, error) {
	if usage == nil || usage.TargetKind != BillingFinalizedTargetUsage || usage.ToolBillingStatus == "" || usage.ToolBillingStatus == "not_applicable" {
		return managedToolBilling{}, nil
	}
	if usage.ToolBillingStatus == "waiting_bill" {
		if usage.ReportSchemaVersion < 3 || usage.ToolSuccessfulCalls <= 0 {
			return managedToolBilling{}, fmt.Errorf("pending tool billing context is invalid")
		}
		charge, err := managedToolChargeFromSnapshot(usage.ToolSuccessfulCalls, usage.ToolPricingSnapshot)
		if err != nil {
			return managedToolBilling{}, err
		}
		amount, _ := decimal.NewFromString(charge.AmountUSD)
		return managedToolBilling{SuccessfulCalls: charge.SuccessfulCalls, Amount: amount, Billing: charge.Billing, NeedsSettlement: true}, nil
	}
	if usage.ToolBillingStatus != "settled" {
		return managedToolBilling{}, fmt.Errorf("stored tool billing status is invalid")
	}
	if usage.ToolSuccessfulCalls <= 0 {
		return managedToolBilling{}, fmt.Errorf("settled tool billing has no successful calls")
	}
	amount, err := billingDecimal(usage.ToolCostUSD)
	if err != nil || amount.IsZero() {
		return managedToolBilling{}, fmt.Errorf("settled tool billing amount is invalid")
	}
	original, err := billingDecimal(usage.ToolOriginalCostUSD)
	if err != nil || !original.Equal(amount) {
		return managedToolBilling{}, fmt.Errorf("settled tool original amount is invalid")
	}
	wantPrice, _ := decimal.NewFromString(WebSearchPriceUSDExact)
	want := wantPrice.Mul(decimal.NewFromInt(usage.ToolSuccessfulCalls)).Div(decimal.NewFromInt(1000)).Round(18)
	if !amount.Equal(want) {
		return managedToolBilling{}, fmt.Errorf("settled tool billing amount does not match its immutable quantity")
	}
	return managedToolBilling{SuccessfulCalls: usage.ToolSuccessfulCalls, Amount: amount}, nil
}

func buildUnavailableToolBreakdown(managedTool managedToolBilling) (json.RawMessage, error) {
	if managedTool.SuccessfulCalls == 0 {
		return nil, nil
	}
	return json.Marshal(managedTool.Billing)
}

func buildOfficialBillingBreakdown(event BillingFinalizedEvent, discount, discounted string) (json.RawMessage, error) {
	return buildBillingBreakdown(event, discount, discounted, managedToolBilling{})
}

func buildBillingBreakdown(event BillingFinalizedEvent, discount, discountedModel string, managedTool managedToolBilling) (json.RawMessage, error) {
	discountDecimal, err := decimal.NewFromString(discount)
	if err != nil {
		return nil, err
	}
	factor := decimal.NewFromInt(100).Sub(discountDecimal).Div(decimal.NewFromInt(100))
	discountedModelDecimal, err := decimal.NewFromString(discountedModel)
	if err != nil {
		return nil, err
	}
	discountedItems := make([]decimal.Decimal, len(event.Billing.Items))
	sumDiscountedItems := decimal.Zero
	for i, item := range event.Billing.Items {
		amount, err := decimal.NewFromString(item.Amount)
		if err != nil {
			return nil, err
		}
		discountedItems[i] = amount.Mul(factor).Round(18)
		sumDiscountedItems = sumDiscountedItems.Add(discountedItems[i])
	}
	// Quantizing each line independently can create a residual even though the
	// official line amounts reconcile. Allocate that residual deterministically
	// so exact export validation always sees line sum == discounted total.
	residual := discountedModelDecimal.Sub(sumDiscountedItems)
	if residual.IsPositive() && len(discountedItems) > 0 {
		discountedItems[len(discountedItems)-1] = discountedItems[len(discountedItems)-1].Add(residual)
	} else if residual.IsNegative() {
		remaining := residual.Abs()
		for i := len(discountedItems) - 1; i >= 0 && remaining.IsPositive(); i-- {
			take := discountedItems[i]
			if take.GreaterThan(remaining) {
				take = remaining
			}
			discountedItems[i] = discountedItems[i].Sub(take)
			remaining = remaining.Sub(take)
		}
		if remaining.IsPositive() {
			return nil, errors.New("discounted item allocation underflow")
		}
	}
	items := make([]map[string]any, 0, len(event.Billing.Items))
	for i, item := range event.Billing.Items {
		amount, _ := decimal.NewFromString(item.Amount)
		unitPrice, _ := decimal.NewFromString(item.UnitPrice)
		unitPriceFloat, _ := unitPrice.Float64()
		originalFloat, _ := amount.Float64()
		discountedItem := discountedItems[i]
		discountedItemFloat, _ := discountedItem.Float64()
		items = append(items, map[string]any{
			"item_id": item.Type, "quantity": item.TokenCount, "unit": "tokens",
			"unit_price_usd_per_1m": unitPriceFloat, "unit_price_usd_per_1m_exact": item.UnitPrice,
			"original_cost_usd": originalFloat, "cost_usd": discountedItemFloat,
			"original_cost_usd_exact": item.Amount,
			"cost_usd_exact":          discountedItem.String(),
			"price_unit":              item.PriceUnit, "pricing_type": item.PricingType,
		})
	}
	if managedTool.SuccessfulCalls > 0 {
		amountFloat, _ := managedTool.Amount.Float64()
		unitPriceFloat := float64(10)
		unitPriceExact := WebSearchPriceUSDExact
		priceUnit := WebSearchPriceUnit
		pricingType := "platform_fixed"
		if managedTool.Billing != nil && len(managedTool.Billing.Items) == 1 {
			unitPriceFloat = managedTool.Billing.Items[0].UnitPriceUSD
			unitPriceExact = managedTool.Billing.Items[0].UnitPriceUSDExact
			priceUnit = managedTool.Billing.Items[0].PriceUnit
			pricingType = managedTool.Billing.Items[0].PricingType
		}
		items = append(items, map[string]any{
			"item_id": "web_search", "quantity": managedTool.SuccessfulCalls, "unit": "calls",
			"unit_price_usd": unitPriceFloat, "unit_price_usd_exact": unitPriceExact,
			"original_cost_usd": amountFloat, "cost_usd": amountFloat,
			"original_cost_usd_exact": managedTool.Amount.String(),
			"cost_usd_exact":          managedTool.Amount.String(),
			"price_unit":              priceUnit, "pricing_type": pricingType,
		})
	}
	official, _ := decimal.NewFromString(event.Billing.TotalAmount)
	originalTotal := official.Add(managedTool.Amount).Round(18)
	chargedTotal := discountedModelDecimal.Add(managedTool.Amount).Round(18)
	officialFloat, _ := official.Float64()
	originalTotalFloat, _ := originalTotal.Float64()
	discountedModelFloat, _ := discountedModelDecimal.Float64()
	chargedTotalFloat, _ := chargedTotal.Float64()
	managedToolFloat, _ := managedTool.Amount.Float64()
	snapshot := map[string]any{
		"source": "apigo", "schema_version": event.SchemaVersion,
		"event_id": event.EventID, "request_id": event.Billing.RequestID,
		"api_type": event.Billing.APIType, "model_code": event.Billing.ModelCode,
		"request_time": event.Billing.RequestTime, "billed_at": event.Billing.BilledAt,
		"total_tokens": event.Billing.TotalTokens, "currency": event.Billing.Currency,
		"items": items, "official_items": event.Billing.Items, "official_total_amount": event.Billing.TotalAmount,
		"discount_off_percent": discount, "discounted_total_amount": chargedTotal.String(),
		"model_original_cost_usd_exact":   event.Billing.TotalAmount,
		"model_discounted_cost_usd_exact": discountedModelDecimal.String(),
		"managed_tool_cost_usd_exact":     managedTool.Amount.String(),
		"managed_tool_cost_usd":           managedToolFloat,
		"original_cost_usd_exact":         originalTotal.String(),
		"subtotal_usd_exact":              chargedTotal.String(), "charged_cost_usd_exact": chargedTotal.String(),
		"original_cost_usd": originalTotalFloat, "subtotal_usd": chargedTotalFloat,
		"charged_cost_usd": chargedTotalFloat, "rounding_adjustment_usd": 0,
		"model_original_cost_usd": officialFloat, "model_discounted_cost_usd": discountedModelFloat,
	}
	if priceRange := event.Billing.PriceTimeRange; priceRange != nil {
		snapshot["price_time_range"] = map[string]any{
			"name": priceRange.Name, "weekdays": priceRange.Weekdays,
			"start_minute": priceRange.StartMinute, "end_minute": priceRange.EndMinute,
			"time_zone": priceRange.TimeZone, "utc_offset": priceRange.UTCOffset,
		}
	}
	return json.Marshal(snapshot)
}

var billingFinalizedAPITypes = map[string]struct{}{"chat": {}, "responses": {}, "messages": {}, "gemini": {}}
var billingFinalizedPricingTypes = map[string]struct{}{"standard": {}, "long_context": {}}
var billingFinalizedItemTypes = map[string]struct{}{
	"input_tokens": {}, "cached_input_tokens": {}, "cache_creation_5m_tokens": {},
	"cache_creation_1h_tokens": {}, "cache_read_tokens": {}, "cache_write_tokens": {},
	"input_audio_tokens": {}, "output_tokens": {}, "output_cached_tokens": {},
	"output_audio_tokens": {}, "output_text_tokens": {}, "output_image_tokens": {},
	"reasoning_tokens": {},
}
