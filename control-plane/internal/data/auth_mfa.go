package data

import (
	"context"
	"errors"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type mfaRepo struct {
	data *Data
	log  *log.Helper
}

var (
	errMFACompletionConflict    = errors.New("mfa completion conflict")
	errMFAAuthenticationChanged = errors.New("authentication credential changed before mfa challenge creation")
)

func NewMFARepo(data *Data, logger log.Logger) biz.MFARepo {
	return &mfaRepo{data: data, log: log.NewHelper(logger)}
}

func (r *mfaRepo) GetActiveFactor(ctx context.Context, userID int64) (*biz.MFAFactor, error) {
	return r.getFactor(ctx, userID, "active")
}

func (r *mfaRepo) GetPendingFactor(ctx context.Context, userID int64) (*biz.MFAFactor, error) {
	var row UserMFAFactor
	err := r.data.primaryDB().WithContext(ctx).
		Where("user_id = ? AND factor_type = 'totp' AND status = 'pending' AND expires_at > ?", userID, time.Now()).
		Order("created_at DESC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizMFAFactor(&row), nil
}

func (r *mfaRepo) getFactor(ctx context.Context, userID int64, status string) (*biz.MFAFactor, error) {
	var row UserMFAFactor
	err := r.data.primaryDB().WithContext(ctx).
		Where("user_id = ? AND factor_type = 'totp' AND status = ?", userID, status).
		Order("created_at DESC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizMFAFactor(&row), nil
}

func toBizMFAFactor(row *UserMFAFactor) *biz.MFAFactor {
	if row == nil {
		return nil
	}
	out := &biz.MFAFactor{
		ID: row.ID, UserID: row.UserID, Status: row.Status,
		SecretCiphertext: row.SecretCiphertext, LastAcceptedStep: row.LastAcceptedStep,
		CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt,
	}
	if row.EnrollmentSessionID != nil {
		out.EnrollmentSessionID = *row.EnrollmentSessionID
	}
	return out
}

func (r *mfaRepo) ReplacePendingFactor(ctx context.Context, factor biz.MFAFactor) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAuthUserTx(tx, factor.UserID); err != nil {
			return err
		}
		var active int64
		if err := tx.Model(&UserMFAFactor{}).
			Where("user_id = ? AND factor_type = 'totp' AND status = 'active'", factor.UserID).
			Count(&active).Error; err != nil {
			return err
		}
		if active > 0 {
			return gorm.ErrDuplicatedKey
		}
		if err := tx.Where("user_id = ? AND factor_type = 'totp' AND status = 'pending'", factor.UserID).
			Delete(&UserMFAFactor{}).Error; err != nil {
			return err
		}
		now := factor.CreatedAt
		if now.IsZero() {
			now = time.Now()
		}
		enrollmentSessionID := factor.EnrollmentSessionID
		return tx.Create(&UserMFAFactor{
			ID: factor.ID, UserID: factor.UserID, FactorType: "totp", Status: "pending",
			SecretCiphertext: factor.SecretCiphertext, EnrollmentSessionID: &enrollmentSessionID,
			ExpiresAt: factor.ExpiresAt, CreatedAt: now, UpdatedAt: now,
		}).Error
	})
}

func (r *mfaRepo) ActivateFactor(ctx context.Context, userID, factorID, acceptedStep int64, hashes []string) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAuthUserTx(tx, userID); err != nil {
			return err
		}
		now := time.Now()
		result := tx.Model(&UserMFAFactor{}).
			Where("id = ? AND user_id = ? AND status = 'pending' AND expires_at > ?", factorID, userID, now).
			Updates(map[string]any{
				"status": "active", "last_accepted_step": acceptedStep,
				"verified_at": now, "expires_at": nil, "enrollment_session_id": nil, "updated_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		if err := replaceRecoveryCodesTx(tx, userID, factorID, hashes, now); err != nil {
			return err
		}
		if err := invalidateMFAChallengesTx(tx, userID, now); err != nil {
			return err
		}
		return revokeAllSessionsTx(tx, userID, now)
	})
}

func (r *mfaRepo) CreateLoginChallenge(ctx context.Context, challenge biz.MFAChallenge) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return createMFAChallengeTx(tx, challenge)
	})
}

