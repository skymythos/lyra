package data

import (
	"fmt"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/gorm"
)

// settleSupplyUsageCost keeps usage facts and both reservation ledgers in the
// same transaction. Public catalog changes cannot reprice an admitted request.
func settleSupplyUsageCost(tx *gorm.DB, in *biz.GatewayReportInput) error {
	var reservation WorkspaceSupplyReservation
	if err := tx.Where("id = ? AND workspace_id = ? AND api_key_id = ? AND request_id = ?",
		in.SupplyReservationID, in.WorkspaceID, in.APIKeyID, in.RequestID).Take(&reservation).Error; err != nil {
		return fmt.Errorf("resolve usage reservation: %w", err)
	}
	outcome := biz.SupplyOutcomeFailed
	if in.DeliveryStatus == "unknown" {
		outcome = biz.SupplyOutcomeUnknown
	} else if in.OK {
		outcome = biz.SupplyOutcomeSucceeded
	}
	if err := settleWorkspaceSupplyTx(tx, biz.WorkspaceSupplySettleInput{
		ReservationID: in.SupplyReservationID, RequestID: in.RequestID, WorkspaceID: in.WorkspaceID,
		InputTokens: int64(in.InputTokens), OutputTokens: int64(in.OutputTokens), CachedInputTokens: int64(in.CachedTokens),
		ReasoningTokens: int64(in.ReasoningTokens), CacheWrite5mTokens: int64(in.CacheWrite5mTokens), CacheWrite1hTokens: int64(in.CacheWrite1hTokens), Outcome: outcome,
	}); err != nil {
		return err
	}
	if err := tx.Where("id = ?", reservation.ID).Take(&reservation).Error; err != nil {
		return err
	}
	in.CostUSD = "0"
	if reservation.Status == "settled" && reservation.SettledAmount != nil {
		in.CostUSD = reservation.SettledAmount.String()
	}
	if reservation.Status == "unknown" {
		in.DeliveryStatus = "unknown"
	}
	in.OriginalCostUSD = in.CostUSD
	in.CostUsdCents = decimalCents(in.CostUSD)
	originalCents := in.CostUsdCents
	in.OriginalCostUsdCents = &originalCents
	in.RetailPriceUnavailable = false
	return nil
}
