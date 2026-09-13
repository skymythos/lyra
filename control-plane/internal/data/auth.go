package data

import (
	"context"
	"errors"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"gorm.io/gorm"
)

type authRepo struct {
	data *Data
	log  *log.Helper
}

// NewAuthRepo builds the auth/account repository.
func NewAuthRepo(data *Data, logger log.Logger) biz.AuthRepo {
	return &authRepo{data: data, log: log.NewHelper(logger)}
}

// NewSessionRepo builds the refresh-token session repository.
func NewSessionRepo(data *Data, logger log.Logger) biz.SessionRepo {
	return &sessionRepo{data: data, log: log.NewHelper(logger)}
}

func toBizUser(m *User) *biz.User {
	if m == nil {
		return nil
	}
	u := &biz.User{
		ID:                m.ID,
		Email:             m.Email,
		Name:              m.Name,
		Status:            m.Status,
		Locale:            m.Locale,
		LocaleConfirmedAt: m.LocaleConfirmedAt,
		Timezone:          m.Timezone,
		LastLoginAt:       m.LastLoginAt,
		PasswordChangedAt: m.PasswordChangedAt,
		Role:              m.Role,
		AccessStatus:      m.AccessStatus,
		JoinedAt:          m.JoinedAt,
		LastActiveAt:      m.LastActiveAt,
		RemovedAt:         m.RemovedAt,
		IsProfileComplete: m.IsProfileComplete,
	}
	if m.AvatarURL != nil {
		u.AvatarURL = *m.AvatarURL
	}
	if m.AccountContact != nil {
		u.AccountContact = *m.AccountContact
	}
	if m.BillingContact != nil {
		u.BillingContact = *m.BillingContact
	}
	u.SetPasswordHash(m.PasswordHash)
	return u
}

// CreateUser creates a member account and its fixed personal API key.
func (r *authRepo) CreateUser(ctx context.Context, in biz.NewUserInput) (*biz.User, error) {
	userID := idcodec.New()
	now := time.Now()
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		defaults, err := loadDefaultSpendingLimits(tx)
		if err != nil {
			return err
		}
		user := &User{
			ID: userID, Email: in.Email, EmailNormalized: in.Email, PasswordHash: in.PasswordHash,
			Name: in.Name, Status: "active", Role: biz.RoleMember, AccessStatus: biz.AccessActive,
			JoinedAt: now, LimitsAnchor: now, DayLimitUsdCents: defaults.DayLimitUsdCents,
			D7LimitUsdCents: defaults.D7LimitUsdCents, D30LimitUsdCents: defaults.D30LimitUsdCents,
			Locale: in.Locale, LocaleConfirmedAt: in.LocaleConfirmedAt,
			Timezone: biz.PlatformTimezoneOrDefault(in.Timezone), IsProfileComplete: true,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(user).Error; err != nil {
			return err
		}
		if _, _, _, err = ensureUserDefaultAPIKey(tx, userID, now); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		if isUniqueViolation(err) {
			return nil, biz.ErrAccountEmailExists
		}
		return nil, err
	}

	created := &biz.User{
		ID: userID, Email: in.Email, Name: in.Name, Status: "active",
		Role: biz.RoleMember, AccessStatus: biz.AccessActive, JoinedAt: now,
		Locale: in.Locale, LocaleConfirmedAt: in.LocaleConfirmedAt,
		Timezone: biz.PlatformTimezoneOrDefault(in.Timezone), IsProfileComplete: true,
	}
	created.SetPasswordHash(in.PasswordHash)
	return created, nil
}

// BootstrapRequired reports whether the database has never contained a user
// and the platform singleton has not been initialized.
func (r *authRepo) BootstrapRequired(ctx context.Context) (bool, error) {
	var required bool
	err := r.data.primaryDB().WithContext(ctx).Raw(`
		SELECT NOT EXISTS (SELECT 1 FROM users)
		   AND NOT EXISTS (SELECT 1 FROM platform_settings)
	`).Scan(&required).Error
	return required, err
}

