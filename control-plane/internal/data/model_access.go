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

func toBizWorkspaceModelEntitlement(row *WorkspaceModelEntitlement) biz.WorkspaceModelEntitlement {
	return biz.WorkspaceModelEntitlement{
		ID: row.ID, WorkspaceID: row.WorkspaceID, ModelSlug: row.ModelSlug, Effect: row.Effect,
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

func (r *modelAccessRepo) ListEntitlements(ctx context.Context, workspaceID int64) ([]biz.WorkspaceModelEntitlement, error) {
	var rows []WorkspaceModelEntitlement
	if err := r.data.primaryDB().WithContext(ctx).Where("workspace_id = ?", workspaceID).
		Order("model_slug, source").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]biz.WorkspaceModelEntitlement, 0, len(rows))
	for i := range rows {
		out = append(out, toBizWorkspaceModelEntitlement(&rows[i]))
	}
	return out, nil
}

func (r *modelAccessRepo) WorkspaceExists(ctx context.Context, workspaceID int64) (bool, error) {
	var count int64
	err := r.data.primaryDB().WithContext(ctx).Model(&Workspace{}).Where("id = ?", workspaceID).Count(&count).Error
	return count == 1, err
}

func (r *modelAccessRepo) UpsertEntitlement(ctx context.Context, item biz.WorkspaceModelEntitlement) (*biz.WorkspaceModelEntitlement, error) {
	now := time.Now().UTC()
	row := &WorkspaceModelEntitlement{
		ID: idcodec.New(), WorkspaceID: item.WorkspaceID, ModelSlug: item.ModelSlug,
		Effect: item.Effect, Source: item.Source, CreatedAt: now, UpdatedAt: now,
	}
	var stored WorkspaceModelEntitlement
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "workspace_id"}, {Name: "model_slug"}, {Name: "source"}},
			DoUpdates: clause.Assignments(map[string]any{"effect": item.Effect, "updated_at": now}),
		}).Create(row).Error; err != nil {
			return err
		}
		if err := tx.Where("workspace_id = ? AND model_slug = ? AND source = ?", item.WorkspaceID, item.ModelSlug, item.Source).
			First(&stored).Error; err != nil {
			return err
		}
		return enqueueModelEntitlementProjection(tx, item.WorkspaceID)
	})
	if err != nil {
		return nil, err
	}
	out := toBizWorkspaceModelEntitlement(&stored)
	return &out, nil
}

func (r *modelAccessRepo) DeleteEntitlement(ctx context.Context, workspaceID int64, modelSlug, source string) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("workspace_id = ? AND model_slug = ? AND source = ?", workspaceID, modelSlug, source).
			Delete(&WorkspaceModelEntitlement{}).Error; err != nil {
			return err
		}
		return enqueueModelEntitlementProjection(tx, workspaceID)
	})
}
