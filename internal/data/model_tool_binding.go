package data

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/gorm/clause"
)

type modelToolBindingRepo struct{ data *Data }

func NewModelToolBindingRepo(data *Data) biz.ModelToolBindingRepo {
	return &modelToolBindingRepo{data: data}
}

func (r *modelToolBindingRepo) List(ctx context.Context) ([]biz.ModelToolBinding, error) {
	var rows []ModelToolBinding
	if err := r.data.primaryDB().WithContext(ctx).Order("model_slug, tool_type").Find(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]biz.ModelToolBinding, 0, len(rows))
	for _, row := range rows {
		items = append(items, biz.ModelToolBinding{
			ModelSlug: row.ModelSlug,
			ToolType:  row.ToolType,
			CreatedAt: row.CreatedAt,
			UpdatedAt: row.UpdatedAt,
		})
	}
	return items, nil
}

func (r *modelToolBindingRepo) IsEnabled(ctx context.Context, modelSlug, toolType string) (bool, error) {
	var count int64
	err := r.data.primaryDB().WithContext(ctx).Model(&ModelToolBinding{}).
		Where("model_slug = ? AND tool_type = ?", modelSlug, toolType).Count(&count).Error
	return count > 0, err
}

func (r *modelToolBindingRepo) SetEnabled(ctx context.Context, modelSlug, toolType string, enabled bool) error {
	if !enabled {
		return r.data.primaryDB().WithContext(ctx).
			Where("model_slug = ? AND tool_type = ?", modelSlug, toolType).
			Delete(&ModelToolBinding{}).Error
	}
	now := time.Now().UTC()
	row := ModelToolBinding{ModelSlug: modelSlug, ToolType: toolType, CreatedAt: now, UpdatedAt: now}
	return r.data.primaryDB().WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "model_slug"}, {Name: "tool_type"}},
		DoUpdates: clause.Assignments(map[string]any{"updated_at": now}),
	}).Create(&row).Error
}
