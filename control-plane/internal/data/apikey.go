package data

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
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

func (r *apiKeyRepo) List(ctx context.Context, vis *biz.APIKeyVisibility, query, status, scopeType string, ownerUserID int64, offset, limit int) ([]*biz.APIKey, int64, error) {
	db := r.data.primaryDB().WithContext(ctx).Model(&APIKey{}).
		Joins(apiKeyOwnerJoins).
		Where("api_keys.status <> ?", "deleted")
	if clauseSQL, args, ok := apiKeyVisibilityClause(vis); ok {
		db = db.Where(clauseSQL, args...)
	}
	if status != "" && status != "all" {
		db = db.Where("api_keys.status = ?", status)
	}
	if scopeType == biz.APIKeyScopeUser || scopeType == biz.APIKeyScopeProject {
		db = db.Where("api_keys.scope_type = ?", scopeType)
	}
	if ownerUserID != 0 {
		// Member filter matches the member column: only that member's personal key.
		db = db.Where("api_keys.scope_type = ? AND api_keys.scope_id = ?",
			biz.APIKeyScopeUser, ownerUserID)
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
	if err := r.hydrateLastUsedFromUsage(ctx, out); err != nil {
		r.log.Warnw("msg", "apikey list last-used aggregation failed", "err", err)
	}
	return out, total, nil
}

// hydrateLastUsedFromUsage fills LastUsedAt from usage_records, because the
// api_keys.last_used_at column has no writer; idx_ur_key_ts serves the per-key
// MAX(ts) lookup for a single page of ids. Failures degrade to "never used".
func (r *apiKeyRepo) hydrateLastUsedFromUsage(ctx context.Context, keys []*biz.APIKey) error {
	if len(keys) == 0 {
		return nil
	}
	ids := make([]int64, len(keys))
	for i, k := range keys {
		ids[i] = k.ID
	}
	var rows []struct {
		APIKeyID int64     `gorm:"column:api_key_id"`
		LastUsed time.Time `gorm:"column:last_used"`
	}
	if err := r.data.analyticsDB().WithContext(ctx).
		Table("usage_records").
		Select("api_key_id, MAX(ts) AS last_used").
		Where("api_key_id IN ?", ids).
		Group("api_key_id").
		Scan(&rows).Error; err != nil {
		return err
	}
	lastBy := make(map[int64]time.Time, len(rows))
	for _, row := range rows {
		lastBy[row.APIKeyID] = row.LastUsed
	}
	for _, k := range keys {
		if t, ok := lastBy[k.ID]; ok {
			lastUsed := t
			k.LastUsedAt = &lastUsed
		}
	}
	return nil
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

// CreateForUser provisions one personal API key for an active member. Returns
// USER_KEY_EXISTS when a non-deleted key already exists for that member.
func (r *apiKeyRepo) CreateForUser(ctx context.Context, userID int64, name, use string, limits biz.APIKeyLimits) (*biz.APIKey, string, error) {
	var secret string
	var keyID int64
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var user User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", userID).Take(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apierr.New(apierr.ResourceNotFound, "active user not found")
			}
			return err
		}
		if user.Status != "active" || user.AccessStatus != biz.AccessActive || user.RemovedAt != nil {
			return apierr.New(apierr.ResourceNotFound, "active user not found")
		}
		var existing APIKey
		err := tx.Where("scope_type = ? AND scope_id = ? AND status <> ?",
			biz.APIKeyScopeUser, userID, biz.APIKeyDeleted).Take(&existing).Error
		if err == nil {
			return apierr.New(apierr.UserKeyExists, "member already has an API key")
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		raw, err := crypto.GenerateRandomToken(24)
		if err != nil {
			return err
		}
		secret = "sk-apg-" + raw
		encrypted, err := biz.EncryptAPIKeySecret(secret, biz.APIKeyScopeUser, userID)
		if err != nil {
			return err
		}
		defaults, err := loadDefaultSpendingLimits(tx)
		if err != nil {
			return err
		}
		day, d7, d30 := defaults.DayLimitUsdCents, defaults.D7LimitUsdCents, defaults.D30LimitUsdCents
		if limits.SetDay {
			day = limits.DayLimitUsdCents
		}
		if limits.SetD7 {
			d7 = limits.D7LimitUsdCents
		}
		if limits.SetD30 {
			d30 = limits.D30LimitUsdCents
		}
		now := time.Now().UTC()
		var usePtr *string
		if trimmed := strings.TrimSpace(use); trimmed != "" {
			usePtr = &trimmed
		}
		key := &APIKey{
			ID: idcodec.New(), ScopeType: biz.APIKeyScopeUser, ScopeID: userID, Name: name, Use: usePtr,
			SecretHash: crypto.HashAPIKey(secret), SecretPrefix: maskSecret(secret), SecretEncrypted: encrypted,
			Status: biz.APIKeyActive, AutoCreated: false,
			DayLimitUsdCents: day, D7LimitUsdCents: d7, D30LimitUsdCents: d30,
			LimitsAnchor: &now, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(key).Error; err != nil {
			if isDuplicateKeyError(err) {
				return apierr.New(apierr.UserKeyExists, "member already has an API key")
			}
			return err
		}
		keyID = key.ID
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if r.cache != nil {
		r.cache.OnAPIKeyChange(ctx, keyID)
	}
	key, err := r.Get(ctx, keyID)
	if err != nil {
		return nil, "", err
	}
	return key, secret, nil
}

// ReassignForUser soft-deletes the member's current personal key (if any) and
// provisions a replacement. Limits from the previous key are preserved when
// present; otherwise platform defaults apply.
func (r *apiKeyRepo) ReassignForUser(ctx context.Context, userID int64) (*biz.APIKey, string, error) {
	var secret string
	var keyID int64
	var retiredID int64
	var retiredHash string
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var user User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", userID).Take(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apierr.New(apierr.ResourceNotFound, "active user not found")
			}
			return err
		}
		if user.Status != "active" || user.AccessStatus != biz.AccessActive || user.RemovedAt != nil {
			return apierr.New(apierr.ResourceNotFound, "active user not found")
		}
		now := time.Now().UTC()
		var previous APIKey
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("scope_type = ? AND scope_id = ? AND status <> ?",
				biz.APIKeyScopeUser, userID, biz.APIKeyDeleted).Take(&previous).Error
		limits := biz.APIKeyDefaultLimits{}
		name := "default"
		if err == nil {
			retiredID = previous.ID
			retiredHash = previous.SecretHash
			name = previous.Name
			limits.DayLimitUsdCents = previous.DayLimitUsdCents
			limits.D7LimitUsdCents = previous.D7LimitUsdCents
			limits.D30LimitUsdCents = previous.D30LimitUsdCents
			if err := tx.Model(&APIKey{}).Where("id = ?", previous.ID).Updates(map[string]any{
				"status": biz.APIKeyDeleted, "deleted_at": now, "updated_at": now,
			}).Error; err != nil {
				return err
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		} else {
			defaults, derr := loadDefaultSpendingLimits(tx)
			if derr != nil {
				return derr
			}
			limits = defaults
		}
		raw, err := crypto.GenerateRandomToken(24)
		if err != nil {
			return err
		}
		secret = "sk-apg-" + raw
		encrypted, err := biz.EncryptAPIKeySecret(secret, biz.APIKeyScopeUser, userID)
		if err != nil {
			return err
		}
		use := "user default"
		key := &APIKey{
			ID: idcodec.New(), ScopeType: biz.APIKeyScopeUser, ScopeID: userID, Name: name, Use: &use,
			SecretHash: crypto.HashAPIKey(secret), SecretPrefix: maskSecret(secret), SecretEncrypted: encrypted,
			Status: biz.APIKeyActive, AutoCreated: false,
			DayLimitUsdCents: limits.DayLimitUsdCents, D7LimitUsdCents: limits.D7LimitUsdCents,
			D30LimitUsdCents: limits.D30LimitUsdCents, LimitsAnchor: &now, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(key).Error; err != nil {
			if isDuplicateKeyError(err) {
				return apierr.New(apierr.UserKeyExists, "member already has an API key")
			}
			return err
		}
		keyID = key.ID
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if r.cache != nil {
		if retiredID != 0 && retiredHash != "" {
			r.cache.DeleteByHashes(ctx, retiredID, []string{retiredHash})
		}
		r.cache.OnAPIKeyChange(ctx, keyID)
	}
	key, err := r.Get(ctx, keyID)
	if err != nil {
		return nil, "", err
	}
	return key, secret, nil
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
