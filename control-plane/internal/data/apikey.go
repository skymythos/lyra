package data

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type apiKeyRepo struct {
	data              *Data
	cache             biz.APIKeyCacheWriter
	crypt             *configcrypt.Manager
	notificationCache biz.NotificationCache
	log               *log.Helper
}

func lockAdditionalKeyCapacity(tx *gorm.DB, workspaceID int64) error {
	var workspace Workspace
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
		Where("id = ?", workspaceID).Take(&workspace).Error; err != nil {
		return err
	}
	var count int64
	if err := tx.Model(&APIKey{}).
		Where("workspace_id = ? AND status = ? AND auto_created = ?", workspaceID, biz.APIKeyActive, false).
		Count(&count).Error; err != nil {
		return err
	}
	if count >= biz.MaxActiveAdditionalKeysPerWorkspace {
		return biz.ErrActiveAdditionalKeyLimit
	}
	return nil
}

// NewAPIKeyRepo builds the api-key repository.
func NewAPIKeyRepo(data *Data, cache biz.APIKeyCacheWriter, crypt *configcrypt.Manager, notificationCache biz.NotificationCache, logger log.Logger) biz.APIKeyRepo {
	return &apiKeyRepo{data: data, cache: cache, crypt: crypt, notificationCache: notificationCache, log: log.NewHelper(logger)}
}

const apiKeySafeColumns = `api_keys.id, api_keys.workspace_id, api_keys.member_id,
	api_keys.owner_user_id, api_keys.owner_kind, api_keys.name, api_keys.billing_type, api_keys.use,
	api_keys.secret_prefix, api_keys.status, api_keys.auto_created,
	api_keys.day_limit_usd_cents, api_keys.d7_limit_usd_cents,
	api_keys.d30_limit_usd_cents, api_keys.limits_anchor, api_keys.last_used_at, api_keys.created_at`

func toBizAPIKey(m *APIKey) *biz.APIKey {
	k := &biz.APIKey{
		ID:               m.ID,
		WorkspaceID:      m.WorkspaceID,
		OwnerKind:        m.OwnerKind,
		OwnerName:        m.OwnerName,
		Name:             m.Name,
		BillingType:      m.BillingType,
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
	if m.MemberID != nil {
		k.MemberID = *m.MemberID
	}
	if m.OwnerUserID != nil {
		k.OwnerUserID = *m.OwnerUserID
	}
	if m.Use != nil {
		k.Use = *m.Use
	}
	return k
}

func (r *apiKeyRepo) List(ctx context.Context, workspaceID int64, memberID *int64, query, status, billingType string, offset, limit int) ([]*biz.APIKey, int64, error) {
	db := r.data.primaryDB().WithContext(ctx).Model(&APIKey{}).
		Joins("LEFT JOIN workspace_members AS owner_member ON owner_member.id = api_keys.member_id AND owner_member.workspace_id = api_keys.workspace_id").
		Where("api_keys.workspace_id = ? AND api_keys.status <> ?", workspaceID, "deleted")
	if memberID != nil {
		db = db.Where("api_keys.member_id = ?", *memberID)
	}
	if status != "" && status != "all" {
		db = db.Where("api_keys.status = ?", status)
	}
	if billingType != "" && billingType != "all" {
		db = db.Where("api_keys.billing_type = ?", billingType)
	}
	if q := strings.TrimSpace(query); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		db = db.Where(
			"LOWER(api_keys.name) LIKE ? OR LOWER(COALESCE(api_keys.use,'')) LIKE ? OR LOWER(api_keys.secret_prefix) LIKE ? OR LOWER(COALESCE(owner_member.name,'')) LIKE ? OR LOWER(COALESCE(owner_member.email,'')) LIKE ?",
			like, like, like, like, like,
		)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []APIKey
	if err := db.
		Select(apiKeySafeColumns + ", COALESCE(NULLIF(owner_member.name, ''), owner_member.email, '') AS owner_name").
		Order("api_keys.created_at DESC").Offset(offset).Limit(limit).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]*biz.APIKey, 0, len(rows))
	for i := range rows {
		out = append(out, toBizAPIKey(&rows[i]))
	}
	return out, total, nil
}

