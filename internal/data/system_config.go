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

type systemConfigRepo struct {
	data *Data
	log  *log.Helper
}

// NewSystemConfigRepo builds the persistence port for system_configs.
func NewSystemConfigRepo(data *Data, logger log.Logger) biz.SystemConfigRepo {
	return &systemConfigRepo{data: data, log: log.NewHelper(logger)}
}

func toBizSystemConfig(m *SystemConfig) biz.SystemConfig {
	return biz.SystemConfig{
		Key:       m.ConfigKey,
		Value:     json.RawMessage(m.Value),
		UpdatedAt: m.UpdatedAt,
		Version:   m.Version,
	}
}

func (r *systemConfigRepo) Get(ctx context.Context, key string) (*biz.SystemConfig, error) {
	var m SystemConfig
	err := r.data.primaryDB().WithContext(ctx).Where("config_key = ?", key).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := toBizSystemConfig(&m)
	return &out, nil
}

func (r *systemConfigRepo) List(ctx context.Context) ([]biz.SystemConfig, error) {
	var rows []SystemConfig
	if err := r.data.primaryDB().WithContext(ctx).Order("config_key").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]biz.SystemConfig, 0, len(rows))
	for i := range rows {
		out = append(out, toBizSystemConfig(&rows[i]))
	}
	return out, nil
}

func (r *systemConfigRepo) Upsert(ctx context.Context, key string, value json.RawMessage, updatedBy *int64) error {
	now := time.Now()
	m := &SystemConfig{
		ConfigKey: key,
		Value:     []byte(value),
		UpdatedBy: updatedBy,
		UpdatedAt: now,
		Version:   1,
	}
	return r.data.primaryDB().WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "config_key"}},
		DoUpdates: clause.Assignments(map[string]any{
			"value":      []byte(value),
			"updated_by": updatedBy,
			"updated_at": now,
			"version":    gorm.Expr("system_configs.version + 1"),
		}),
	}).Create(m).Error
}
