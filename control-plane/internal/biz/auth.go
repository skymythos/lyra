package biz

import (
	"context"
	"errors"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
	"github.com/apigo-labs/gateway-control-plane/pkg/jwt"
)

// User is the biz-layer view of an account.
type User struct {
	ID                int64
	Email             string
	Name              string
	AvatarURL         string
	Status            string
	Locale            string
	LocaleConfirmedAt *time.Time
	Timezone          string
	LastLoginAt       *time.Time
	PasswordChangedAt *time.Time
	Role              string
	AccessStatus      string
	JoinedAt          time.Time
	LastActiveAt      *time.Time
	RemovedAt         *time.Time
	AccountContact    string
	BillingContact    string
	IsProfileComplete bool
	HasPassword       bool

	// storedPasswordHash is populated only by AuthRepo.GetUserByID for the
	// in-process login comparison; it is never serialized to clients.
	storedPasswordHash string
}

// SetPasswordHash lets the data layer populate the hash for login comparison
// and derives the public login-method capability without exposing the hash.
func (u *User) SetPasswordHash(hash string) {
	u.storedPasswordHash = hash
	u.HasPassword = HasUsablePasswordHash(hash)
}

// HasUsablePasswordHash reports whether an account has a password credential.
func HasUsablePasswordHash(hash string) bool { return hash != "" }

// NewUserInput carries the fields needed to create a user account.
type NewUserInput struct {
	Email             string
	Name              string
	PasswordHash      string
	Locale            string
	LocaleConfirmedAt *time.Time
	Timezone          string
	Role              string
	AccessStatus      string
	// SpendLimitsProvided is true when the caller passed explicit spending
	// limits; when false the platform defaults apply. A nil limit means
	// "no limit" for that period.
	SpendLimitsProvided bool
	DayLimitUsdCents    *int64
	D7LimitUsdCents     *int64
	D30LimitUsdCents    *int64
}

// AuthRepo is the persistence port for auth/account.
type AuthRepo interface {
	CreateUser(ctx context.Context, in NewUserInput) (*User, error)
	BootstrapRequired(ctx context.Context) (bool, error)
	CreateBootstrapAdmin(ctx context.Context, in NewUserInput) (*User, error)
	GetUserByEmail(ctx context.Context, emailNormalized string) (*User, error)
	GetUserByID(ctx context.Context, id int64) (*User, error)
	UpdateUser(ctx context.Context, id int64, fields map[string]any) (*User, error)
	TouchLastLogin(ctx context.Context, id int64) error
	// UpdatePasswordHash bumps password_hash + password_changed_at.
	UpdatePasswordHash(ctx context.Context, userID int64, hash string) error
}

// ErrBootstrapUnavailable means the platform has already observed a user or
// completed its one-time administrator initialization.
var ErrBootstrapUnavailable = errors.New("administrator bootstrap is unavailable")

// RecentLoginDeviceLimit is the account-level retention and response cap for
// logical login devices.
const RecentLoginDeviceLimit = 5

// SessionRepo is the persistence port for refresh-token sessions.
type SessionRepo interface {
	// CreateRoot atomically persists a root Session, upserts its logical login
	// device, and retains only that user's latest five device records.
	CreateRoot(ctx context.Context, s *SessionRecord) error
	// Rotate atomically revokes one active session and creates its replacement.
	// It returns false when the old session was already revoked concurrently.
	Rotate(ctx context.Context, oldSessionID int64, replacement *SessionRecord) (bool, error)
	GetByID(ctx context.Context, id int64) (*SessionRecord, error)
	GetByRefreshHash(ctx context.Context, hash string) (*SessionRecord, error)
	Revoke(ctx context.Context, id int64, reason string) error
	RevokeAllForUser(ctx context.Context, userID int64) error
	// RevokeAllExcept revokes every non-revoked session for the user except
	// the one whose refresh hash matches keepHash (may be empty to skip).
	RevokeAllExcept(ctx context.Context, userID int64, keepHash string) error
	MarkReused(ctx context.Context, id int64) error
	ListRecentLoginDevices(ctx context.Context, userID int64, limit int) ([]LoginDeviceRecord, error)
}

