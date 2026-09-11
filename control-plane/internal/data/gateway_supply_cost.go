package data

import (
	"fmt"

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
	outcome := biz.SupplyOutcomeFailed
	if in.DeliveryStatus == "unknown" {
		outcome = biz.SupplyOutcomeUnknown
	} else if in.OK {
		outcome = biz.SupplyOutcomeSucceeded
	}
	if err := settleSupplyTx(tx, biz.SupplySettleInput{
		ReservationID: in.SupplyReservationID, RequestID: in.RequestID,
		InputTokens: int64(in.InputTokens), OutputTokens: int64(in.OutputTokens), CachedInputTokens: int64(in.CachedTokens),
		ReasoningTokens: int64(in.ReasoningTokens), CacheWrite5mTokens: int64(in.CacheWrite5mTokens), CacheWrite1hTokens: int64(in.CacheWrite1hTokens), Outcome: outcome,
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
