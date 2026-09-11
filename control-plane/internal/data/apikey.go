package data

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type apiKeyRepo struct {
	data  *Data
	cache biz.APIKeyCacheWriter
	crypt *configcrypt.Manager
	log   *log.Helper
}

func NewAPIKeyRepo(data *Data, cache biz.APIKeyCacheWriter, crypt *configcrypt.Manager, logger log.Logger) biz.APIKeyRepo {
	return &apiKeyRepo{data: data, cache: cache, crypt: crypt, log: log.NewHelper(logger)}
}

const apiKeySafeColumns = `api_keys.id, api_keys.user_id, api_keys.name, api_keys.use,
 api_keys.secret_prefix, api_keys.status, api_keys.auto_created,
 api_keys.day_limit_usd_cents, api_keys.d7_limit_usd_cents,
 api_keys.d30_limit_usd_cents, api_keys.limits_anchor, api_keys.last_used_at, api_keys.created_at`

func toBizAPIKey(m *APIKey) *biz.APIKey {
	k := &biz.APIKey{
		ID:               m.ID,
		OwnerName:        m.OwnerName,
		Name:             m.Name,
		SecretPrefix:     m.SecretPrefix,
		SecretEncrypted:  m.SecretEncrypted,
		Status:           m.Status,
		AutoCreated:      m.AutoCreated,
		DayLimitUsdCents: m.DayLimitUsdCents,
		D7LimitUsdCents:  m.D7LimitUsdCents,
		D30LimitUsdCents: m.D30LimitUsdCents,
		LimitsAnchor:     m.LimitsAnchor,
		LastUsedAt:       m.LastUsedAt,
		CreatedAt:        m.CreatedAt,
	}
	k.UserID = m.UserID
	if m.Use != nil {
		k.Use = *m.Use
	}
	return k
}
func (r *apiKeyRepo) List(ctx context.Context, userID *int64, query, status string, offset, limit int) ([]*biz.APIKey, int64, error) {
	db := r.data.primaryDB().WithContext(ctx).Model(&APIKey{}).
		Joins("JOIN users AS owner_user ON owner_user.id = api_keys.user_id").
		Where("api_keys.status <> ?", "deleted")
	if userID != nil {
		db = db.Where("api_keys.user_id = ?", *userID)
	}
	if status != "" && status != "all" {
		db = db.Where("api_keys.status = ?", status)
	}
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		db = db.Where(
			"LOWER(api_keys.name) LIKE ? OR LOWER(COALESCE(api_keys.use,'')) LIKE ? OR LOWER(api_keys.secret_prefix) LIKE ? OR LOWER(COALESCE(owner_user.name,'')) LIKE ? OR LOWER(COALESCE(owner_user.email,'')) LIKE ?",
			like, like, like, like, like,
		)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []APIKey
	if err := db.
		Select(apiKeySafeColumns + ", COALESCE(NULLIF(owner_user.name, ''), owner_user.email, '') AS owner_name").
		Order("api_keys.created_at DESC").Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]*biz.APIKey, 0, len(rows))
	for i := range rows {
		out = append(out, toBizAPIKey(&rows[i]))
	}
	return out, total, nil
}

func (r *apiKeyRepo) Get(ctx context.Context, keyID int64) (*biz.APIKey, error) {
	var m APIKey
	err := r.data.primaryDB().WithContext(ctx).
		Model(&APIKey{}).
		Joins("JOIN users AS owner_user ON owner_user.id = api_keys.user_id").
		Select(apiKeySafeColumns+", COALESCE(NULLIF(owner_user.name, ''), owner_user.email, '') AS owner_name").
		Where("api_keys.id = ? AND api_keys.status <> ?", keyID, "deleted").
		First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizAPIKey(&m), nil
}

func (r *apiKeyRepo) GetSecretMaterial(ctx context.Context, keyID int64) (*biz.APIKeySecretMaterial, error) {
	var row struct {
		UserID          int64
		SecretEncrypted string
	}
	err := r.data.primaryDB().WithContext(ctx).Model(&APIKey{}).
		Select("user_id, secret_encrypted").
		Where("id = ? AND status = ?", keyID, biz.APIKeyActive).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &biz.APIKeySecretMaterial{
		UserID: row.UserID, SecretEncrypted: row.SecretEncrypted,
	}, nil
}

