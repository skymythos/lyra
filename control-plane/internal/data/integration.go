package data

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"gorm.io/gorm"
)

// PlatformIdentity binds a trusted installation identity to one native account.
// Email uniqueness prevents accidental takeover; it never establishes identity.
type PlatformIdentity struct {
	InstallationID string `gorm:"primaryKey"`
	ExternalID     string `gorm:"primaryKey"`
	Issuer         string
	Subject        string
	UserID         int64
	SuspendedKeyID *int64
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (PlatformIdentity) TableName() string { return "platform_identities" }

type IntegrationProject struct {
	InstallationID string `gorm:"primaryKey"`
	ProjectID      int64
	CreatedAt      time.Time
}

func (IntegrationProject) TableName() string { return "integration_projects" }

type integrationCacheWriter interface {
	HydrateBySecretHash(context.Context, string) (int64, bool, error)
}

type integrationRepo struct {
	data  *Data
	cache integrationCacheWriter
}

func NewIntegrationRepo(d *Data, cache *APIKeyCacheWriter) biz.IntegrationRepo {
	return &integrationRepo{data: d, cache: cache}
}

// EnsureMember commits identity/account state before strict Redis propagation.
// A propagation failure is retryable: repeating the same input repairs the same rows.
func (r *integrationRepo) EnsureMember(ctx context.Context, installation string, in biz.ManagedMemberInput) (*biz.ManagedMember, error) {
	var user User
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockPlatformProvisioning(tx); err != nil {
			return err
		}
		var binding PlatformIdentity
		err := tx.Where("installation_id = ? AND external_id = ?", installation, in.ExternalID).Take(&binding).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return r.createManaged(tx, installation, in, &user)
		}
		if err != nil {
			return err
		}
		if binding.Issuer != in.Issuer || binding.Subject != in.Subject {
			return apierr.New(apierr.PermissionDenied, "managed identity mismatch")
		}
		if err = lockAuthUserTx(tx, binding.UserID); err != nil {
			return err
		}
		if err = tx.Take(&user, binding.UserID).Error; err != nil {
			return err
		}
		if user.RemovedAt != nil || user.Status != "active" {
			return apierr.New(apierr.PermissionDenied, "removed account cannot be reprovisioned")
		}
		return updateManaged(tx, in, &user)
	})
	if isUniqueViolation(err) {
		return nil, apierr.New(apierr.ValidationFailed, "email or identity is already bound; automatic account linking is forbidden")
	}
	if err != nil {
		return nil, err
	}
	if err = r.propagateUser(ctx, user.ID); err != nil {
		return nil, err
	}
	return managedView(installation, in.ExternalID, in.Issuer, in.Subject, &user), nil
}

func (r *integrationRepo) createManaged(tx *gorm.DB, installation string, in biz.ManagedMemberInput, user *User) error {
	var count int64
	if err := tx.Model(&PlatformSettings{}).Count(&count).Error; err != nil {
		return err
	}
	now := time.Now().UTC()
	if count == 0 {
		var users int64
		if err := tx.Model(&User{}).Count(&users).Error; err != nil {
			return err
		}
		if users != 0 || in.Role != biz.RoleAdmin || in.AccessStatus != biz.AccessActive {
			return apierr.New(apierr.PermissionDenied, "trusted administrator must initialize an empty platform first")
		}
	}
	*user = User{ID: idcodec.New(), Email: in.Email, EmailNormalized: in.Email, PasswordHash: "", Name: in.Name, Status: "active", Role: in.Role, AccessStatus: in.AccessStatus, JoinedAt: now, LimitsAnchor: now, Locale: "en-US", Timezone: "UTC", IsProfileComplete: true, CreatedAt: now, UpdatedAt: now}
	if err := tx.Create(user).Error; err != nil {
		return err
	}
	if count == 0 {
		settings := PlatformSettings{ID: 1, CreatorUserID: user.ID, Label: "Mars", Timezone: "UTC", APIKeyDefaultLimits: []byte("{}"), Settings: []byte("{}"), CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&settings).Error; err != nil {
			return err
		}
	}
	defaults, err := loadDefaultSpendingLimits(tx)
	if err != nil {
		return err
	}
	if err = tx.Model(user).Updates(map[string]any{"day_limit_usd_cents": defaults.DayLimitUsdCents, "d7_limit_usd_cents": defaults.D7LimitUsdCents, "d30_limit_usd_cents": defaults.D30LimitUsdCents}).Error; err != nil {
		return err
	}
	binding := PlatformIdentity{InstallationID: installation, ExternalID: in.ExternalID, Issuer: in.Issuer, Subject: in.Subject, UserID: user.ID, CreatedAt: now, UpdatedAt: now}
	if err = tx.Create(&binding).Error; err != nil {
		return err
	}
	if _, _, _, err = ensureUserDefaultAPIKey(tx, user.ID, now); err != nil {
		return err
	}
	return updateManaged(tx, in, user)
}

