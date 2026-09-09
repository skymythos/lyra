package data

import (
	"fmt"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const workspaceDailySettlementProjectionStateID int16 = 1

func ensureWorkspaceDailySettlementHistory(tx *gorm.DB, startedAt time.Time) error {
	if tx == nil || startedAt.IsZero() {
		return fmt.Errorf("invalid workspace daily settlement history boundary")
	}
	row := &WorkspaceDailySettlementProjectionState{
		ID:               workspaceDailySettlementProjectionStateID,
		HistoryStartedAt: startedAt.UTC(),
		CreatedAt:        startedAt.UTC(),
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error
}

func appendWalletBalanceEvent(tx *gorm.DB, workspaceID int64, kind, deltaRaw, sourceRef string, occurredAt time.Time) error {
	if workspaceID <= 0 || occurredAt.IsZero() {
		return fmt.Errorf("invalid wallet balance event")
	}
	delta, err := money.ParseDecimal(deltaRaw)
	if err != nil || delta.Sign() == 0 || !delta.FitsNumeric(38, 18) {
		return fmt.Errorf("invalid wallet balance event delta %q", deltaRaw)
	}
	if err := ensureWorkspaceDailySettlementHistory(tx, occurredAt); err != nil {
		return err
	}
	var wallet struct {
		BalanceUSD string `gorm:"column:balance_usd"`
	}
	if err := tx.Model(&Wallet{}).Select("balance_usd").Where("workspace_id = ?", workspaceID).Take(&wallet).Error; err != nil {
		return err
	}
	event := &WalletBalanceEvent{
		ID: idcodec.New(), WorkspaceID: workspaceID, Kind: kind,
		DeltaUSD: delta.String(), BalanceAfterUSD: wallet.BalanceUSD,
		OccurredAt: occurredAt.UTC(), CreatedAt: occurredAt.UTC(),
	}
	if ref := strings.TrimSpace(sourceRef); ref != "" {
		event.SourceRef = &ref
	}
	return tx.Create(event).Error
}