func createMFAChallengeTx(tx *gorm.DB, challenge biz.MFAChallenge) error {
	if err := lockAuthUserTx(tx, challenge.UserID); err != nil {
		return err
	}
	var eligible int64
	if err := tx.Model(&User{}).
		Where("id = ? AND (password_changed_at IS NULL OR password_changed_at <= ?)", challenge.UserID, challenge.CreatedAt).
		Count(&eligible).Error; err != nil {
		return err
	}
	if eligible != 1 {
		return errMFAAuthenticationChanged
	}
	row := &MFALoginChallenge{
		TokenHash: challenge.TokenHash, UserID: challenge.UserID, Purpose: "login",
		Remember: challenge.Remember, Attempts: int16(challenge.Attempts),
		ExpiresAt: challenge.ExpiresAt, CreatedAt: challenge.CreatedAt,
	}
	if challenge.Device.UserAgent != "" {
		row.DeviceInfo = &challenge.Device.UserAgent
	}
	if challenge.Device.DeviceKeyHash != "" {
		row.DeviceKeyHash = &challenge.Device.DeviceKeyHash
	}
	if challenge.Device.ClientIP != "" {
		row.ClientIP = &challenge.Device.ClientIP
	}
	return tx.Create(row).Error
}

func (r *mfaRepo) GetLoginChallenge(ctx context.Context, tokenHash string, now time.Time) (*biz.MFAChallenge, *biz.MFAFactor, error) {
	var challenge MFALoginChallenge
	err := r.data.primaryDB().WithContext(ctx).
		Where("token_hash = ? AND purpose = 'login' AND consumed_at IS NULL AND attempts < ? AND expires_at > ?", tokenHash, 5, now).
		First(&challenge).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var factor UserMFAFactor
	err = r.data.primaryDB().WithContext(ctx).
		Where("user_id = ? AND factor_type = 'totp' AND status = 'active'", challenge.UserID).
		First(&factor).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return toBizMFAChallenge(&challenge), toBizMFAFactor(&factor), nil
}

func toBizMFAChallenge(row *MFALoginChallenge) *biz.MFAChallenge {
	if row == nil {
		return nil
	}
	out := &biz.MFAChallenge{
		TokenHash: row.TokenHash, UserID: row.UserID, Remember: row.Remember,
		Attempts: int(row.Attempts), ExpiresAt: row.ExpiresAt, CreatedAt: row.CreatedAt,
	}
	if row.DeviceInfo != nil {
		out.Device.UserAgent = *row.DeviceInfo
	}
	if row.DeviceKeyHash != nil {
		out.Device.DeviceKeyHash = *row.DeviceKeyHash
	}
	if row.ClientIP != nil {
		out.Device.ClientIP = *row.ClientIP
	}
	return out
}

func (r *mfaRepo) RecordLoginFailure(ctx context.Context, tokenHash string, maxAttempts int) error {
	now := time.Now()
	return r.data.primaryDB().WithContext(ctx).Model(&MFALoginChallenge{}).
		Where("token_hash = ? AND consumed_at IS NULL AND expires_at > ? AND attempts < ?", tokenHash, now, maxAttempts).
		Updates(map[string]any{
			"attempts":    gorm.Expr("attempts + 1"),
			"consumed_at": gorm.Expr("CASE WHEN attempts + 1 >= ? THEN ? ELSE consumed_at END", maxAttempts, now),
		}).Error
}

func (r *mfaRepo) CompleteLogin(ctx context.Context, tokenHash string, acceptedStep *int64, recoveryHash string, session *biz.SessionRecord) (bool, error) {
	if session == nil || session.UserID <= 0 {
		return false, gorm.ErrInvalidData
	}
	ok := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAuthUserTx(tx, session.UserID); err != nil {
			return err
		}
		var challenge MFALoginChallenge
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("token_hash = ? AND purpose = 'login' AND consumed_at IS NULL AND attempts < 5 AND expires_at > ?", tokenHash, time.Now()).
			First(&challenge).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var factor UserMFAFactor
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND factor_type = 'totp' AND status = 'active'", challenge.UserID).
			First(&factor).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		credentialOK, err := consumeMFACredentialTx(tx, &factor, acceptedStep, recoveryHash)
		if err != nil || !credentialOK {
			return err
		}
		now := time.Now()
		result := tx.Model(&MFALoginChallenge{}).
			Where("token_hash = ? AND consumed_at IS NULL", tokenHash).
			Update("consumed_at", now)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errMFACompletionConflict
		}
		if err := tx.Model(&User{}).Where("id = ?", challenge.UserID).
			Updates(map[string]any{"last_login_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		if session == nil || session.UserID != challenge.UserID {
			return gorm.ErrInvalidData
		}
		if err := createRootSession(tx, session); err != nil {
			return err
		}
		ok = true
		return nil
	})
	if errors.Is(err, errMFACompletionConflict) {
		return false, nil
	}
	return ok, err
}