// SessionRecord is a refresh-token session row.
type SessionRecord struct {
	ID               int64
	UserID           int64
	RefreshTokenHash string
	ParentTokenHash  string
	DeviceInfo       string
	DeviceKeyHash    string
	ClientIP         string
	ExpiresAt        time.Time
	RevokedAt        *time.Time
	ReusedAt         *time.Time
	CreatedAt        time.Time
}

// LoginDeviceRecord is the persisted account-level login-device snapshot.
// Raw identity material stays inside the biz/data boundary and is never
// returned directly by the public API.
type LoginDeviceRecord struct {
	ID            int64
	UserID        int64
	DeviceKeyHash string
	UserAgent     string
	ClientIP      string
	FirstLoginAt  time.Time
	LastLoginAt   time.Time
	IsCurrent     bool
}

// TokenPair is the JWT access/refresh pair plus the resolved user.
type TokenPair struct {
	AccessToken             string
	RefreshToken            string
	RefreshExpiresAt        time.Time
	RefreshCookiePersistent bool
	ExpiresIn               int64
	User                    *User
}

// AuthUsecase implements password login, refresh rotation, logout, and profile management.
type AuthUsecase struct {
	repo        AuthRepo
	sessions    SessionRepo
	loginAccess *LoginAccessPolicy
	auth        *conf.Auth
	log         *log.Helper
}

// NewAuthUsecase constructs the auth usecase.
func NewAuthUsecase(
	repo AuthRepo,
	sessions SessionRepo,
	loginAccess *LoginAccessPolicy,
	auth *conf.Auth,
	logger log.Logger,
) *AuthUsecase {
	return &AuthUsecase{
		repo: repo, sessions: sessions, loginAccess: loginAccess,
		auth: auth, log: log.NewHelper(logger),
	}
}

// AssertLoginAllowed is shared by every authentication flow before it creates
// an account, consumes a one-time credential, or issues a new login Session.
func (uc *AuthUsecase) AssertLoginAllowed(email string) error {
	if uc == nil {
		return nil
	}
	return uc.loginAccess.AssertAllowed(email)
}

var (
	emailRe  = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	digitRe  = regexp.MustCompile(`[0-9]`)
	letterRe = regexp.MustCompile(`[A-Za-z]`)
)

// NormalizeEmail trims and lowercases an email for uniqueness comparison.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// validatePassword enforces §1.1: 8-128 chars, at least 1 letter and 1 digit.
func validatePassword(pw string) *apierr.AppError {
	failed := []string{}
	if len(pw) < 8 || len(pw) > 128 {
		failed = append(failed, "length")
	}
	if !digitRe.MatchString(pw) {
		failed = append(failed, "need_digit")
	}
	if !letterRe.MatchString(pw) {
		failed = append(failed, "need_letter")
	}
	if len(failed) > 0 {
		return apierr.New(apierr.WeakPassword, "password does not meet strength requirements").
			WithDetails(map[string]any{"failed_rules": failed})
	}
	return nil
}

// BootstrapInput is the one-time administrator setup request. It intentionally
// excludes verification codes and device metadata because setup creates no
// authenticated session.
type BootstrapInput struct {
	Name     string
	Email    string
	Password string
	Locale   string
	Timezone string
}

const (
	UserLocaleChinese = "zh-CN"
	UserLocaleEnglish = "en-US"
)

func resolveNewUserLocale(value string) (string, *time.Time, error) {
	locale := strings.TrimSpace(value)
	if locale == "" {
		return UserLocaleChinese, nil, nil
	}
	if locale != UserLocaleChinese && locale != UserLocaleEnglish {
		return "", nil, apierr.New(apierr.ValidationFailed, "locale must be zh-CN or en-US")
	}
	now := time.Now().UTC()
	return locale, &now, nil
}

