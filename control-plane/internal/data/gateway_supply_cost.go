package data

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/gorm"
)

// settleSupplyUsageCost keeps usage facts and both reservation ledgers in the
// same transaction. Public catalog changes cannot reprice an admitted request.
func settleSupplyUsageCost(tx *gorm.DB, in *biz.GatewayReportInput) error {
	var reservation SupplyReservation
	if err := tx.Where("id = ? AND api_key_id = ? AND request_id = ?",
		in.SupplyReservationID, in.APIKeyID, in.RequestID).Take(&reservation).Error; err != nil {
		return fmt.Errorf("resolve usage reservation: %w", err)
	}
	if err := validateSupplyUsageFamily(&reservation, in); err != nil {
		return err
	}
	if err := validateFrozenDecisionUsage(&reservation, in); err != nil {
		return &biz.GatewayReportError{HTTPStatus: 400, Code: "usage_pricing_unsupported", Message: err.Error()}
	}
	if reservation.Protocol == "typesafe" && !supplyReportHasUsageFacts(in) {
		return &biz.GatewayReportError{HTTPStatus: 400, Code: "usage_pricing_unsupported", Message: "TypeSafe supply usage is missing"}
	}
	if in.CacheWriteTokens > 0 && !reservationCanPriceWrite(&reservation) {
		return &biz.GatewayReportError{HTTPStatus: 400, Code: "usage_pricing_unsupported", Message: "cache-write usage has no frozen pricing contract"}
	}
	if err := validateNativeTTLWriteUsage(&reservation, biz.SupplySettleInput{CacheWriteTokens: int64(in.CacheWriteTokens), CacheWrite5mTokens: int64(in.CacheWrite5mTokens), CacheWrite1hTokens: int64(in.CacheWrite1hTokens), CacheWrite30mTokens: int64(in.CacheWrite30mTokens), CacheWrite12hTokens: int64(in.CacheWrite12hTokens), ProviderUsage: in.ProviderUsage}); err != nil {
		return &biz.GatewayReportError{HTTPStatus: 400, Code: "usage_pricing_unsupported", Message: err.Error()}
	}
	if reservation.UpstreamProtocol != nil && *reservation.UpstreamProtocol == "openai_decisions" {
		if err := validateNativeDecisionsWriteUsage(in.ProviderUsage, in.CacheWriteTokens); err != nil {
			return &biz.GatewayReportError{HTTPStatus: 400, Code: "usage_pricing_unsupported", Message: err.Error()}
		}
	}
	if decisionInputUsageExceedsBound(&reservation, biz.SupplySettleInput{InputTokens: int64(in.InputTokens), CachedInputTokens: int64(in.CachedTokens), CacheWriteTokens: int64(in.CacheWriteTokens)}) ||
		flatInputUsageExceedsBound(&reservation, biz.SupplySettleInput{InputTokens: int64(in.InputTokens), CachedInputTokens: int64(in.CachedTokens), CacheWriteTokens: int64(in.CacheWriteTokens), CacheWrite5mTokens: int64(in.CacheWrite5mTokens), CacheWrite1hTokens: int64(in.CacheWrite1hTokens)}) ||
		ttlInputUsageExceedsBound(&reservation, biz.SupplySettleInput{InputTokens: int64(in.InputTokens), CachedInputTokens: int64(in.CachedTokens), CacheWriteTokens: int64(in.CacheWriteTokens), CacheWrite5mTokens: int64(in.CacheWrite5mTokens), CacheWrite1hTokens: int64(in.CacheWrite1hTokens)}) {
		return &biz.GatewayReportError{HTTPStatus: 400, Code: "usage_pricing_unsupported", Message: "input usage exceeds the frozen offer ceiling"}
	}
	outcome := biz.SupplyOutcomeFailed
	if in.DeliveryStatus == "unknown" {
		outcome = biz.SupplyOutcomeUnknown
	} else if in.OK {
		outcome = biz.SupplyOutcomeSucceeded
	}
	if err := settleSupplyTx(tx, biz.SupplySettleInput{
		ReservationID: in.SupplyReservationID, RequestID: in.RequestID,
		InputTokens: int64(in.InputTokens), OutputTokens: int64(in.OutputTokens), CachedInputTokens: int64(in.CachedTokens),
		ReasoningTokens: int64(in.ReasoningTokens), CacheWrite5mTokens: int64(in.CacheWrite5mTokens), CacheWrite1hTokens: int64(in.CacheWrite1hTokens), CacheWriteTokens: int64(in.CacheWriteTokens), CacheWrite30mTokens: int64(in.CacheWrite30mTokens), CacheWrite12hTokens: int64(in.CacheWrite12hTokens), ProviderUsage: in.ProviderUsage, Outcome: outcome,
	}); err != nil {
		return err
	}
	if err := tx.Where("id = ?", reservation.ID).Take(&reservation).Error; err != nil {
		return err
	}
	in.CostUSD = "0"
	if reservation.Status == "settled" && reservation.EmployeeSettledAmount != nil {
		in.CostUSD = reservation.EmployeeSettledAmount.String()
	}
	if reservation.Status == "unknown" {
		in.DeliveryStatus = "unknown"
	}
	in.OriginalCostUSD = "0"
	if reservation.Status == "settled" && reservation.SettledAmount != nil {
		in.OriginalCostUSD = reservation.SettledAmount.String()
	}
	in.CostUsdCents = decimalCents(in.CostUSD)
	originalCents := decimalCents(in.OriginalCostUSD)
	in.OriginalCostUsdCents = &originalCents
	in.RetailPriceUnavailable = false
	return nil
}

// validateSupplyUsageFamily never reprices a usage blob using the client-facing
// protocol. Both legacy and v2 reservations freeze the actual supplier family.
// Responses -> Messages therefore requires family=anthropic even when the
// delivered endpoint is /v1/responses; a mismatch rejects the whole transaction.
// An empty failed/unknown report has no native usage to interpret. Older
// Gateways defaulted that field to openai, so its attribution comes from the
// frozen reservation and remains stable for a later unknown-outcome confirmation.
func validateSupplyUsageFamily(reservation *SupplyReservation, in *biz.GatewayReportInput) error {
	expected := reservation.Protocol
	actual := strings.ToLower(strings.TrimSpace(in.Family))
	if !supplyProtocolFamilyValid(expected) || (supplyReportHasUsageFacts(in) && actual != expected) {
		return &biz.GatewayReportError{
			HTTPStatus: 400, Code: "supply_usage_family_mismatch",
			Message: "usage family does not match the frozen supplier protocol",
		}
	}
	if in.Vendor == in.Family || in.Vendor == "" {
		in.Vendor = expected
	}
	in.Family = expected
	return nil
}

func supplyReportHasUsageFacts(in *biz.GatewayReportInput) bool {
	if in.OK || in.InputTokens != 0 || in.OutputTokens != 0 || in.CachedTokens != 0 || in.ReasoningTokens != 0 ||
		in.CacheWrite5mTokens != 0 || in.CacheWrite1hTokens != 0 || in.CacheWriteTokens != 0 || in.CacheWrite30mTokens != 0 || in.CacheWrite12hTokens != 0 {
		return true
	}
	if len(in.ProviderUsage) == 0 {
		return false
	}
	var usage map[string]json.RawMessage
	return json.Unmarshal(in.ProviderUsage, &usage) != nil || len(usage) > 0
}