// CreateBootstrapAdmin atomically claims the one-time bootstrap opportunity
// and provisions the canonical platform administrator without a session.
func (r *authRepo) CreateBootstrapAdmin(ctx context.Context, in biz.NewUserInput) (*biz.User, error) {
	userID := idcodec.New()
	now := time.Now()
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockPlatformProvisioning(tx); err != nil {
			return err
		}
		var unavailable bool
		if err := tx.Raw(`
			SELECT EXISTS (SELECT 1 FROM users)
			    OR EXISTS (SELECT 1 FROM platform_settings)
		`).Scan(&unavailable).Error; err != nil {
			return err
		}
		if unavailable {
			return biz.ErrBootstrapUnavailable
		}
		user := &User{
			ID: userID, Email: in.Email, EmailNormalized: in.Email, PasswordHash: in.PasswordHash,
			Name: in.Name, Status: "active", Role: biz.RoleAdmin, AccessStatus: biz.AccessActive,
			JoinedAt: now, LimitsAnchor: now, Locale: in.Locale, LocaleConfirmedAt: in.LocaleConfirmedAt,
			Timezone: biz.PlatformTimezoneOrDefault(in.Timezone), IsProfileComplete: true,
			CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(user).Error; err != nil {
			return err
		}
		settings := &PlatformSettings{
			ID: platformSingletonID, CreatorUserID: userID, Label: "Mars",
			Timezone:            biz.PlatformTimezoneOrDefault(in.Timezone),
			APIKeyDefaultLimits: []byte("{}"), Settings: []byte("{}"),
			CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(settings).Error; err != nil {
			return err
		}
		if _, _, _, err := ensureUserDefaultAPIKey(tx, userID, now); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	created := &biz.User{
		ID: userID, Email: in.Email, Name: in.Name, Status: "active", Role: biz.RoleAdmin,
		AccessStatus: biz.AccessActive, JoinedAt: now, Locale: in.Locale,
		LocaleConfirmedAt: in.LocaleConfirmedAt, Timezone: biz.PlatformTimezoneOrDefault(in.Timezone),
		IsProfileComplete: true,
	}
	created.SetPasswordHash(in.PasswordHash)
	return created, nil
}

func lockPlatformProvisioning(tx *gorm.DB) error {
	if tx.Dialector.Name() == "postgres" {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", int64(0x4d415253)).Error; err != nil {
			return err
		}
	}
	return nil
}

func (r *authRepo) GetUserByEmail(ctx context.Context, emailNormalized string) (*biz.User, error) {
	var m User
	err := r.data.primaryDB().WithContext(ctx).Where("email_normalized = ?", emailNormalized).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizUser(&m), nil
}

func (r *authRepo) GetUserByID(ctx context.Context, id int64) (*biz.User, error) {
	var m User
	err := r.data.primaryDB().WithContext(ctx).Where("id = ?", id).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizUser(&m), nil
}

func (r *authRepo) UpdateUser(ctx context.Context, id int64, fields map[string]any) (*biz.User, error) {
	fields["updated_at"] = time.Now()
	result := r.data.primaryDB().WithContext(ctx).Model(&User{}).Where("id = ?", id).Updates(fields)
	if isUniqueViolation(result.Error) {
		return nil, biz.ErrAccountEmailExists
	}
	if result.Error != nil {
		return nil, result.Error
	}
	return r.GetUserByID(ctx, id)
}

func (r *authRepo) TouchLastLogin(ctx context.Context, id int64) error {
	now := time.Now()
	return r.data.primaryDB().WithContext(ctx).Model(&User{}).Where("id = ?", id).
		Updates(map[string]any{"last_login_at": now, "last_active_at": now, "updated_at": now}).Error
}

func (r *authRepo) UpdatePasswordHash(ctx context.Context, id int64, hash string) error {
	now := time.Now()
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAuthUserTx(tx, id); err != nil {
			return err
		}
		if err := tx.Model(&User{}).Where("id = ?", id).
			Updates(map[string]any{"password_hash": hash, "password_changed_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		return revokeAllSessionsTx(tx, id, now)
	})
}

// --- SessionRepo ------------------------------------------------------------

type sessionRepo struct {
	data *Data
	log  *log.Helper
}

func (r *sessionRepo) CreateRoot(ctx context.Context, s *biz.SessionRecord) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return createRootSession(tx, s)
	})
}

func sessionModel(s *biz.SessionRecord) *Session {
	m := &Session{
		ID:               s.ID,
		UserID:           s.UserID,
		RefreshTokenHash: s.RefreshTokenHash,
		ExpiresAt:        s.ExpiresAt,
		CreatedAt:        s.CreatedAt,
	}
	if s.ParentTokenHash != "" {
		m.ParentTokenHash = &s.ParentTokenHash
	}
	if s.DeviceKeyHash != "" {
		m.DeviceKeyHash = &s.DeviceKeyHash
	}
	return m
}

func createRootSession(tx *gorm.DB, s *biz.SessionRecord) error {
	if err := lockAuthUserTx(tx, s.UserID); err != nil {
		return err
	}
	if err := tx.Create(sessionModel(s)).Error; err != nil {
		return err
	}
	if s.DeviceKeyHash == "" {
		return nil
	}
	var clientIP any
	if s.ClientIP != "" {
		clientIP = s.ClientIP
	}
	if err := tx.Exec(`
INSERT INTO user_login_devices
  (id, user_id, device_key_hash, user_agent, client_ip, first_login_at, last_login_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (user_id, device_key_hash) DO UPDATE SET
  user_agent = EXCLUDED.user_agent,
  client_ip = EXCLUDED.client_ip,
  last_login_at = EXCLUDED.last_login_at`,
		idcodec.New(), s.UserID, s.DeviceKeyHash, s.DeviceInfo, clientIP, s.CreatedAt, s.CreatedAt,
	).Error; err != nil {
		return err
	}
	return tx.Exec(`
DELETE FROM user_login_devices
WHERE user_id = ?
  AND id NOT IN (
    SELECT id FROM user_login_devices
    WHERE user_id = ?
    ORDER BY last_login_at DESC, id DESC
    LIMIT ?
  )`, s.UserID, s.UserID, biz.RecentLoginDeviceLimit).Error
}