// BootstrapRequired reports whether one-time administrator setup is available.
func (uc *AuthUsecase) BootstrapRequired(ctx context.Context) (bool, error) {
	return uc.repo.BootstrapRequired(ctx)
}

// BootstrapAdmin creates the first platform administrator without issuing a
// session or requiring an email verification code.
func (uc *AuthUsecase) BootstrapAdmin(ctx context.Context, in BootstrapInput) error {
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 64 {
		return apierr.New(apierr.ValidationFailed, "name must be 1-64 characters")
	}
	email := NormalizeEmail(in.Email)
	if !emailRe.MatchString(email) {
		return apierr.New(apierr.ValidationFailed, "invalid email")
	}
	if perr := validatePassword(in.Password); perr != nil {
		return perr
	}
	locale, localeConfirmedAt, err := resolveNewUserLocale(in.Locale)
	if err != nil {
		return err
	}
	hash, err := crypto.HashPassword(in.Password)
	if err != nil {
		return apierr.New(apierr.InternalError, "hash password").WithCause(err)
	}
	_, err = uc.repo.CreateBootstrapAdmin(ctx, NewUserInput{
		Email: email, Name: name, PasswordHash: hash, Locale: locale,
		LocaleConfirmedAt: localeConfirmedAt, Timezone: PlatformTimezoneOrDefault(in.Timezone),
	})
	if errors.Is(err, ErrBootstrapUnavailable) {
		return apierr.New(apierr.BootstrapCompleted, "administrator bootstrap is no longer available").WithCause(err)
	}
	return err
}

type DeviceMetadata struct {
	UserAgent     string
	DeviceKeyHash string
	ClientIP      string
}

// LoginInput is the login request (§1.2).
type LoginInput struct {
	Email    string
	Password string
	Remember bool
	Device   DeviceMetadata
}

// Login authenticates and issues a token pair (§1.2).
func (uc *AuthUsecase) Login(ctx context.Context, in LoginInput) (*TokenPair, error) {
	email := NormalizeEmail(in.Email)
	user, err := uc.repo.GetUserByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, apierr.New(apierr.InvalidCredentials, "invalid email or password")
	}
	if user.Status == "closed" || user.Status == "closing" {
		return nil, apierr.New(apierr.AccountClosed, "account is closed; contact support")
	}
	if user.AccessStatus != AccessActive || user.RemovedAt != nil {
		return nil, apierr.New(apierr.AccountSuspended, "account access is suspended")
	}
	if !crypto.CheckPassword(in.Password, user.passwordHash()) {
		return nil, apierr.New(apierr.InvalidCredentials, "invalid email or password")
	}
	if err := uc.AssertLoginAllowed(user.Email); err != nil {
		return nil, err
	}
	_ = uc.repo.TouchLastLogin(ctx, user.ID)
	pair, err := uc.issueTokenPair(ctx, user, in.Remember, in.Device)
	if err != nil {
		return nil, err
	}
	return pair, nil
}

// passwordHash exposes the stored hash for the in-process login comparison.
func (u *User) passwordHash() string { return u.storedPasswordHash }

