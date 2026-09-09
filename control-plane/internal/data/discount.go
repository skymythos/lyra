package data

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"gorm.io/gorm/clause"
)

type discountRepo struct {
	data *Data
	log  *log.Helper
}

// NewDiscountRepo builds the per-workspace discount repository.
func NewDiscountRepo(data *Data, logger log.Logger) biz.DiscountRepo {
	return &discountRepo{data: data, log: log.NewHelper(logger)}
}

func toBizDiscount(m *WorkspaceModelDiscount) biz.DiscountRule {
	return biz.DiscountRule{
		WorkspaceID:        m.WorkspaceID,
		TargetType:         m.TargetType,
		TargetKey:          m.TargetKey,
		DiscountOffPercent: m.DiscountOffPercent,
	}
}

// RulesForWorkspace returns the union of the workspace's own rules and the
// platform-wide default rules (workspace_id = 0) so ResolveDiscount can pick
// with workspace-over-global preference. For workspaceID = 0 this collapses
// to just the global rules. Ordering (workspace rows first, then global) is
// not relied on by ResolveDiscount, but makes debug prints stable.
func (r *discountRepo) RulesForWorkspace(ctx context.Context, workspaceID int64) ([]biz.DiscountRule, error) {
	ids := []int64{biz.GlobalDiscountWorkspaceID}
	if workspaceID != biz.GlobalDiscountWorkspaceID {
		ids = append([]int64{workspaceID}, ids...)
	}
	var rows []WorkspaceModelDiscount
	if err := r.data.primaryDB().WithContext(ctx).
		Where("workspace_id IN ?", ids).
		Order("workspace_id DESC, target_type, target_key").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]biz.DiscountRule, 0, len(rows))
	for i := range rows {
		out = append(out, toBizDiscount(&rows[i]))
	}
	return out, nil
}

// List returns exact-match rules for one workspace_id. This is the admin
// read path — the admin UI must show workspace rules and platform defaults
// separately, so we do NOT union here.
func (r *discountRepo) List(ctx context.Context, workspaceID int64) ([]biz.DiscountRule, error) {
	var rows []WorkspaceModelDiscount
	if err := r.data.primaryDB().WithContext(ctx).
		Where("workspace_id = ?", workspaceID).
		Order("target_type, target_key").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]biz.DiscountRule, 0, len(rows))
	for i := range rows {
		out = append(out, toBizDiscount(&rows[i]))
	}
	return out, nil
}

func (r *discountRepo) Upsert(ctx context.Context, rule biz.DiscountRule) error {
	now := time.Now()
	m := &WorkspaceModelDiscount{
		ID:                 idcodec.New(),
		WorkspaceID:        rule.WorkspaceID,
		TargetType:         rule.TargetType,
		TargetKey:          rule.TargetKey,
		DiscountOffPercent: rule.DiscountOffPercent,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	return r.data.primaryDB().WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "workspace_id"}, {Name: "target_type"}, {Name: "target_key"}},
		DoUpdates: clause.Assignments(map[string]any{"discount_off_percent": rule.DiscountOffPercent, "updated_at": now}),
	}).Create(m).Error
}

func (r *discountRepo) Delete(ctx context.Context, workspaceID int64, targetType, targetKey string) error {
	return r.data.primaryDB().WithContext(ctx).
		Where("workspace_id = ? AND target_type = ? AND target_key = ?", workspaceID, targetType, targetKey).
		Delete(&WorkspaceModelDiscount{}).Error
}
