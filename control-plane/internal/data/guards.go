package data

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type guardsRepo struct {
	data  *Data
	cache *APIKeyCacheWriter
	log   *log.Helper
}

// NewGuardsRepo builds the usage-guards repository.
func NewGuardsRepo(data *Data, cache *APIKeyCacheWriter, logger log.Logger) biz.GuardsRepo {
	return &guardsRepo{data: data, cache: cache, log: log.NewHelper(logger)}
}

func toBizGuards(m *UsageGuards) *biz.UsageGuards {
	g := &biz.UsageGuards{
		MonthlyBudgetUsdCents:    m.MonthlyBudgetUsdCents,
		PremiumModelGuardEnabled: m.PremiumModelGuardEnabled,
		BillingWindow:            biz.PlatformCalendarMonth,
	}
	if len(m.PremiumModels) > 0 {
		_ = json.Unmarshal(m.PremiumModels, &g.PremiumModels)
	}
	return g
}

func (r *guardsRepo) Get(ctx context.Context) (*biz.UsageGuards, error) {
	var m UsageGuards
	err := r.data.primaryDB().WithContext(ctx).
		Where("id = 1").First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizGuards(&m), nil
}

func (r *guardsRepo) CurrentMonthSpendUsdCents(ctx context.Context) (int64, error) {
	var cents int64
	err := r.data.analyticsDB().WithContext(ctx).Raw(`
		SELECT LEAST(ROUND(COALESCE(SUM(usage.cost_usd), 0) * 100), 9223372036854775807)::bigint
		  FROM usage_records AS usage
		 CROSS JOIN platform_settings AS settings
		 WHERE settings.id = 1
		   AND usage.ts >= (date_trunc('month', timezone(settings.timezone, CURRENT_TIMESTAMP)) AT TIME ZONE settings.timezone)
		   AND usage.ts < ((date_trunc('month', timezone(settings.timezone, CURRENT_TIMESTAMP)) + INTERVAL '1 month') AT TIME ZONE settings.timezone)`).
		Scan(&cents).Error
	return cents, err
}

func (r *guardsRepo) Upsert(ctx context.Context, g *biz.UsageGuards) (*biz.UsageGuards, error) {
	now := time.Now()
	premiumJSON, _ := json.Marshal(g.PremiumModels)
	if len(premiumJSON) == 0 {
		premiumJSON = []byte("null")
	}
	m := &UsageGuards{
		ID:                       1,
		MonthlyBudgetUsdCents:    g.MonthlyBudgetUsdCents,
		PremiumModelGuardEnabled: g.PremiumModelGuardEnabled,
		PremiumModels:            premiumJSON,
		BillingWindow:            biz.PlatformCalendarMonth,
		UpdatedAt:                now,
	}
	err := r.data.primaryDB().WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"monthly_budget_usd_cents",
				"premium_model_guard_enabled",
				"premium_models",
				"billing_window",
				"updated_at",
			}),
		}).Create(m).Error
	if err != nil {
		return nil, err
	}
	if _, err := r.cache.HydrateAll(ctx); err != nil {
		return nil, err
	}
	return r.Get(ctx)
}