// Refresh rotates a refresh token (§1.3). Reusing an already-rotated token is
// treated as a leak: all sessions for the user are revoked.
func (uc *AuthUsecase) Refresh(ctx context.Context, refreshToken string, metadata DeviceMetadata) (*TokenPair, error) {
	hash := crypto.HashSHA256(refreshToken)
	sess, err := uc.sessions.GetByRefreshHash(ctx, hash)
	if err != nil {
		return nil, err
	}
	if sess == nil {
		return nil, apierr.New(apierr.InvalidToken, "invalid refresh token")
	}
	if sess.RevokedAt != nil {
		// Token was already rotated/revoked → reuse detected: revoke everything.
		_ = uc.sessions.MarkReused(ctx, sess.ID)
		_ = uc.sessions.RevokeAllForUser(ctx, sess.UserID)
		return nil, apierr.New(apierr.InvalidToken, "refresh token reuse detected")
	}
	if time.Now().After(sess.ExpiresAt) {
		return nil, apierr.New(apierr.InvalidToken, "refresh token expired")
	}
	user, err := uc.repo.GetUserByID(ctx, sess.UserID)
	if err != nil {
		return nil, err
	}
	if user == nil || user.Status != "active" || user.AccessStatus != AccessActive || user.RemovedAt != nil {
		return nil, apierr.New(apierr.InvalidToken, "user not found")
	}
	// Prepare the replacement first, then atomically revoke-and-create. A
	// concurrent rotation loses the CAS and is treated as token reuse.
	metadata.DeviceKeyHash = sess.DeviceKeyHash
	pair, replacement, err := uc.prepareTokenPair(user, metadata, sess.ExpiresAt, hash)
	if err != nil {
		return nil, err
	}
	rotated, err := uc.sessions.Rotate(ctx, sess.ID, replacement)
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "rotate session").WithCause(err)
	}
	if !rotated {
		_ = uc.sessions.MarkReused(ctx, sess.ID)
		_ = uc.sessions.RevokeAllForUser(ctx, sess.UserID)
		return nil, apierr.New(apierr.InvalidToken, "refresh token reuse detected")
	}
	pair.User = nil // refresh does not re-return the user profile
	return pair, nil
}

// Logout revokes the session bound to the given refresh token. Always succeeds
// from the caller's perspective (§1.4).
func (uc *AuthUsecase) Logout(ctx context.Context, refreshToken string) error {
	if refreshToken == "" {
		return nil
	}
	hash := crypto.HashSHA256(refreshToken)
	sess, err := uc.sessions.GetByRefreshHash(ctx, hash)
	if err != nil || sess == nil {
		return nil
	}
	_ = uc.sessions.Revoke(ctx, sess.ID, "logout")
	return nil
}

// RecentLoginDevices returns the latest five logical devices for one account
// and marks the device associated with the current JWT-bound Session.
func (uc *AuthUsecase) RecentLoginDevices(ctx context.Context, userID, currentSessionID int64) ([]LoginDeviceRecord, error) {
	current, err := uc.sessions.GetByID(ctx, currentSessionID)
	if err != nil {
		return nil, err
	}
	if current == nil || current.UserID != userID {
		return nil, apierr.New(apierr.InvalidToken, "invalid session")
	}
	devices, err := uc.sessions.ListRecentLoginDevices(ctx, userID, RecentLoginDeviceLimit)
	if err != nil {
		return nil, err
	}
	for i := range devices {
		devices[i].IsCurrent = current.DeviceKeyHash != "" && devices[i].DeviceKeyHash == current.DeviceKeyHash
	}
	return devices, nil
}

// issueTokenPair signs a short-lived JWT access token, mints an opaque refresh
// token (rt_<random>), and persists the refresh session (hashed). remember is
// intentionally limited to refresh-session lifetime and never extends access.
func (uc *AuthUsecase) issueTokenPair(ctx context.Context, user *User, remember bool, metadata DeviceMetadata) (*TokenPair, error) {
	pair, session, err := uc.prepareIssuedTokenPair(user, remember, metadata)
	if err != nil {
		return nil, err
	}
	if err := uc.sessions.CreateRoot(ctx, session); err != nil {
		return nil, apierr.New(apierr.InternalError, "create session").WithCause(err)
	}
	return pair, nil
}

func (uc *AuthUsecase) prepareIssuedTokenPair(user *User, remember bool, metadata DeviceMetadata) (*TokenPair, *SessionRecord, error) {
	refreshTTL := 24 * time.Hour
	if remember {
		refreshTTL = time.Duration(refreshDaysOrDefault(uc.auth.RefreshExpireDays)) * 24 * time.Hour
	}
	pair, session, err := uc.prepareTokenPair(user, metadata, time.Now().Add(refreshTTL), "")
	if pair != nil {
		pair.RefreshCookiePersistent = remember
	}
	return pair, session, err
}