func (r *apiKeyRepo) Get(ctx context.Context, workspaceID, keyID int64) (*biz.APIKey, error) {
	var m APIKey
	err := r.data.primaryDB().WithContext(ctx).
		Model(&APIKey{}).
		Joins("LEFT JOIN workspace_members AS owner_member ON owner_member.id = api_keys.member_id AND owner_member.workspace_id = api_keys.workspace_id").
		Select(apiKeySafeColumns+", COALESCE(NULLIF(owner_member.name, ''), owner_member.email, '') AS owner_name").
		Where("api_keys.id = ? AND api_keys.workspace_id = ? AND api_keys.status <> ?", keyID, workspaceID, "deleted").
		First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizAPIKey(&m), nil
}

func (r *apiKeyRepo) GetSecretMaterial(ctx context.Context, workspaceID, keyID int64) (*biz.APIKeySecretMaterial, error) {
	var row struct {
		OwnerUserID     int64
		SecretEncrypted string
	}
	err := r.data.primaryDB().WithContext(ctx).Model(&APIKey{}).
		Select("owner_user_id, secret_encrypted").
		Where("id = ? AND workspace_id = ? AND status = ?", keyID, workspaceID, biz.APIKeyActive).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &biz.APIKeySecretMaterial{
		OwnerUserID: row.OwnerUserID, SecretEncrypted: row.SecretEncrypted,
	}, nil
}

// GetBySecretHash resolves an API key by its sha256 secret hash. Falls back to
// the api_key_secret_history table (60s grace window on rotate).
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

func (r *apiKeyRepo) CountActiveAdditional(ctx context.Context, workspaceID int64) (int64, error) {
	var n int64
	err := r.data.primaryDB().WithContext(ctx).Model(&APIKey{}).
		Where("workspace_id = ? AND status = ? AND auto_created = ?", workspaceID, "active", false).
		Count(&n).Error
	return n, err
}

func (r *apiKeyRepo) LookupMemberDefault(ctx context.Context, workspaceID, memberID int64) (*biz.APIKey, error) {
	var m APIKey
	err := r.data.primaryDB().WithContext(ctx).
		Select(apiKeySafeColumns).
		Where("workspace_id = ? AND member_id = ? AND name = ? AND auto_created = ? AND status <> ?",
			workspaceID, memberID, "default", true, biz.APIKeyDeleted).
		First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizAPIKey(&m), nil
}

func (r *apiKeyRepo) ActiveNameExists(ctx context.Context, workspaceID, memberID int64, name string) (bool, error) {
	var n int64
	err := r.data.primaryDB().WithContext(ctx).Model(&APIKey{}).
		Where("workspace_id = ? AND member_id = ? AND name = ? AND status <> ?", workspaceID, memberID, name, "deleted").Count(&n).Error
	return n > 0, err
}

func (r *apiKeyRepo) Create(ctx context.Context, k *biz.APIKey, secretHash, secretEncrypted string, change *biz.APIKeyChange) error {
	now := time.Now()
	m := &APIKey{
		ID:               k.ID,
		WorkspaceID:      k.WorkspaceID,
		OwnerKind:        k.OwnerKind,
		Name:             k.Name,
		BillingType:      k.BillingType,
		SecretHash:       secretHash,
		SecretPrefix:     k.SecretPrefix,
		SecretEncrypted:  secretEncrypted,
		DayLimitUsdCents: k.DayLimitUsdCents,
		D7LimitUsdCents:  k.D7LimitUsdCents,
		D30LimitUsdCents: k.D30LimitUsdCents,
		LimitsAnchor:     k.LimitsAnchor,
		Status:           "active",
		AutoCreated:      k.AutoCreated,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if k.MemberID != 0 {
		m.MemberID = &k.MemberID
	}
	if k.OwnerUserID != 0 {
		m.OwnerUserID = &k.OwnerUserID
	}
	if k.Use != "" {
		m.Use = &k.Use
	}
	var recipientUserID int64
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if !k.AutoCreated {
			if err := lockAdditionalKeyCapacity(tx, k.WorkspaceID); err != nil {
				return err
			}
		}
		if k.OwnerKind == "member" {
			var member WorkspaceMember
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Select("id").
				Where("id = ? AND workspace_id = ? AND user_id = ? AND status = ? AND removed_at IS NULL", k.MemberID, k.WorkspaceID, k.OwnerUserID, biz.MemberActive).
				Take(&member).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return biz.ErrMemberInactiveDuringKeyCreate
				}
				return err
			}
		}
		if err := tx.Create(m).Error; err != nil {
			var conflict *pgconn.PgError
			if errors.As(err, &conflict) && conflict.Code == "23505" && conflict.ConstraintName == "uk_apikey_ws_member_active" {
				return apierr.New(apierr.Conflict, "this member already has an API key").WithDetails(map[string]any{"reason": "member_api_key_exists"})
			}
			return err
		}
		var err error
		recipientUserID, err = r.appendAPIKeyChange(tx, m, change)
		return err
	})
	if err != nil {
		return err
	}
	r.cache.OnAPIKeyChange(ctx, k.ID)
	r.invalidateNotificationCache(ctx, recipientUserID)
	return nil
}