func updateManaged(tx *gorm.DB, in biz.ManagedMemberInput, user *User) error {
	if tx.Dialector.Name() == "postgres" {
		if err := tx.Exec("SELECT set_config('app.managed_identity_sync', ?, true)", strconv.FormatInt(user.ID, 10)).Error; err != nil {
			return err
		}
	}
	now := time.Now().UTC()
	revoke := user.Role != in.Role || in.AccessStatus != biz.AccessActive
	if err := tx.Model(user).Updates(map[string]any{"email": in.Email, "email_normalized": in.Email, "name": in.Name, "role": in.Role, "access_status": in.AccessStatus, "updated_at": now}).Error; err != nil {
		return err
	}
	user.Email, user.Name, user.Role, user.AccessStatus = in.Email, in.Name, in.Role, in.AccessStatus
	if err := syncManagedKeyStatus(tx, user.ID, in.AccessStatus, now); err != nil {
		return err
	}
	// Revoke on each retry too: an earlier failed propagation must not preserve a session.
	if revoke {
		return revokeAllSessionsTx(tx, user.ID, now)
	}
	return nil
}

func syncManagedKeyStatus(tx *gorm.DB, userID int64, status string, now time.Time) error {
	var binding PlatformIdentity
	if err := tx.Where("user_id = ?", userID).Take(&binding).Error; err != nil {
		return err
	}
	if status == biz.AccessActive {
		if binding.SuspendedKeyID == nil {
			return nil
		}
		if err := tx.Model(&APIKey{}).Where("id = ? AND status = 'disabled'", *binding.SuspendedKeyID).Updates(map[string]any{"status": biz.APIKeyActive, "updated_at": now}).Error; err != nil {
			return err
		}
		return tx.Model(&binding).Update("suspended_key_id", nil).Error
	}
	var key APIKey
	err := tx.Where("scope_type = 'user' AND scope_id = ? AND status = 'active'", userID).Take(&key).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = tx.Model(&key).Updates(map[string]any{"status": biz.APIKeyDisabled, "updated_at": now}).Error; err != nil {
		return err
	}
	return tx.Model(&binding).Update("suspended_key_id", key.ID).Error
}

func managedView(_ string, externalID, issuer, subject string, user *User) *biz.ManagedMember {
	return &biz.ManagedMember{ID: strconv.FormatInt(user.ID, 10), ExternalID: externalID, Issuer: issuer, Subject: subject, Email: user.Email, Name: user.Name, Role: user.Role, AccessStatus: user.AccessStatus, UserID: user.ID}
}

func (r *integrationRepo) GetMember(ctx context.Context, installation, externalID string) (*biz.ManagedMember, error) {
	var binding PlatformIdentity
	if err := r.data.primaryDB().WithContext(ctx).Where("installation_id = ? AND external_id = ?", installation, externalID).Take(&binding).Error; err != nil {
		return nil, err
	}
	var user User
	if err := r.data.primaryDB().WithContext(ctx).Take(&user, binding.UserID).Error; err != nil {
		return nil, err
	}
	return managedView(installation, externalID, binding.Issuer, binding.Subject, &user), nil
}

func (r *integrationRepo) propagateUser(ctx context.Context, userID int64) error {
	var keys []APIKey
	if err := r.data.primaryDB().WithContext(ctx).Where("scope_type = 'user' AND scope_id = ? AND status <> 'deleted'", userID).Find(&keys).Error; err != nil {
		return err
	}
	for _, key := range keys {
		if _, ok, err := r.cache.HydrateBySecretHash(ctx, key.SecretHash); err != nil || !ok {
			return biz.ErrIntegrationUnavailable
		}
	}
	return nil
}

func (r *integrationRepo) PutOIDCState(ctx context.Context, state string, value []byte) error {
	return r.data.rdb.Set(ctx, "integration:oidc:"+state, value, 5*time.Minute).Err()
}
func (r *integrationRepo) TakeOIDCState(ctx context.Context, state string) ([]byte, error) {
	return r.data.rdb.GetDel(ctx, "integration:oidc:"+state).Bytes()
}
