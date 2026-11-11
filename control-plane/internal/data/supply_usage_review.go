package data

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const maxReviewUsageBytes = 64 * 1024

var reviewNumberPattern = regexp.MustCompile(`^-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?$`)
var reviewFieldPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,63}$`)
var reviewTTLBucketPattern = regexp.MustCompile(`^ttl_[a-z0-9]+_tokens$`)

var reviewUsageFields = map[string]bool{
	"input_tokens": true, "output_tokens": true, "total_tokens": true,
	"prompt_tokens": true, "completion_tokens": true,
	"input_tokens_details": true, "output_tokens_details": true,
	"input_token_details": true, "output_token_details": true,
	"prompt_tokens_details": true, "completion_tokens_details": true,
	"cached_tokens": true, "cached_tokens_details": true,
	"cache_write_tokens": true, "cache_write_tokens_details": true,
	"reasoning_tokens": true, "audio_tokens": true, "image_tokens": true,
	"cache_creation_input_tokens": true, "cache_creation_input_1h_tokens": true,
	"cache_read_input_tokens": true, "cache_creation": true,
	"ephemeral_5m_input_tokens": true, "ephemeral_1h_input_tokens": true,
	"promptTokenCount": true, "prompt_token_count": true,
	"cachedContentTokenCount": true, "cached_content_token_count": true,
	"toolUsePromptTokenCount": true, "tool_use_prompt_token_count": true,
	"candidatesTokenCount": true, "candidates_token_count": true,
	"thoughtsTokenCount": true, "thoughts_token_count": true,
	"promptTokensDetails": true, "candidatesTokensDetails": true,
	"cacheTokensDetails": true, "modality": true,
	"tokenCount": true, "token_count": true,
}

type supplyUsageReviewFact struct {
	ReservationID string `gorm:"type:uuid;primaryKey"`
	APIKeyID      int64
	RequestID     string `gorm:"type:uuid"`
	PayloadHash   string `gorm:"type:char(64);primaryKey"`
	ProviderUsage []byte `gorm:"type:jsonb"`
	ToolFacts     []byte `gorm:"type:jsonb"`
	ReportFacts   []byte `gorm:"type:jsonb"`
	Reason        string
	ReceivedAt    time.Time
	ResolvedAt    *time.Time
}

func (supplyUsageReviewFact) TableName() string { return "supply_usage_review_facts" }

type reviewReportFacts struct {
	Source                  string `json:"source"`
	ResourceStatus          string `json:"resource_status"`
	DeliveryStatus          string `json:"delivery_status"`
	Family                  string `json:"family"`
	RawUsageSHA256          string `json:"raw_usage_sha256"`
	RawToolFactsSHA256      string `json:"raw_tool_facts_sha256,omitempty"`
	UpstreamRequestIDSHA256 string `json:"upstream_request_id_sha256,omitempty"`
	RedactedFields          int    `json:"redacted_fields"`
	InputTokens             int    `json:"input_tokens"`
	CachedTokens            int    `json:"cached_tokens"`
	CacheWriteTokens        int    `json:"cache_write_tokens"`
	CacheWrite5mTokens      int    `json:"cache_write_5m_tokens"`
	CacheWrite1hTokens      int    `json:"cache_write_1h_tokens"`
	CacheWrite30mTokens     int    `json:"cache_write_30m_tokens"`
	CacheWrite12hTokens     int    `json:"cache_write_12h_tokens"`
	OutputTokens            int    `json:"output_tokens"`
	ReasoningTokens         int    `json:"reasoning_tokens"`
	FirstTokenMs            int    `json:"first_token_ms"`
	DurationMs              int    `json:"duration_ms"`
}

func (r *gatewayRepo) RecordUnpriceableSupplyUsage(ctx context.Context, fact *biz.GatewayUnpriceableSupplyUsage) error {
	if fact == nil {
		return apierr.New(apierr.ValidationFailed, "unpriceable usage fact is required")
	}
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return recordUnpriceableSupplyUsageTx(tx, fact)
	})
}

// recordUnpriceableSupplyUsageTx stores an immutable, text-scrubbed native
// usage fact and an unsettled Usage placeholder before acknowledging Gateway.
// The supplier and spend-budget holds stay reserved for a later confirmation.
func recordUnpriceableSupplyUsageTx(tx *gorm.DB, fact *biz.GatewayUnpriceableSupplyUsage) error {
	if tx == nil || fact == nil || !reviewReasonAllowed(fact.Reason) {
		return apierr.New(apierr.ValidationFailed, "invalid unpriceable usage fact")
	}
	in := &fact.Report
	if in.APIKeyID <= 0 || uuid.Validate(in.RequestID) != nil || uuid.Validate(in.SupplyReservationID) != nil {
		return apierr.New(apierr.ValidationFailed, "invalid supply usage identity")
	}
	if in.UnpriceableReason != "" && in.UnpriceableReason != fact.Reason {
		return apierr.New(apierr.ValidationFailed, "usage review reason does not match the report")
	}
	in.UnpriceableReason = fact.Reason
	if err := biz.ValidateUsageReport(in); err != nil {
		return err
	}
	providerUsage, redactedUsage, err := scrubReviewUsage(in.ProviderUsage, true)
	if err != nil {
		return apierr.New(apierr.ValidationFailed, "native usage cannot be retained safely")
	}
	var toolFacts []byte
	redactedTool := 0
	if len(in.ToolFacts) > 0 {
		toolFacts, redactedTool, err = scrubReviewUsage(in.ToolFacts, false)
		if err != nil {
			return apierr.New(apierr.ValidationFailed, "tool usage cannot be retained safely")
		}
	}
	var reservation SupplyReservation
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND api_key_id=? AND request_id=?", in.SupplyReservationID, in.APIKeyID, in.RequestID).Take(&reservation).Error; err != nil {
		return apierr.New(apierr.Conflict, "usage has no associated claimed supply reservation")
	}
	if reservation.DispatchStatus != "dispatched" || (reservation.Status != "reserved" && reservation.Status != "unknown") {
		return apierr.New(apierr.Conflict, "usage has no pending claimed supply reservation")
	}
	var existing UsageRecord
	lookup := tx.Where("api_key_id=? AND request_id=?", in.APIKeyID, in.RequestID).Take(&existing).Error
	if lookup != nil && !errors.Is(lookup, gorm.ErrRecordNotFound) {
		return lookup
	}
	if lookup == nil && (existing.Settled || existing.BillingFailureReason == nil || *existing.BillingFailureReason != "supply_outcome_unconfirmed") {
		return apierr.New(apierr.Conflict, "usage already has a different terminal record")
	}
	metadata := reviewReportFacts{
		Source: "supply_report", ResourceStatus: in.ResourceStatus, DeliveryStatus: in.DeliveryStatus,
		Family: reviewFamily(in.Family), RawUsageSHA256: reviewHash(in.ProviderUsage),
		RedactedFields: redactedUsage + redactedTool,
		InputTokens:    in.InputTokens, CachedTokens: in.CachedTokens, CacheWriteTokens: in.CacheWriteTokens,
		CacheWrite5mTokens: in.CacheWrite5mTokens, CacheWrite1hTokens: in.CacheWrite1hTokens,
		CacheWrite30mTokens: in.CacheWrite30mTokens, CacheWrite12hTokens: in.CacheWrite12hTokens,
		OutputTokens: in.OutputTokens, ReasoningTokens: in.ReasoningTokens,
		FirstTokenMs: in.FirstTokenMs, DurationMs: in.DurationMs,
	}
	if len(in.ToolFacts) > 0 {
		metadata.RawToolFactsSHA256 = reviewHash(in.ToolFacts)
	}
	if in.UpstreamRequestID != "" {
		metadata.UpstreamRequestIDSHA256 = reviewHash([]byte(in.UpstreamRequestID))
	}
	reportFacts, err := json.Marshal(metadata)
	if err != nil || len(reportFacts) > 16*1024 {
		return apierr.New(apierr.ValidationFailed, "review metadata exceeds safe bound")
	}
	hashMaterial := append(append(append([]byte(fact.Reason), reportFacts...), providerUsage...), toolFacts...)
	review := supplyUsageReviewFact{
		ReservationID: reservation.ID, APIKeyID: in.APIKeyID, RequestID: in.RequestID,
		PayloadHash: reviewHash(hashMaterial), ProviderUsage: providerUsage, ToolFacts: toolFacts,
		ReportFacts: reportFacts, Reason: fact.Reason, ReceivedAt: time.Now().UTC(),
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&review).Error; err != nil {
		return err
	}
	if err := settleSupplyTx(tx, biz.SupplySettleInput{ReservationID: reservation.ID, RequestID: in.RequestID, Outcome: biz.SupplyOutcomeUnknown}); err != nil {
		return err
	}
	if lookup == nil {
		in.DeliveryStatus, in.CostUSD, in.OriginalCostUSD = "unknown", "0", "0"
		if fact.Reason == biz.SupplyUpstreamRequestIDUntrusted {
			in.UpstreamRequestID = ""
		} else {
			in.OK = false
		}
		return nil
	}
	// Existing unknown records are immutable while every distinct raw fact is
	// retained. A later valid report replaces the placeholder exactly once.
	placeholder := *in
	placeholder.Family, placeholder.Vendor, placeholder.Model = reservation.Protocol, reservation.Protocol, reservation.ModelSlug
	placeholder.ProviderUsage, placeholder.ToolFacts = providerUsage, nil
	placeholder.DeliveryStatus, placeholder.OK, placeholder.ErrorCode = "unknown", false, fact.Reason
	if fact.Reason == biz.SupplyUpstreamRequestIDUntrusted {
		// Only the hash belongs in the review audit. A later trusted provider ID
		// can fill this empty field while preserving the original success fact.
		placeholder.UpstreamRequestID, placeholder.OK = "", true
	}
	// The native blob and report facts carry anomalous counts. UsageRecord uses
	// PostgreSQL integer columns, so its pending placeholder stores no counts.
	placeholder.InputTokens, placeholder.OutputTokens = 0, 0
	placeholder.CachedTokens, placeholder.ReasoningTokens = 0, 0
	placeholder.CacheWriteTokens, placeholder.CacheWrite5mTokens, placeholder.CacheWrite1hTokens = 0, 0, 0
	placeholder.CacheWrite30mTokens, placeholder.CacheWrite12hTokens = 0, 0
	placeholder.FirstTokenMs, placeholder.DurationMs = 0, 0
	placeholder.CostUSD, placeholder.OriginalCostUSD = "0", "0"
	placeholder.CostUsdCents, placeholder.OriginalCostUsdCents = 0, nil
	placeholder.ToolSuccessfulCalls, placeholder.ToolBillingStatus = 0, "not_applicable"
	placeholder.ToolCostUSD, placeholder.ToolOriginalCostUSD = "0", "0"
	placeholder.ToolPricingSnapshot, placeholder.ToolBilling, placeholder.Billing = nil, nil, nil
	if fact.Reason == biz.SupplyUpstreamRequestIDUntrusted {
		if err := biz.ValidateUsageReport(&placeholder); err != nil {
			return err
		}
	}
	if _, _, err := settleUsageWithResult(tx, &placeholder); err != nil {
		return err
	}
	*in = placeholder
	return nil
}

func reviewReasonAllowed(reason string) bool {
	return reason == "usage_pricing_unsupported" || reason == "supply_usage_family_mismatch" || reason == biz.SupplyUpstreamRequestIDUntrusted
}

func reviewHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func reviewFamily(family string) string {
	switch strings.ToLower(strings.TrimSpace(family)) {
	case "openai", "anthropic", "gemini", "typesafe":
		return strings.ToLower(strings.TrimSpace(family))
	default:
		return "unknown"
	}
}

func scrubReviewUsage(raw json.RawMessage, nativeUsage bool) ([]byte, int, error) {
	if len(raw) == 0 {
		raw = []byte(`{}`)
	}
	if len(raw) > maxReviewUsageBytes {
		return nil, 0, fmt.Errorf("usage exceeds %d bytes", maxReviewUsageBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, 0, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, 0, fmt.Errorf("usage has trailing data")
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, 0, fmt.Errorf("usage must be an object")
	}
	redacted := 0
	clean, keep := scrubReviewValue(object, "", 0, nativeUsage, &redacted)
	if !keep {
		return nil, 0, fmt.Errorf("usage cannot be scrubbed")
	}
	out, err := json.Marshal(clean)
	if err != nil || len(out) > maxReviewUsageBytes {
		return nil, 0, fmt.Errorf("scrubbed usage exceeds safe bound")
	}
	return out, redacted, nil
}

func scrubReviewValue(value any, key string, depth int, nativeUsage bool, redacted *int) (any, bool) {
	if depth > 12 {
		*redacted++
		return nil, false
	}
	switch typed := value.(type) {
	case map[string]any:
		clean := make(map[string]any, len(typed))
		for name, child := range typed {
			if !reviewFieldPattern.MatchString(name) || (nativeUsage && !reviewUsageFields[name] && !reviewTTLBucketPattern.MatchString(name)) {
				*redacted++
				continue
			}
			if safe, keep := scrubReviewValue(child, name, depth+1, nativeUsage, redacted); keep {
				clean[name] = safe
			}
		}
		return clean, true
	case []any:
		clean := make([]any, 0, len(typed))
		for _, child := range typed {
			if safe, keep := scrubReviewValue(child, key, depth+1, nativeUsage, redacted); keep {
				clean = append(clean, safe)
			}
		}
		return clean, true
	case json.Number:
		return typed, true
	case bool:
		return typed, true
	case nil:
		if nativeUsage && (reviewUsageFields[key] || reviewTTLBucketPattern.MatchString(key)) {
			return nil, true
		}
	case string:
		if (key == "modality" && (typed == "text" || typed == "image" || typed == "audio" || typed == "video")) ||
			(key == "tool_type" && typed == "web_search") {
			return typed, true
		}
		if len(typed) <= 64 && reviewNumberPattern.MatchString(typed) {
			return json.Number(typed), true
		}
	}
	*redacted++
	return nil, false
}

func resolveSupplyUsageReviewFactsTx(tx *gorm.DB, reservationID string) error {
	return tx.Model(&supplyUsageReviewFact{}).Where("reservation_id=? AND resolved_at IS NULL", reservationID).
		Update("resolved_at", time.Now().UTC()).Error
}