func (r *apiKeyRepo) UpdateLimits(ctx context.Context, workspaceID, keyID int64, limits biz.APIKeyLimits, change *biz.APIKeyChange) (*biz.APIKey, error) {
	var current APIKey
	var recipientUserID int64
	changed := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND workspace_id = ?", keyID, workspaceID).First(&current).Error; err != nil {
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
		if err := tx.Model(&APIKey{}).Where("id = ? AND workspace_id = ?", keyID, workspaceID).Updates(upd).Error; err != nil {
			return err
		}
		var err error
		recipientUserID, err = r.appendAPIKeyChange(tx, &current, change)
		return err
	})
	if err != nil {
		return nil, err
	}
	if changed {
		r.cache.OnAPIKeyChange(ctx, keyID)
		r.invalidateNotificationCache(ctx, recipientUserID)
	}
	return r.Get(ctx, workspaceID, keyID)
}

func (r *apiKeyRepo) SetStatus(ctx context.Context, workspaceID, keyID int64, status string, change *biz.APIKeyChange) (*biz.APIKey, error) {
	var recipientUserID int64
	changed := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if status == biz.APIKeyActive {
			var workspace Workspace
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
				Where("id = ?", workspaceID).Take(&workspace).Error; err != nil {
				return err
			}
		}
		var key APIKey
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND workspace_id = ?", keyID, workspaceID).First(&key).Error; err != nil {
			return err
		}
		if key.Status == status {
			return nil
		}
		if status == biz.APIKeyActive {
			if key.Status != biz.APIKeyActive && !key.AutoCreated {
				var count int64
				if err := tx.Model(&APIKey{}).
					Where("workspace_id = ? AND status = ? AND auto_created = ?", workspaceID, biz.APIKeyActive, false).
					Count(&count).Error; err != nil {
					return err
				}
				if count >= biz.MaxActiveAdditionalKeysPerWorkspace {
					return biz.ErrActiveAdditionalKeyLimit
				}
			}
			if key.MemberID != nil {
				var member WorkspaceMember
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").
					Where("id = ? AND workspace_id = ? AND status = ? AND removed_at IS NULL", key.MemberID, key.WorkspaceID, biz.MemberActive).
					Take(&member).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return biz.ErrMemberInactiveDuringKeyCreate
					}
					return err
				}
			}
		}
		if err := tx.Model(&APIKey{}).Where("id = ? AND workspace_id = ?", keyID, workspaceID).
			Updates(map[string]any{"status": status, "updated_at": time.Now()}).Error; err != nil {
			return err
		}
		changed = true
		key.Status = status
		var err error
		recipientUserID, err = r.appendAPIKeyChange(tx, &key, change)
		return err
	})
	if err != nil {
		return nil, err
	}
	if changed {
		r.cache.OnAPIKeyChange(ctx, keyID)
		r.invalidateNotificationCache(ctx, recipientUserID)
	}
	return r.Get(ctx, workspaceID, keyID)
}

