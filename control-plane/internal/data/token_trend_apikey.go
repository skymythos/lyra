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
		ID     int64
		UserID int64
		Name   string
		Status string
	}
	err := r.data.primaryDB().WithContext(ctx).
		Table("api_keys").
		Select("id, user_id, name, status").
		Where("id = ?", apiKeyID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &biz.TokenTrendAPIKey{
		ID: row.ID, UserID: row.UserID, Name: row.Name, Status: row.Status,
	}, nil
}

func (r *tokenTrendAPIKeyRepo) ListTokenTrendAPIKeyIDs(ctx context.Context, userID int64) ([]int64, error) {
	var ids []int64
	err := r.data.primaryDB().WithContext(ctx).
		Table("api_keys").
		Where("user_id = ?", userID).
		Order("id ASC").
		Pluck("id", &ids).Error
	return ids, err
}
