package data

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type modelAccessRepo struct {
	data *Data
	log  *log.Helper
}

func NewModelAccessRepo(data *Data, logger log.Logger) biz.ModelAccessRepo {
	return &modelAccessRepo{data: data, log: log.NewHelper(logger)}
}

func decodeStringArray(raw []byte) []string {
	var values []string
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &values)
	}
	if values == nil {
		return []string{}
	}
	return values
}

func toBizVirtualModel(row *VirtualModel) *biz.VirtualModel {
	if row == nil {
		return nil
	}
	return &biz.VirtualModel{
		DefaultVisibility: row.DefaultVisibility,
		Model: &biz.CatalogModel{
			Slug: row.Slug, Family: row.Family, Name: row.Name, Description: row.Description,
			Status: row.Status, APIProtocols: decodeStringArray(row.APIProtocols),
			Capabilities: decodeStringArray(row.Capabilities), ModalityInput: decodeStringArray(row.ModalityInput),
			ModalityOutput: decodeStringArray(row.ModalityOutput), ContextWindow: row.ContextWindow,
			MaxOutputTokens: row.MaxOutputTokens, BillingUnit: row.BillingUnit, PublishTimestamp: row.PublishTimestamp,
		},
	}
}

func toBizModelEntitlement(row *ModelEntitlement) biz.ModelEntitlement {
	return biz.ModelEntitlement{
		ID: row.ID, ModelSlug: row.ModelSlug, Effect: row.Effect,
		Source: row.Source, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func (r *modelAccessRepo) ListVirtualModels(ctx context.Context) ([]*biz.VirtualModel, error) {
	var rows []VirtualModel
	if err := r.data.primaryDB().WithContext(ctx).Order("publish_timestamp DESC, slug").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]*biz.VirtualModel, 0, len(rows))
	for i := range rows {
		out = append(out, toBizVirtualModel(&rows[i]))
	}
	return out, nil
}

func (r *modelAccessRepo) GetVirtualModel(ctx context.Context, slug string) (*biz.VirtualModel, error) {
	var row VirtualModel
	result := r.data.primaryDB().WithContext(ctx).Where("slug = ?", slug).First(&row)
	if result.Error != nil {
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, result.Error
	}
	return toBizVirtualModel(&row), nil
}

func (r *modelAccessRepo) ListEntitlements(ctx context.Context) ([]biz.ModelEntitlement, error) {
	var rows []ModelEntitlement
	if err := r.data.primaryDB().WithContext(ctx).
		Order("model_slug, source").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]biz.ModelEntitlement, 0, len(rows))
	for i := range rows {
		out = append(out, toBizModelEntitlement(&rows[i]))
	}
	return out, nil
}

func (r *modelAccessRepo) UpsertEntitlement(ctx context.Context, item biz.ModelEntitlement) (*biz.ModelEntitlement, error) {
	now := time.Now().UTC()
	row := &ModelEntitlement{
		ID: idcodec.New(), ModelSlug: item.ModelSlug,
		Effect: item.Effect, Source: item.Source, CreatedAt: now, UpdatedAt: now,
	}
	var stored ModelEntitlement
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "model_slug"}, {Name: "source"}},
			DoUpdates: clause.Assignments(map[string]any{"effect": item.Effect, "updated_at": now}),
		}).Create(row).Error; err != nil {
			return err
		}
		if err := tx.Where("model_slug = ? AND source = ?", item.ModelSlug, item.Source).
			First(&stored).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := toBizModelEntitlement(&stored)
	return &out, nil
}

func (r *modelAccessRepo) DeleteEntitlement(ctx context.Context, modelSlug, source string) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("model_slug = ? AND source = ?", modelSlug, source).
			Delete(&ModelEntitlement{}).Error; err != nil {
			return err
		}
		return nil
	})
}
