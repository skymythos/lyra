package data

import (
	"context"
	"errors"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// --- PasswordResetRepo ------------------------------------------------------

type passwordResetRepo struct {
	data  *Data
	crypt *configcrypt.Manager
	log   *log.Helper
}

// NewPasswordResetRepo builds the password-reset repository.
func NewPasswordResetRepo(data *Data, crypt *configcrypt.Manager, logger log.Logger) biz.PasswordResetRepo {
	return &passwordResetRepo{data: data, crypt: crypt, log: log.NewHelper(logger)}
}

func (r *passwordResetRepo) Issue(ctx context.Context, tokenHash string, userID int64, expiresAt time.Time, mail biz.MailIntent, dedupeKey string, cooldown time.Duration) (bool, error) {
	event, err := buildMailOutboxEvent(r.crypt, mail)
	if err != nil {
		return false, err
	}
	issued := false
	err = r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		var claimed string
		claim := tx.Raw(`
INSERT INTO email_dedupe (dedupe_key, sent_at, expires_at)
VALUES (?, ?, ?)
ON CONFLICT (dedupe_key) DO UPDATE
SET sent_at = EXCLUDED.sent_at, expires_at = EXCLUDED.expires_at
WHERE email_dedupe.expires_at <= ?
RETURNING dedupe_key`, dedupeKey, now, now.Add(cooldown), now).Scan(&claimed)
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected == 0 || claimed == "" {
			return nil
		}
		var user User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", userID).First(&user).Error; err != nil {
			return err
		}
		if err := tx.Model(&PasswordResetToken{}).
			Where("user_id = ? AND used_at IS NULL", userID).
			Update("used_at", now).Error; err != nil {
			return err
		}
		if err := tx.Create(&PasswordResetToken{TokenHash: tokenHash, UserID: userID, ExpiresAt: expiresAt}).Error; err != nil {
			return err
		}
		if err := tx.Create(&EventOutbox{
			ID: event.ID, Aggregate: event.Aggregate, AggregateID: event.AggregateID,
			Event: event.Event, Payload: event.Payload, NextAttemptAt: event.NextAttemptAt, CreatedAt: now,
		}).Error; err != nil {
			return err
		}
		issued = true
		return nil
	})
	return issued, err
}

// ResetPassword atomically validates the selected token, updates the password,
// and invalidates every reset token belonging to the user.
func (r *passwordResetRepo) ResetPassword(ctx context.Context, tokenHash, passwordHash string) (int64, bool, error) {
	var userID int64
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var candidate PasswordResetToken
		if err := tx.Where("token_hash = ?", tokenHash).First(&candidate).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if err := lockAuthUserTx(tx, candidate.UserID); err != nil {
			return err
		}
		var user User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", candidate.UserID).First(&user).Error; err != nil {
			return err
		}
		var row PasswordResetToken
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token_hash = ?", tokenHash).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		now := time.Now()
		if row.UsedAt != nil || !row.ExpiresAt.After(now) {
			return nil
		}
		if err := tx.Model(&User{}).Where("id = ?", row.UserID).Updates(map[string]any{
			"password_hash": passwordHash, "password_changed_at": now, "updated_at": now,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&PasswordResetToken{}).Where("user_id = ? AND used_at IS NULL", row.UserID).
			Update("used_at", now).Error; err != nil {
			return err
		}
		if err := invalidateMFAChallengesTx(tx, row.UserID, now); err != nil {
			return err
		}
		if err := revokeAllSessionsTx(tx, row.UserID, now); err != nil {
			return err
		}
		userID = row.UserID
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	return userID, userID != 0, nil
}

// --- ClosureRepo ------------------------------------------------------------

type closureRepo struct {
	data *Data
	log  *log.Helper
}

// NewClosureRepo builds the account-closure repository.
func NewClosureRepo(data *Data, logger log.Logger) biz.ClosureRepo {
	return &closureRepo{data: data, log: log.NewHelper(logger)}
}

func (r *closureRepo) Create(ctx context.Context, req *biz.ClosureRequest) error {
	m := &AccountClosureRequest{
		ID:              req.ID,
		UserID:          req.UserID,
		Status:          req.Status,
		RequestedAt:     req.RequestedAt,
		CancelableUntil: req.CancelableUntil,
	}
	if req.Reason != "" {
		m.Reason = &req.Reason
	}
	return r.data.primaryDB().WithContext(ctx).Create(m).Error
}

func (r *closureRepo) GetPendingByUser(ctx context.Context, userID int64) (*biz.ClosureRequest, error) {
	var m AccountClosureRequest
	err := r.data.primaryDB().WithContext(ctx).
		Where("user_id = ? AND status = ?", userID, "pending").First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	req := &biz.ClosureRequest{
		ID:              m.ID,
		UserID:          m.UserID,
		Status:          m.Status,
		RequestedAt:     m.RequestedAt,
		CancelableUntil: m.CancelableUntil,
	}
	if m.Reason != nil {
		req.Reason = *m.Reason
	}
	return req, nil
}
