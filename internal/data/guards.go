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
		WorkspaceID:              m.WorkspaceID,
		MonthlyBudgetUsdCents:    m.MonthlyBudgetUsdCents,
		PremiumModelGuardEnabled: m.PremiumModelGuardEnabled,
		BillingWindow:            biz.WorkspaceCalendarMonth,
	}
	if len(m.PremiumModels) > 0 {
		_ = json.Unmarshal(m.PremiumModels, &g.PremiumModels)
	}
	return g
}

func (r *guardsRepo) Get(ctx context.Context, workspaceID int64) (*biz.UsageGuards, error) {
	var m UsageGuards
	err := r.data.primaryDB().WithContext(ctx).
		Where("workspace_id = ?", workspaceID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizGuards(&m), nil
}

func (r *guardsRepo) Upsert(ctx context.Context, g *biz.UsageGuards) (*biz.UsageGuards, error) {
	now := time.Now()
	premiumJSON, _ := json.Marshal(g.PremiumModels)
	if len(premiumJSON) == 0 {
		premiumJSON = []byte("null")
	}
	m := &UsageGuards{
		WorkspaceID:              g.WorkspaceID,
		MonthlyBudgetUsdCents:    g.MonthlyBudgetUsdCents,
		PremiumModelGuardEnabled: g.PremiumModelGuardEnabled,
		PremiumModels:            premiumJSON,
		BillingWindow:            biz.WorkspaceCalendarMonth,
		UpdatedAt:                now,
	}
	err := r.data.primaryDB().WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "workspace_id"}},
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
	// premium_model_guard change affects allowed_models on every key in the
	// workspace → batch refresh.
	r.cache.OnWorkspaceChange(ctx, g.WorkspaceID)
	return r.Get(ctx, g.WorkspaceID)
}
