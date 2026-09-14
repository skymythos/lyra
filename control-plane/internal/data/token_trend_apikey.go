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

func (r *tokenTrendAPIKeyRepo) GetTokenTrendAPIKey(ctx context.Context, apiKeyID int64) (*biz.TokenTrendAPIKey, error) {
	var row struct {
		ID        int64
		ScopeType string
		ScopeID   int64
		Name      string
		Status    string
	}
	err := r.data.primaryDB().WithContext(ctx).
		Table("api_keys").
		Select("id, scope_type, scope_id, name, status").
		Where("id = ?", apiKeyID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &biz.TokenTrendAPIKey{
		ID: row.ID, ScopeType: row.ScopeType, ScopeID: row.ScopeID, Name: row.Name, Status: row.Status,
	}, nil
}

// ListTokenTrendAPIKeyIDs returns every key the user can view: their personal
// keys plus the keys of the projects they belong to.
func (r *tokenTrendAPIKeyRepo) ListTokenTrendAPIKeyIDs(ctx context.Context, userID int64) ([]int64, error) {
	var ids []int64
	memberships := r.data.primaryDB().Table("project_members").Select("project_id").Where("user_id = ?", userID)
	err := r.data.primaryDB().WithContext(ctx).
		Table("api_keys").
		Where("(scope_type = ? AND scope_id = ?) OR (scope_type = ? AND scope_id IN (?))",
			biz.APIKeyScopeUser, userID, biz.APIKeyScopeProject, memberships).
		Order("id ASC").
		Pluck("id", &ids).Error
	return ids, err
}

func (r *tokenTrendAPIKeyRepo) IsProjectMember(ctx context.Context, projectID, userID int64) (bool, error) {
	var count int64
	err := r.data.primaryDB().WithContext(ctx).
		Table("project_members").
		Where("project_id = ? AND user_id = ?", projectID, userID).
		Count(&count).Error
	return count > 0, err
}
