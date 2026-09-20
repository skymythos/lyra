package data

import (
	"context"
	"fmt"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
	"gorm.io/gorm"
)

// fixedBudgetSpendReader exposes the active fixed-period API-key budget buckets.
type fixedBudgetSpendReader struct {
	db  *gorm.DB
	now func() time.Time
}

func (r *fixedBudgetSpendReader) Spend(ctx context.Context, keyIDs []int64) (map[int64]biz.APIKeySpend, error) {
	out := make(map[int64]biz.APIKeySpend, len(keyIDs))
	if len(keyIDs) == 0 {
		return out, nil
	}
	if r == nil || r.db == nil {
		return nil, fmt.Errorf("fixed API key spend reader is not configured")
	}
	now := time.Now().UTC()
	if r.now != nil {
		now = r.now().UTC()
	}
	for _, id := range keyIDs {
		out[id] = biz.APIKeySpend{}
	}
	var rows []struct {
		ScopeID        int64
		PeriodDays     int
		SpentAmount    string
		ReservedAmount string
	}
	if err := r.db.WithContext(ctx).Table("spend_budget_buckets").
		Select("scope_id, period_days, spent_amount, reserved_amount").
		Where("scope_type = ? AND scope_id IN ? AND period_start <= ? AND ? < period_end AND period_days IN ?", "apikey", keyIDs, now, now, []int{1, 7, 30}).
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("read fixed API key spend buckets: %w", err)
	}
	for _, row := range rows {
		spent, err := money.ParseDecimal(row.SpentAmount)
		if err != nil || spent.Sign() < 0 {
			return nil, fmt.Errorf("invalid API key %d fixed spend amount %q", row.ScopeID, row.SpentAmount)
		}
		reserved, err := money.ParseDecimal(row.ReservedAmount)
		if err != nil || reserved.Sign() < 0 {
			return nil, fmt.Errorf("invalid API key %d fixed reserved amount %q", row.ScopeID, row.ReservedAmount)
		}
		value := spent.String()
		reservedValue := reserved.String()
		current := out[row.ScopeID]
		switch row.PeriodDays {
		case 1:
			current.DayUSD = value
			current.DayReservedUSD = reservedValue
		case 7:
			current.D7USD = value
			current.D7ReservedUSD = reservedValue
		case 30:
			current.D30USD = value
			current.D30ReservedUSD = reservedValue
		}
		out[row.ScopeID] = current
	}
	return out, nil
}
