package data

import (
	"context"
	"errors"
	"fmt"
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

const apiKeySafeColumns = `api_keys.id, api_keys.scope_type, api_keys.scope_id, api_keys.name, api_keys.use,
 api_keys.secret_prefix, api_keys.status, api_keys.auto_created,
 api_keys.day_limit_usd_cents, api_keys.d7_limit_usd_cents,
 api_keys.d30_limit_usd_cents, api_keys.limits_anchor, api_keys.last_used_at, api_keys.created_at`

// apiKeyOwnerJoins resolves the polymorphic owner: users for 'user' keys and
// projects for 'project' keys. Exactly one side matches per row.
const apiKeyOwnerJoins = `LEFT JOIN users AS owner_user ON api_keys.scope_type = 'user' AND owner_user.id = api_keys.scope_id
 LEFT JOIN projects AS owner_project ON api_keys.scope_type = 'project' AND owner_project.id = api_keys.scope_id`

const apiKeyOwnerNameExpr = `COALESCE(NULLIF(owner_user.name, ''), owner_user.email, owner_project.name, '')`

func toBizAPIKey(m *APIKey) *biz.APIKey {
	k := &biz.APIKey{
		ID:               m.ID,
		ScopeType:        m.ScopeType,
		ScopeID:          m.ScopeID,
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
	if m.ScopeType == biz.APIKeyScopeUser {
		k.UserID = m.ScopeID
	}
	if m.Use != nil {
		k.Use = *m.Use
	}
	return k
}

func apiKeyVisibilityClause(vis *biz.APIKeyVisibility) (string, []any, bool) {
	if vis == nil {
		return "", nil, false
	}
	projectIDs := vis.NonEmptyProjectIDs()
	if len(projectIDs) == 0 {
		return "api_keys.scope_type = ? AND api_keys.scope_id = ?",
			[]any{biz.APIKeyScopeUser, vis.UserID}, true
	}
	return "(api_keys.scope_type = ? AND api_keys.scope_id = ?) OR (api_keys.scope_type = ? AND api_keys.scope_id IN (?))",
		[]any{biz.APIKeyScopeUser, vis.UserID, biz.APIKeyScopeProject, projectIDs}, true
}

func (r *apiKeyRepo) List(ctx context.Context, vis *biz.APIKeyVisibility, query, status string, offset, limit int) ([]*biz.APIKey, int64, error) {
	db := r.data.primaryDB().WithContext(ctx).Model(&APIKey{}).
		Joins(apiKeyOwnerJoins).
		Where("api_keys.status <> ?", "deleted")
	if clauseSQL, args, ok := apiKeyVisibilityClause(vis); ok {
		db = db.Where(clauseSQL, args...)
	}
	if status != "" && status != "all" {
		db = db.Where("api_keys.status = ?", status)
	}
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		db = db.Where(
			"LOWER(api_keys.name) LIKE ? OR LOWER(COALESCE(api_keys.use,'')) LIKE ? OR LOWER(api_keys.secret_prefix) LIKE ? OR LOWER(COALESCE(owner_user.name,'')) LIKE ? OR LOWER(COALESCE(owner_user.email,'')) LIKE ? OR LOWER(COALESCE(owner_project.name,'')) LIKE ?",
			like, like, like, like, like, like,
		)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []APIKey
	if err := db.
		Select(apiKeySafeColumns + ", " + apiKeyOwnerNameExpr + " AS owner_name").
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
		Joins(apiKeyOwnerJoins).
		Select(apiKeySafeColumns+", "+apiKeyOwnerNameExpr+" AS owner_name").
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
		ScopeType       string
		ScopeID         int64
		SecretEncrypted string
	}
	err := r.data.primaryDB().WithContext(ctx).Model(&APIKey{}).
		Select("scope_type, scope_id, secret_encrypted").
		Where("id = ? AND status = ?", keyID, biz.APIKeyActive).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &biz.APIKeySecretMaterial{
		ScopeType: row.ScopeType, ScopeID: row.ScopeID, SecretEncrypted: row.SecretEncrypted,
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
		Where("scope_type = ? AND scope_id = ? AND status <> ?", biz.APIKeyScopeUser, userID, biz.APIKeyDeleted).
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

// SetStatus flips an API key between active and disabled. Enabling requires
// the owning subject (user or project) to be active; ownership state is
// locked in the same transaction to avoid racing a concurrent suspension.
func (r *apiKeyRepo) SetStatus(ctx context.Context, keyID int64, status string) (*biz.APIKey, error) {
	changed := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var owner struct {
			ScopeType string
			ScopeID   int64
		}
		if err := tx.Model(&APIKey{}).Select("scope_type", "scope_id").
			Where("id = ? AND status <> ?", keyID, biz.APIKeyDeleted).Take(&owner).Error; err != nil {
			return err
		}
		switch owner.ScopeType {
		case biz.APIKeyScopeUser:
			var user User
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", owner.ScopeID).Take(&user).Error; err != nil {
				return err
			}
			if status == biz.APIKeyActive && (user.Status != "active" || user.AccessStatus != biz.AccessActive || user.RemovedAt != nil) {
				return biz.ErrOwnerInactiveDuringKeyEnable
			}
		case biz.APIKeyScopeProject:
			var project Project
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", owner.ScopeID).Take(&project).Error; err != nil {
				return err
			}
			if status == biz.APIKeyActive && project.Status != biz.ProjectActive {
				return biz.ErrOwnerInactiveDuringKeyEnable
			}
		default:
			return fmt.Errorf("unknown api key scope type %q", owner.ScopeType)
		}
		var key APIKey
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND status <> ?", keyID, biz.APIKeyDeleted).Take(&key).Error; err != nil {
			return err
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
