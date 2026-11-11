package data

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
	"gorm.io/gorm"
)

// EnsureCredential reveals only the installation-bound member's existing default key.
// Disabled keys are not replaced or re-enabled by credential delivery.
func (r *integrationRepo) EnsureCredential(ctx context.Context, installation, externalID string) (*biz.ManagedCredential, error) {
	var key APIKey
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockPlatformProvisioning(tx); err != nil {
			return err
		}
		var binding PlatformIdentity
		if err := tx.Where("installation_id = ? AND external_id = ?", installation, externalID).Take(&binding).Error; err != nil {
			return err
		}
		var user User
		if err := tx.Take(&user, binding.UserID).Error; err != nil {
			return err
		}
		if user.AccessStatus != biz.AccessActive || user.RemovedAt != nil || user.Status != "active" {
			return apierr.New(apierr.PermissionDenied, "managed member is not active")
		}
		if err := lockAuthUserTx(tx, user.ID); err != nil {
			return err
		}
		return tx.Where("scope_type = 'user' AND scope_id = ? AND status <> 'deleted'", user.ID).Take(&key).Error
	})
	if err != nil {
		return nil, err
	}
	return r.deliverKey(ctx, key)
}

// EnsurePlatformCredential owns a project per installation, separate from any personal key.
// Only an installation with a currently active managed administrator can request it.
func (r *integrationRepo) EnsurePlatformCredential(ctx context.Context, installation string) (*biz.ManagedCredential, error) {
	var key APIKey
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockPlatformProvisioning(tx); err != nil {
			return err
		}
		var count int64
		if err := tx.Table("platform_identities AS p").Joins("JOIN users u ON u.id = p.user_id").Where("p.installation_id = ? AND u.role = 'admin' AND u.access_status = 'active' AND u.status = 'active' AND u.removed_at IS NULL", installation).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return apierr.New(apierr.PermissionDenied, "managed administrator is required")
		}
		projectID, err := integrationProjectID(tx, installation)
		if err != nil {
			return err
		}
		err = tx.Where("scope_type = 'project' AND scope_id = ? AND status <> 'deleted'", projectID).Take(&key).Error
		if err == nil {
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var previous int64
		if err = tx.Model(&APIKey{}).Where("scope_type = 'project' AND scope_id = ?", projectID).Count(&previous).Error; err != nil {
			return err
		}
		if previous > 0 {
			return apierr.New(apierr.PermissionDenied, "installation credential was deleted; ensure cannot rotate it")
		}
		key, err = newIntegrationProjectKey(tx, projectID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return r.deliverKey(ctx, key)
}

func integrationProjectID(tx *gorm.DB, installation string) (int64, error) {
	var binding IntegrationProject
	err := tx.Where("installation_id = ?", installation).Take(&binding).Error
	if err == nil {
		var project Project
		if err = tx.Take(&project, binding.ProjectID).Error; err != nil {
			return 0, err
		}
		if project.Status != biz.ProjectActive {
			return 0, apierr.New(apierr.PermissionDenied, "installation project is disabled")
		}
		return project.ID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, err
	}
	now := time.Now().UTC()
	project := Project{ID: idcodec.New(), Name: "Platform integration " + crypto.HashSHA256(installation)[:12], Status: biz.ProjectActive, CreatedAt: now, UpdatedAt: now}
	if err = tx.Create(&project).Error; err != nil {
		return 0, err
	}
	binding = IntegrationProject{InstallationID: installation, ProjectID: project.ID, CreatedAt: now}
	return project.ID, tx.Create(&binding).Error
}

func newIntegrationProjectKey(tx *gorm.DB, projectID int64) (APIKey, error) {
	raw, err := crypto.GenerateRandomToken(24)
	if err != nil {
		return APIKey{}, err
	}
	secret := "sk-apg-" + raw
	encrypted, err := biz.EncryptAPIKeySecret(secret, biz.APIKeyScopeProject, projectID)
	if err != nil {
		return APIKey{}, err
	}
	defaults, err := loadDefaultSpendingLimits(tx)
	if err != nil {
		return APIKey{}, err
	}
	now := time.Now().UTC()
	key := APIKey{ID: idcodec.New(), ScopeType: biz.APIKeyScopeProject, ScopeID: projectID, Name: "default", Status: biz.APIKeyActive, AutoCreated: true, SecretHash: crypto.HashAPIKey(secret), SecretPrefix: maskSecret(secret), SecretEncrypted: encrypted, DayLimitUsdCents: defaults.DayLimitUsdCents, D7LimitUsdCents: defaults.D7LimitUsdCents, D30LimitUsdCents: defaults.D30LimitUsdCents, LimitsAnchor: &now, CreatedAt: now, UpdatedAt: now}
	return key, tx.Create(&key).Error
}

func (r *integrationRepo) deliverKey(ctx context.Context, key APIKey) (*biz.ManagedCredential, error) {
	if key.Status != biz.APIKeyActive {
		return nil, apierr.New(apierr.PermissionDenied, "credential is disabled")
	}
	if _, ok, err := r.cache.HydrateBySecretHash(ctx, key.SecretHash); err != nil || !ok {
		return nil, biz.ErrIntegrationUnavailable
	}
	secret, err := biz.DecryptAPIKeySecret(key.SecretEncrypted, key.ScopeType, key.ScopeID)
	if err != nil {
		return nil, err
	}
	return &biz.ManagedCredential{KeyID: strconv.FormatInt(key.ID, 10), APIKey: secret, Generation: key.ID}, nil
}
