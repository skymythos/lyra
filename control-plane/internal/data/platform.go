package data

import (
	"context"
	"errors"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"gorm.io/gorm"
)

type userIdentityRepo struct{ data *Data }

func NewUserIdentityRepo(data *Data) biz.UserIdentityRepo { return &userIdentityRepo{data: data} }

func (r *userIdentityRepo) ResolveUserIdentity(ctx context.Context, userID int64) (*biz.UserIdentity, error) {
	var row User
	err := r.data.primaryDB().WithContext(ctx).
		Select("id", "status", "role", "access_status", "removed_at").
		Where("id = ?", userID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if row.Status != "active" || row.AccessStatus != biz.AccessActive || row.RemovedAt != nil {
		return nil, nil
	}
	return &biz.UserIdentity{UserID: row.ID, Role: row.Role}, nil
}