func (uc *AuthUsecase) prepareTokenPair(user *User, metadata DeviceMetadata, refreshExpiresAt time.Time, parentTokenHash string) (*TokenPair, *SessionRecord, error) {
	userUID := idcodec.Encode(idcodec.PrefixUser, user.ID)
	sessionID := idcodec.New()
	if metadata.DeviceKeyHash == "" {
		metadata.DeviceKeyHash = crypto.HashSHA256("session:" + strconv.FormatInt(sessionID, 10))
	}

	accessToken, expiresIn, err := jwt.GenerateSessionAccessToken(
		uc.auth.JWTSecret, userUID, "", user.Role, "", strconv.FormatInt(sessionID, 10), accessTokenTTL(uc.auth),
	)
	if err != nil {
		return nil, nil, apierr.New(apierr.InternalError, "generate token").WithCause(err)
	}

	rawRefresh, err := crypto.GenerateRandomToken(32)
	if err != nil {
		return nil, nil, apierr.New(apierr.InternalError, "generate refresh token").WithCause(err)
	}
	refreshToken := "rt_" + rawRefresh

	refreshHash := crypto.HashSHA256(refreshToken)
	session := &SessionRecord{
		ID:               sessionID,
		UserID:           user.ID,
		RefreshTokenHash: refreshHash,
		ParentTokenHash:  parentTokenHash,
		DeviceInfo:       metadata.UserAgent,
		DeviceKeyHash:    metadata.DeviceKeyHash,
		ClientIP:         metadata.ClientIP,
		ExpiresAt:        refreshExpiresAt,
		CreatedAt:        time.Now(),
	}

	return &TokenPair{
		AccessToken:      accessToken,
		RefreshToken:     refreshToken,
		RefreshExpiresAt: refreshExpiresAt,
		ExpiresIn:        expiresIn,
		User:             user,
	}, session, nil
}

func accessTokenTTL(auth *conf.Auth) time.Duration {
	if auth != nil && auth.JWTExpireMinutes > 0 {
		return time.Duration(auth.JWTExpireMinutes) * time.Minute
	}
	return 30 * time.Minute
}

func refreshDaysOrDefault(d int) int {
	if d <= 0 {
		return 7
	}
	return d
}

// ValidateAccessSession enforces immediate access-token revocation by binding
// every JWT to the persisted refresh session named by its jti claim.
func (uc *AuthUsecase) ValidateAccessSession(ctx context.Context, claims *jwt.Claims) error {
	if claims == nil || claims.ID == "" || claims.IssuedAt == nil {
		return apierr.New(apierr.InvalidToken, "access token is not session-bound")
	}
	sessionID, err := strconv.ParseInt(claims.ID, 10, 64)
	if err != nil || sessionID <= 0 {
		return apierr.New(apierr.InvalidToken, "invalid access token session")
	}
	userID, err := idcodec.Decode(idcodec.PrefixUser, claims.UserID)
	if err != nil {
		return apierr.New(apierr.InvalidToken, "invalid access token subject")
	}
	sess, err := uc.sessions.GetByID(ctx, sessionID)
	if err != nil {
		return err
	}
	if sess == nil || sess.UserID != userID || sess.RevokedAt != nil || !time.Now().Before(sess.ExpiresAt) {
		return apierr.New(apierr.InvalidToken, "access token session is inactive")
	}
	user, err := uc.repo.GetUserByID(ctx, userID)
	if err != nil {
		return err
	}
	if user == nil || user.Status != "active" || user.AccessStatus != AccessActive || user.RemovedAt != nil {
		return apierr.New(apierr.InvalidToken, "access token user is inactive")
	}
	if user.PasswordChangedAt != nil && claims.IssuedAt.Unix() < user.PasswordChangedAt.Unix() {
		return apierr.New(apierr.InvalidToken, "access token predates password change")
	}
	return nil
}

// GetProfile returns the full account profile for account/me (§1.10).
func (uc *AuthUsecase) GetProfile(ctx context.Context, userID int64) (*User, error) {
	user, err := uc.repo.GetUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "user not found")
	}
	return user, nil
}

