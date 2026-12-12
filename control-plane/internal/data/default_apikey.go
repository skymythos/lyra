package data

import (
	"encoding/json"
	"errors"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ensureUserDefaultAPIKey provisions one fixed credential in the user's creation
// transaction. An existing disabled credential is never silently reactivated.
func ensureUserDefaultAPIKey(tx *gorm.DB, userID int64, now time.Time) (*APIKey, bool, string, error) {
	var user User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "status", "access_status", "removed_at").Where("id = ?", userID).Take(&user).Error; err != nil {
		return nil, false, "", err
	}
	var existing APIKey
	err := tx.Where("scope_type = ? AND scope_id = ? AND status <> ?", biz.APIKeyScopeUser, userID, biz.APIKeyDeleted).Take(&existing).Error
	if err == nil {
		return &existing, false, "", nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, "", err
	}
	raw, err := crypto.GenerateRandomToken(24)
	if err != nil {
		return nil, false, "", err
	}
	secret := "sk-apg-" + raw
	encrypted, err := biz.EncryptAPIKeySecret(secret, biz.APIKeyScopeUser, userID)
	if err != nil {
		return nil, false, "", err
	}
	defaults, err := loadDefaultSpendingLimits(tx)
	if err != nil {
		return nil, false, "", err
	}
	use := "user default"
	key := &APIKey{
		ID: idcodec.New(), ScopeType: biz.APIKeyScopeUser, ScopeID: userID, Name: "default", Use: &use,
		SecretHash:   crypto.HashAPIKey(secret),
		SecretPrefix: maskSecret(secret), SecretEncrypted: encrypted,
		Status: biz.APIKeyActive, AutoCreated: true, DayLimitUsdCents: defaults.DayLimitUsdCents,
		D7LimitUsdCents: defaults.D7LimitUsdCents, D30LimitUsdCents: defaults.D30LimitUsdCents,
		LimitsAnchor: &now, CreatedAt: now, UpdatedAt: now,
	}
	if user.Status != "active" || user.AccessStatus != biz.AccessActive || user.RemovedAt != nil {
		key.Status = biz.APIKeyDisabled
	}
	if err := tx.Create(key).Error; err != nil {
		return nil, false, "", err
	}
	return key, true, "", nil
}

func loadDefaultSpendingLimits(tx *gorm.DB) (biz.APIKeyDefaultLimits, error) {
	var defaults biz.APIKeyDefaultLimits
	var settings PlatformSettings
	if err := tx.Select("api_key_default_limits").Where("id = 1").Take(&settings).Error; err != nil {
		return defaults, err
	}
	if len(settings.APIKeyDefaultLimits) > 0 {
		if err := json.Unmarshal(settings.APIKeyDefaultLimits, &defaults); err != nil {
			return defaults, err
		}
	}
	return defaults, nil
}
