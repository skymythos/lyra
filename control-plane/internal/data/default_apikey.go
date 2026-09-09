package data

import (
	"errors"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ensureMemberDefaultAPIKey makes the system-owned default credential part of
// membership provisioning. Callers invoke it inside the same transaction that
// creates or activates the member so a successful membership always has its
// default API key.
func ensureMemberDefaultAPIKey(tx *gorm.DB, workspaceID, memberID, userID int64, now time.Time) (*APIKey, bool, string, error) {
	var existing APIKey
	err := tx.Where(
		"workspace_id = ? AND member_id = ? AND name = ? AND auto_created = ? AND status <> ?",
		workspaceID, memberID, "default", true, biz.APIKeyDeleted,
	).First(&existing).Error
	if err == nil {
		if existing.Status == biz.APIKeyActive && existing.OwnerUserID != nil && *existing.OwnerUserID == userID {
			return &existing, false, "", nil
		}
		retiredHash := existing.SecretHash
		updates := map[string]any{
			"owner_user_id": userID,
			"status":        biz.APIKeyActive,
			"updated_at":    now,
		}
		// A logically removed member may still possess the old secret. Any
		// reactivation of a non-active default therefore rotates it; a re-created
		// account also requires rotation because encryption binds owner_user_id.
		if existing.Status != biz.APIKeyActive || existing.OwnerUserID == nil || *existing.OwnerUserID != userID {
			rawSecret, genErr := crypto.GenerateRandomToken(24)
			if genErr != nil {
				return nil, false, "", genErr
			}
			fullSecret := "sk-apg-" + rawSecret
			secretEncrypted, encryptErr := biz.EncryptAPIKeySecret(fullSecret, userID)
			if encryptErr != nil {
				return nil, false, "", encryptErr
			}
			updates["secret_hash"] = crypto.HashAPIKey(fullSecret)
			updates["secret_prefix"] = maskSecret(fullSecret)
			updates["secret_encrypted"] = secretEncrypted
		}
		if err := tx.Model(&APIKey{}).Where("id = ?", existing.ID).Updates(updates).Error; err != nil {
			return nil, false, "", err
		}
		existing.OwnerUserID = &userID
		existing.Status = biz.APIKeyActive
		return &existing, true, retiredHash, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, "", err
	}
	// A member may have a legacy or administrator-provisioned personal key.
	// Do not manufacture a second credential merely because it is not named
	// "default"; the one-key membership invariant treats it as the member key.
	var existingMemberKey APIKey
	if err := tx.Where("workspace_id = ? AND member_id = ? AND status <> ?", workspaceID, memberID, biz.APIKeyDeleted).
		First(&existingMemberKey).Error; err == nil {
		return &existingMemberKey, false, "", nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, "", err
	}

	rawSecret, err := crypto.GenerateRandomToken(24)
	if err != nil {
		return nil, false, "", err
	}
	fullSecret := "sk-apg-" + rawSecret
	secretEncrypted, err := biz.EncryptAPIKeySecret(fullSecret, userID)
	if err != nil {
		return nil, false, "", err
	}

	key := &APIKey{
		ID:               idcodec.New(),
		WorkspaceID:      workspaceID,
		MemberID:         &memberID,
		OwnerUserID:      &userID,
		OwnerKind:        "member",
		Name:             "default",
		BillingType:      "credit_balance",
		SecretHash:       crypto.HashAPIKey(fullSecret),
		SecretPrefix:     maskSecret(fullSecret),
		SecretEncrypted:  secretEncrypted,
		Status:           biz.APIKeyActive,
		AutoCreated:      true,
		DayLimitUsdCents: int64Pointer(0),
		D7LimitUsdCents:  int64Pointer(0),
		D30LimitUsdCents: int64Pointer(0),
		LimitsAnchor:     &now,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	use := "member default"
	key.Use = &use

	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(key)
	if result.Error != nil {
		return nil, false, "", result.Error
	}
	if result.RowsAffected == 0 {
		// Another server inserted the same member-scoped default after our
		// initial read. Re-read so startup backfills remain idempotent.
		var concurrent APIKey
		if lookupErr := tx.Where(
			"workspace_id = ? AND member_id = ? AND name = ? AND auto_created = ? AND status <> ?",
			workspaceID, memberID, "default", true, biz.APIKeyDeleted,
		).First(&concurrent).Error; lookupErr == nil {
			return &concurrent, false, "", nil
		}
		return nil, false, "", gorm.ErrDuplicatedKey
	}
	return key, true, "", nil
}

func int64Pointer(value int64) *int64 { return &value }