func (r *mfaRepo) DisableFactor(ctx context.Context, userID int64, acceptedStep *int64, recoveryHash string) (bool, error) {
	ok := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAuthUserTx(tx, userID); err != nil {
			return err
		}
		factor, err := lockActiveFactorTx(tx, userID)
		if err != nil || factor == nil {
			return err
		}
		credentialOK, err := consumeMFACredentialTx(tx, factor, acceptedStep, recoveryHash)
		if err != nil || !credentialOK {
			return err
		}
		now := time.Now()
		if err := tx.Model(&UserMFAFactor{}).Where("id = ? AND status = 'active'", factor.ID).
			Updates(map[string]any{"status": "disabled", "disabled_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		if err := invalidateMFAChallengesTx(tx, userID, now); err != nil {
			return err
		}
		if err := revokeAllSessionsTx(tx, userID, now); err != nil {
			return err
		}
		ok = true
		return nil
	})
	return ok, err
}

func (r *mfaRepo) RegenerateRecoveryCodes(ctx context.Context, userID int64, acceptedStep *int64, recoveryHash string, hashes []string) (bool, error) {
	ok := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAuthUserTx(tx, userID); err != nil {
			return err
		}
		factor, err := lockActiveFactorTx(tx, userID)
		if err != nil || factor == nil {
			return err
		}
		credentialOK, err := consumeMFACredentialTx(tx, factor, acceptedStep, recoveryHash)
		if err != nil || !credentialOK {
			return err
		}
		now := time.Now()
		if err := replaceRecoveryCodesTx(tx, userID, factor.ID, hashes, now); err != nil {
			return err
		}
		if err := invalidateMFAChallengesTx(tx, userID, now); err != nil {
			return err
		}
		if err := revokeAllSessionsTx(tx, userID, now); err != nil {
			return err
		}
		ok = true
		return nil
	})
	return ok, err
}

func (r *mfaRepo) RecoveryCodesRemaining(ctx context.Context, userID int64) (int, error) {
	var count int64
	err := r.data.primaryDB().WithContext(ctx).Model(&UserMFARecoveryCode{}).
		Where("user_id = ? AND used_at IS NULL", userID).Count(&count).Error
	return int(count), err
}

func lockActiveFactorTx(tx *gorm.DB, userID int64) (*UserMFAFactor, error) {
	var factor UserMFAFactor
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND factor_type = 'totp' AND status = 'active'", userID).
		First(&factor).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &factor, err
}

func consumeMFACredentialTx(tx *gorm.DB, factor *UserMFAFactor, acceptedStep *int64, recoveryHash string) (bool, error) {
	if acceptedStep != nil {
		result := tx.Model(&UserMFAFactor{}).
			Where("id = ? AND status = 'active' AND (last_accepted_step IS NULL OR last_accepted_step < ?)", factor.ID, *acceptedStep).
			Updates(map[string]any{"last_accepted_step": *acceptedStep, "updated_at": time.Now()})
		return result.RowsAffected == 1, result.Error
	}
	if recoveryHash == "" {
		return false, nil
	}
	result := tx.Model(&UserMFARecoveryCode{}).
		Where("factor_id = ? AND user_id = ? AND code_hash = ? AND used_at IS NULL", factor.ID, factor.UserID, recoveryHash).
		Update("used_at", time.Now())
	return result.RowsAffected == 1, result.Error
}

func replaceRecoveryCodesTx(tx *gorm.DB, userID, factorID int64, hashes []string, now time.Time) error {
	if err := tx.Where("user_id = ?", userID).Delete(&UserMFARecoveryCode{}).Error; err != nil {
		return err
	}
	rows := make([]UserMFARecoveryCode, 0, len(hashes))
	for _, hash := range hashes {
		rows = append(rows, UserMFARecoveryCode{
			ID: idcodec.New(), FactorID: factorID, UserID: userID,
			CodeHash: hash, CreatedAt: now,
		})
	}
	if len(rows) == 0 {
		return gorm.ErrInvalidData
	}
	return tx.Create(&rows).Error
}

func revokeAllSessionsTx(tx *gorm.DB, userID int64, now time.Time) error {
	return tx.Model(&Session{}).Where("user_id = ? AND revoked_at IS NULL", userID).
		Update("revoked_at", now).Error
}

func invalidateMFAChallengesTx(tx *gorm.DB, userID int64, now time.Time) error {
	return tx.Model(&MFALoginChallenge{}).
		Where("user_id = ? AND consumed_at IS NULL", userID).
		Update("consumed_at", now).Error
}