func (r *apiKeyRepo) Rotate(ctx context.Context, workspaceID, keyID int64, newHash, newPrefix, newEncrypted, _ string, graceUntil time.Time, change *biz.APIKeyChange) (*biz.APIKey, error) {
	now := time.Now()
	var recipientUserID int64
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current APIKey
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND workspace_id = ?", keyID, workspaceID).First(&current).Error; err != nil {
			return err
		}
		// Preserve the old secret for a grace window so in-flight clients keep
		// working while they roll over to the new secret.
		hist := &APIKeySecretHistory{
			ID:         idcodec.New(),
			APIKeyID:   keyID,
			SecretHash: current.SecretHash,
			ValidUntil: graceUntil,
			CreatedAt:  now,
		}
		if err := tx.Create(hist).Error; err != nil {
			return err
		}
		if err := tx.Model(&APIKey{}).Where("id = ? AND workspace_id = ?", keyID, workspaceID).Updates(map[string]any{
			"secret_hash":      newHash,
			"secret_prefix":    newPrefix,
			"secret_encrypted": newEncrypted,
			"rotated_at":       now,
			"updated_at":       now,
		}).Error; err != nil {
			return err
		}
		current.SecretPrefix = newPrefix
		var err error
		recipientUserID, err = r.appendAPIKeyChange(tx, &current, change)
		return err
	})
	if err != nil {
		return nil, err
	}
	r.cache.OnAPIKeyChange(ctx, keyID)
	r.invalidateNotificationCache(ctx, recipientUserID)
	return r.Get(ctx, workspaceID, keyID)
}

func (r *apiKeyRepo) SoftDelete(ctx context.Context, workspaceID, keyID int64, nameReusableAt time.Time, change *biz.APIKeyChange) error {
	now := time.Now()
	// Read the current secret_hash before we flip status; the cache writer
	// needs it to clear the by_hash pointer.
	var current APIKey
	var recipientUserID int64
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND workspace_id = ?", keyID, workspaceID).First(&current).Error; err != nil {
			return err
		}
		if current.Status == biz.APIKeyDeleted {
			return nil
		}
		if err := tx.Model(&APIKey{}).Where("id = ? AND workspace_id = ?", keyID, workspaceID).Updates(map[string]any{
			"status":           "deleted",
			"deleted_at":       now,
			"name_reusable_at": nameReusableAt,
			"updated_at":       now,
		}).Error; err != nil {
			return err
		}
		current.Status = biz.APIKeyDeleted
		var err error
		recipientUserID, err = r.appendAPIKeyChange(tx, &current, change)
		return err
	})
	if err != nil {
		return err
	}
	hashes := []string{}
	if current.SecretHash != "" {
		hashes = append(hashes, current.SecretHash)
	}
	r.cache.DeleteByHashes(ctx, keyID, hashes)
	r.invalidateNotificationCache(ctx, recipientUserID)
	return nil
}

func addChangedAPIKeyLimit(updates map[string]any, column string, current, next *int64) {
	if (current == nil) != (next == nil) || (current != nil && next != nil && *current != *next) {
		updates[column] = next
	}
}

func (r *apiKeyRepo) invalidateNotificationCache(ctx context.Context, userID int64) {
	if userID != 0 && r.notificationCache != nil {
		r.notificationCache.Invalidate(ctx, userID)
	}
}

func (r *apiKeyRepo) OwnerMemberID(ctx context.Context, workspaceID int64) (int64, error) {
	var m WorkspaceMember
	err := r.data.primaryDB().WithContext(ctx).
		Where("workspace_id = ? AND role = ? AND status = ?", workspaceID, "owner", "active").
		First(&m).Error
	if err != nil {
		return 0, err
	}
	return m.ID, nil
}

func (r *apiKeyRepo) getByID(ctx context.Context, keyID int64) (*biz.APIKey, error) {
	var m APIKey
	if err := r.data.primaryDB().WithContext(ctx).Where("id = ?", keyID).First(&m).Error; err != nil {
		return nil, err
	}
	return toBizAPIKey(&m), nil
}

// LookupByID exposes the internal getByID under a stable public name so the
// service layer can pull apikey context (workspace_id / member_id / owner
// user id / billing_type) inside the usage/report handler. Missing rows are
// returned as (nil, nil).
func (r *apiKeyRepo) LookupByID(ctx context.Context, keyID int64) (*biz.APIKey, error) {
	var row struct {
		APIKey
		WorkspaceType string `gorm:"column:workspace_type"`
	}
	err := r.data.primaryDB().WithContext(ctx).
		Table("api_keys AS ak").
		Select("ak.*, ws.type AS workspace_type").
		Joins("JOIN workspaces AS ws ON ws.id = ak.workspace_id").
		Where("ak.id = ?", keyID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	key := toBizAPIKey(&row.APIKey)
	key.WorkspaceType = row.WorkspaceType
	return key, nil
}
