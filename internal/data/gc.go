package data

import (
	"context"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"gorm.io/gorm"
)

type gcRepo struct {
	data *Data
	log  *log.Helper
}

// NewGCRepo builds the housekeeping-GC repository.
func NewGCRepo(data *Data, logger log.Logger) biz.GCRepo {
	return &gcRepo{data: data, log: log.NewHelper(logger)}
}

func (r *gcRepo) GCSessions(ctx context.Context, revokedOlderThan, expiredBefore time.Time) (int64, error) {
	res := r.data.primaryDB().WithContext(ctx).
		Where("(revoked_at IS NOT NULL AND revoked_at < ?) OR expires_at < ?", revokedOlderThan, expiredBefore).
		Delete(&Session{})
	return res.RowsAffected, res.Error
}

func (r *gcRepo) GCInvites(ctx context.Context, expiredBefore time.Time) (int64, error) {
	res := r.data.primaryDB().WithContext(ctx).
		Where("accepted_at IS NULL AND expires_at < ?", expiredBefore).
		Delete(&WorkspaceInvite{})
	return res.RowsAffected, res.Error
}

// GCTopupSessions keeps payment attempts for audit while converging them to a
// terminal state. Stripe-linked rows use the provider expires_at; legacy rows
// retain the old 24h fallback. A crash during provider creation becomes failed.
func (r *gcRepo) GCTopupSessions(ctx context.Context, expiredBefore, legacyOlderThan, creatingOlderThan time.Time) (int64, error) {
	var affected int64
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now()
		canceled := tx.Model(&TopupSession{}).
			Where("status = ? AND ((expires_at IS NOT NULL AND expires_at <= ?) OR (expires_at IS NULL AND created_at < ?))", "pending", expiredBefore, legacyOlderThan).
			Updates(map[string]any{"status": "canceled", "canceled_at": now})
		if canceled.Error != nil {
			return canceled.Error
		}
		affected += canceled.RowsAffected
		failed := tx.Model(&TopupSession{}).
			Where("status = ? AND created_at < ?", "creating", creatingOlderThan).
			Update("status", "failed")
		if failed.Error != nil {
			return failed.Error
		}
		affected += failed.RowsAffected
		return nil
	})
	return affected, err
}

func (r *gcRepo) GCOAuthStates(ctx context.Context, expiredBefore time.Time) (int64, error) {
	res := r.data.primaryDB().WithContext(ctx).
		Where("expires_at < ?", expiredBefore).
		Delete(&OAuthState{})
	return res.RowsAffected, res.Error
}

func (r *gcRepo) GCMFAChallenges(ctx context.Context, expiredBefore time.Time) (int64, error) {
	var removed int64
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		challenges := tx.Where("consumed_at IS NOT NULL OR expires_at < ?", expiredBefore).
			Delete(&MFALoginChallenge{})
		if challenges.Error != nil {
			return challenges.Error
		}
		removed += challenges.RowsAffected
		factors := tx.Where("status = 'pending' AND expires_at < ?", expiredBefore).
			Delete(&UserMFAFactor{})
		if factors.Error != nil {
			return factors.Error
		}
		removed += factors.RowsAffected
		return nil
	})
	return removed, err
}

func (r *gcRepo) GCPasswordResetTokens(ctx context.Context, expiredBefore time.Time) (int64, error) {
	res := r.data.primaryDB().WithContext(ctx).
		Where("used_at IS NOT NULL OR expires_at < ?", expiredBefore).
		Delete(&PasswordResetToken{})
	return res.RowsAffected, res.Error
}

func (r *gcRepo) GCEmailDedupe(ctx context.Context, expiredBefore time.Time) (int64, error) {
	res := r.data.primaryDB().WithContext(ctx).
		Where("expires_at < ?", expiredBefore).
		Delete(&EmailDedupe{})
	return res.RowsAffected, res.Error
}

// GCNotifications removes site notifications three days after creation,
// regardless of read state. Email remains the durable notification channel.
func (r *gcRepo) GCNotifications(ctx context.Context, createdBefore time.Time) (int64, error) {
	res := r.data.primaryDB().WithContext(ctx).
		Where("created_at < ?", createdBefore).
		Delete(&Notification{})
	return res.RowsAffected, res.Error
}