func (r *apiKeyRepo) GetBySecretHash(ctx context.Context, secretHash string) (*biz.APIKey, error) {
	var m APIKey
	err := r.data.primaryDB().WithContext(ctx).
		Where("secret_hash = ? AND status <> ?", secretHash, "deleted").First(&m).Error
	if err == nil {
		return toBizAPIKey(&m), nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	// Try grace-window history.
	var hist APIKeySecretHistory
	hErr := r.data.primaryDB().WithContext(ctx).
		Where("secret_hash = ? AND valid_until > ?", secretHash, time.Now()).First(&hist).Error
	if errors.Is(hErr, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if hErr != nil {
		return nil, hErr
	}
	// Return the current key row for the history entry.
	return r.getByID(ctx, hist.APIKeyID)
}

func (r *apiKeyRepo) LookupUserDefault(ctx context.Context, userID int64) (*biz.APIKey, error) {
	var m APIKey
	err := r.data.primaryDB().WithContext(ctx).
		Select(apiKeySafeColumns).
		Where("user_id = ? AND status <> ?", userID, biz.APIKeyDeleted).
		First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizAPIKey(&m), nil
}

func (r *apiKeyRepo) UpdateLimits(ctx context.Context, keyID int64, limits biz.APIKeyLimits) (*biz.APIKey, error) {
	var current APIKey
	changed := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", keyID).First(&current).Error; err != nil {
			return err
		}
		upd := map[string]any{}
		if limits.SetDay {
			addChangedAPIKeyLimit(upd, "day_limit_usd_cents", current.DayLimitUsdCents, limits.DayLimitUsdCents)
		}
		if limits.SetD7 {
			addChangedAPIKeyLimit(upd, "d7_limit_usd_cents", current.D7LimitUsdCents, limits.D7LimitUsdCents)
		}
		if limits.SetD30 {
			addChangedAPIKeyLimit(upd, "d30_limit_usd_cents", current.D30LimitUsdCents, limits.D30LimitUsdCents)
		}
		if len(upd) == 0 {
			return nil
		}
		changed = true
		upd["updated_at"] = time.Now()
		if err := tx.Model(&APIKey{}).Where("id = ?", keyID).Updates(upd).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if changed {
		if r.cache != nil {
			r.cache.OnAPIKeyChange(ctx, keyID)
		}
	}
	return r.Get(ctx, keyID)
}

func (r *apiKeyRepo) SetStatus(ctx context.Context, keyID int64, status string) (*biz.APIKey, error) {
	changed := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var owner struct{ UserID int64 }
		if err := tx.Model(&APIKey{}).Select("user_id").Where("id = ? AND status <> ?", keyID, biz.APIKeyDeleted).Take(&owner).Error; err != nil {
			return err
		}
		var user User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", owner.UserID).Take(&user).Error; err != nil {
			return err
		}
		var key APIKey
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ? AND status <> ?", keyID, user.ID, biz.APIKeyDeleted).Take(&key).Error; err != nil {
			return err
		}
		if status == biz.APIKeyActive && (user.Status != "active" || user.AccessStatus != "active" || user.RemovedAt != nil) {
			return biz.ErrUserInactiveDuringKeyEnable
		}
		if key.Status == status {
			return nil
		}
		if err := tx.Model(&APIKey{}).Where("id = ?", keyID).Updates(map[string]any{"status": status, "updated_at": time.Now()}).Error; err != nil {
			return err
		}
		changed = true
		key.Status = status
		return nil
	})
	if err != nil {
		return nil, err
	}
	if changed {
		if r.cache != nil {
			r.cache.OnAPIKeyChange(ctx, keyID)
		}
	}
	return r.Get(ctx, keyID)
}
func addChangedAPIKeyLimit(updates map[string]any, column string, current, next *int64) {
	if (current == nil) != (next == nil) || (current != nil && next != nil && *current != *next) {
		updates[column] = next
	}
}

func (r *apiKeyRepo) getByID(ctx context.Context, keyID int64) (*biz.APIKey, error) {
	var m APIKey
	if err := r.data.primaryDB().WithContext(ctx).Where("id = ?", keyID).First(&m).Error; err != nil {
		return nil, err
	}
	return toBizAPIKey(&m), nil
}

func (r *apiKeyRepo) LookupByID(ctx context.Context, keyID int64) (*biz.APIKey, error) {
	var key APIKey
	err := r.data.primaryDB().WithContext(ctx).Where("id = ?", keyID).Take(&key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizAPIKey(&key), nil
}