// UpdateProfileInput is the account/update request (§1.11).
type UpdateProfileInput struct {
	Name           *string
	AccountContact *string
	BillingContact *string
}

// UpdateProfile updates mutable profile fields (§1.11).
func (uc *AuthUsecase) UpdateProfile(ctx context.Context, userID int64, in UpdateProfileInput) (*User, error) {
	fields := map[string]any{}
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" || len(n) > 64 {
			return nil, apierr.New(apierr.ValidationFailed, "name must be 1-64 characters")
		}
		fields["name"] = n
	}
	if in.AccountContact != nil {
		fields["account_contact"] = strings.TrimSpace(*in.AccountContact)
	}
	if in.BillingContact != nil {
		fields["billing_contact"] = strings.TrimSpace(*in.BillingContact)
	}
	if len(fields) == 0 {
		return uc.GetProfile(ctx, userID)
	}
	return uc.repo.UpdateUser(ctx, userID, fields)
}

// ChangeEmail verifies the current password and moves the account to a new
// email address. Existing sessions stay valid: access tokens identify the
// account by user ID, and the next login uses the new address.
func (uc *AuthUsecase) ChangeEmail(ctx context.Context, userID int64, email, current string) (*User, error) {
	if strings.TrimSpace(current) == "" {
		return nil, apierr.New(apierr.ValidationFailed, "current password is required")
	}
	normalized := NormalizeEmail(email)
	parsed, parseErr := mail.ParseAddress(normalized)
	if parseErr != nil || parsed.Address != normalized {
		return nil, apierr.New(apierr.ValidationFailed, "invalid email")
	}
	user, err := uc.repo.GetUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "user not found")
	}
	if !crypto.CheckPassword(current, user.passwordHash()) {
		return nil, apierr.New(apierr.InvalidCredentials, "current password is incorrect")
	}
	if normalized == NormalizeEmail(user.Email) {
		return nil, apierr.New(apierr.ValidationFailed, "new email must differ from current")
	}
	return uc.repo.UpdateUser(ctx, userID, map[string]any{
		"email":            normalized,
		"email_normalized": normalized,
	})
}

// UpdateLocale persists an explicit user-selected interface and communication
// language. It is intentionally separate from browser language detection and
// marks legacy default values as confirmed only after an explicit choice.
func (uc *AuthUsecase) UpdateLocale(ctx context.Context, userID int64, locale string) (*User, error) {
	resolved, confirmedAt, err := resolveNewUserLocale(locale)
	if err != nil || confirmedAt == nil {
		if err != nil {
			return nil, err
		}
		return nil, apierr.New(apierr.ValidationFailed, "locale is required")
	}
	return uc.repo.UpdateUser(ctx, userID, map[string]any{
		"locale":              resolved,
		"locale_confirmed_at": *confirmedAt,
	})
}

// --- §1.9 ChangePassword -----------------------------------------------------

// ChangePassword verifies the current password and sets a new one. The data
// transaction also revokes all sessions.
func (uc *AuthUsecase) ChangePassword(ctx context.Context, userID int64, current, next, _ string) (time.Time, error) {
	if current == next {
		return time.Time{}, apierr.New(apierr.ValidationFailed, "new password must differ from current")
	}
	if perr := validatePassword(next); perr != nil {
		return time.Time{}, perr
	}
	user, err := uc.repo.GetUserByID(ctx, userID)
	if err != nil {
		return time.Time{}, err
	}
	if user == nil {
		return time.Time{}, apierr.New(apierr.ResourceNotFound, "user not found")
	}
	if !crypto.CheckPassword(current, user.passwordHash()) {
		return time.Time{}, apierr.New(apierr.InvalidCredentials, "current password is incorrect")
	}
	hash, err := crypto.HashPassword(next)
	if err != nil {
		return time.Time{}, apierr.New(apierr.InternalError, "hash password").WithCause(err)
	}
	if err := uc.repo.UpdatePasswordHash(ctx, userID, hash); err != nil {
		return time.Time{}, err
	}
	return time.Now(), nil
}
