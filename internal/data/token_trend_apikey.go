package data

import (
	"context"
	"errors"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/gorm"
)

type tokenTrendAPIKeyRepo struct{ data *Data }

func NewTokenTrendAPIKeyRepo(data *Data) biz.TokenTrendAPIKeyRepo {
	return &tokenTrendAPIKeyRepo{data: data}
}

func (r *tokenTrendAPIKeyRepo) GetTokenTrendAPIKey(ctx context.Context, workspaceID, apiKeyID int64) (*biz.TokenTrendAPIKey, error) {
	var row struct {
		ID          int64
		WorkspaceID int64
		MemberID    int64
		Name        string
		Status      string
	}
	err := r.data.primaryDB().WithContext(ctx).
		Table("api_keys").
		Select("id, workspace_id, member_id, name, status").
		Where("id = ? AND workspace_id = ?", apiKeyID, workspaceID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &biz.TokenTrendAPIKey{
		ID: row.ID, WorkspaceID: row.WorkspaceID, MemberID: row.MemberID,
		Name: row.Name, Status: row.Status,
	}, nil
}

func (r *tokenTrendAPIKeyRepo) ListTokenTrendAPIKeyIDs(ctx context.Context, workspaceID, memberID int64) ([]int64, error) {
	var ids []int64
	err := r.data.primaryDB().WithContext(ctx).
		Table("api_keys").
		Where("workspace_id = ? AND member_id = ?", workspaceID, memberID).
		Order("id ASC").
		Pluck("id", &ids).Error
	return ids, err
}