func (r *sessionRepo) Rotate(ctx context.Context, oldSessionID int64, replacement *biz.SessionRecord) (bool, error) {
	rotated := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAuthUserTx(tx, replacement.UserID); err != nil {
			return err
		}
		now := time.Now()
		result := tx.Model(&Session{}).
			Where("id = ? AND revoked_at IS NULL AND expires_at > ?", oldSessionID, now).
			Update("revoked_at", now)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return nil
		}
		if err := tx.Create(sessionModel(replacement)).Error; err != nil {
			return err
		}
		rotated = true
		return nil
	})
	return rotated, err
}

func lockAuthUserTx(tx *gorm.DB, userID int64) error {
	return tx.Exec("SELECT pg_advisory_xact_lock(?)", userID).Error
}

func revokeAllSessionsTx(tx *gorm.DB, userID int64, now time.Time) error {
	return tx.Model(&Session{}).Where("user_id = ? AND revoked_at IS NULL", userID).
		Update("revoked_at", now).Error
}

func (r *sessionRepo) GetByID(ctx context.Context, id int64) (*biz.SessionRecord, error) {
	var m Session
	err := r.data.primaryDB().WithContext(ctx).Where("id = ?", id).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizSession(&m), nil
}

func (r *sessionRepo) GetByRefreshHash(ctx context.Context, hash string) (*biz.SessionRecord, error) {
	var m Session
	err := r.data.primaryDB().WithContext(ctx).Where("refresh_token_hash = ?", hash).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizSession(&m), nil
}

func toBizSession(m *Session) *biz.SessionRecord {
	if m == nil {
		return nil
	}
	out := &biz.SessionRecord{
		ID:               m.ID,
		UserID:           m.UserID,
		RefreshTokenHash: m.RefreshTokenHash,
		ExpiresAt:        m.ExpiresAt,
		RevokedAt:        m.RevokedAt,
		ReusedAt:         m.ReusedAt,
		CreatedAt:        m.CreatedAt,
	}
	if m.ParentTokenHash != nil {
		out.ParentTokenHash = *m.ParentTokenHash
	}
	if m.DeviceInfo != nil {
		out.DeviceInfo = *m.DeviceInfo
	}
	if m.DeviceKeyHash != nil {
		out.DeviceKeyHash = *m.DeviceKeyHash
	}
	return out
}

func (r *sessionRepo) ListRecentLoginDevices(ctx context.Context, userID int64, limit int) ([]biz.LoginDeviceRecord, error) {
	if limit <= 0 || limit > biz.RecentLoginDeviceLimit {
		limit = biz.RecentLoginDeviceLimit
	}
	var rows []UserLoginDevice
	if err := r.data.primaryDB().WithContext(ctx).
		Where("user_id = ?", userID).
		Order("last_login_at DESC, id DESC").
		Limit(limit).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]biz.LoginDeviceRecord, 0, len(rows))
	for _, row := range rows {
		item := biz.LoginDeviceRecord{
			ID: row.ID, UserID: row.UserID, DeviceKeyHash: row.DeviceKeyHash,
			UserAgent: row.UserAgent, FirstLoginAt: row.FirstLoginAt, LastLoginAt: row.LastLoginAt,
		}
		if row.ClientIP != nil {
			item.ClientIP = *row.ClientIP
		}
		out = append(out, item)
	}
	return out, nil
}

func (r *sessionRepo) Revoke(ctx context.Context, id int64, reason string) error {
	now := time.Now()
	return r.data.primaryDB().WithContext(ctx).Model(&Session{}).Where("id = ? AND revoked_at IS NULL", id).
		Update("revoked_at", now).Error
}

func (r *sessionRepo) RevokeAllForUser(ctx context.Context, userID int64) error {
	now := time.Now()
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAuthUserTx(tx, userID); err != nil {
			return err
		}
		return revokeAllSessionsTx(tx, userID, now)
	})
}

func (r *sessionRepo) RevokeAllExcept(ctx context.Context, userID int64, keepHash string) error {
	now := time.Now()
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAuthUserTx(tx, userID); err != nil {
			return err
		}
		db := tx.Model(&Session{}).Where("user_id = ? AND revoked_at IS NULL", userID)
		if keepHash != "" {
			db = db.Where("refresh_token_hash <> ?", keepHash)
		}
		return db.Update("revoked_at", now).Error
	})
}

func (r *sessionRepo) MarkReused(ctx context.Context, id int64) error {
	now := time.Now()
	return r.data.primaryDB().WithContext(ctx).Model(&Session{}).Where("id = ?", id).
		Update("reused_at", now).Error
}

// maskSecret renders the display prefix "sk-apg-abcd…wxyz" for a full secret.
func maskSecret(full string) string {
	if len(full) <= 12 {
		return full
	}
	return full[:11] + "…" + full[len(full)-4:]
}
