package biz

import (
	"context"
	"crypto/rand"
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
	ID                 int64
	Email              string
	Name               string
	AvatarURL          string
	Status             string
	Locale             string
	LocaleConfirmedAt  *time.Time
	Timezone           string
	LastLoginAt        *time.Time
	PasswordChangedAt  *time.Time
	DefaultWorkspaceID int64
	AccountContact     string
	BillingContact     string
	IsProfileComplete  bool
	HasPassword        bool
	MFAEnabled         bool
	MFARecoveryCodes   int
	OAuthBindings      []OAuthBinding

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

// HasUsablePasswordHash centralizes the legacy OAuth-only sentinel semantics.
// Persistence adapters may use it while holding a row lock, but the business
// meaning remains owned here.
func HasUsablePasswordHash(hash string) bool { return hash != "" && hash != oauthOnlyPasswordHash }

// OAuthBinding is a bound third-party identity.
type OAuthBinding struct {
	Provider              string
	ProviderEmail         string
	ProviderEmailVerified bool
	BoundAt               time.Time
}

// NewUserInput carries the fields needed to create a user + seed workspace.
type NewUserInput struct {
	Email             string
	Name              string
	PasswordHash      string
	Locale            string
	LocaleConfirmedAt *time.Time
	Timezone          string
	Registration      RegistrationSource
}

// SeedResult is returned when a new account is provisioned: the user plus the
// personal workspace/member/wallet/default key seeded alongside it.
type SeedResult struct {
	User               *User
	DefaultWorkspaceID int64
}

// AuthRepo is the persistence port for auth/account.
type AuthRepo interface {
	// CreateUserWithWorkspace atomically creates the user, a personal
	// workspace, its owner member row, a wallet, and (optionally) a default
	// API key. Returns the created user with DefaultWorkspaceID set.
	CreateUserWithWorkspace(ctx context.Context, in NewUserInput) (*User, error)
	GetUserByEmail(ctx context.Context, emailNormalized string) (*User, error)
	GetUserByID(ctx context.Context, id int64) (*User, error)
	UpdateUser(ctx context.Context, id int64, fields map[string]any) (*User, error)
	TouchLastLogin(ctx context.Context, id int64) error
	// UpdatePasswordHash bumps password_hash + password_changed_at.
	UpdatePasswordHash(ctx context.Context, userID int64, hash string) error
	// SetStatus flips users.status (e.g. 'closing' during cool-down).
	SetStatus(ctx context.Context, userID int64, status string) error
}

// PasswordResetRepo persists one-time reset tokens (§1.7 / §1.8).
type PasswordResetRepo interface {
	// Issue invalidates prior unused tokens, creates the new one, and enqueues its
	// email in the same transaction, so only a deliverable latest token is valid.
	Issue(ctx context.Context, tokenHash string, userID int64, expiresAt time.Time, mail MailIntent, dedupeKey string, cooldown time.Duration) (issued bool, err error)
	// ResetPassword atomically validates the token, updates the password, and
	// marks every outstanding reset token for the user used.
	ResetPassword(ctx context.Context, tokenHash, passwordHash string) (userID int64, ok bool, err error)
}

// EmailCodeRepo stores short-lived email verification codes isolated by scene.
// Backed by Redis. Codes are single-use and expire after a TTL.
type EmailCodeRepo interface {
	// Save stores the code for (scene,email), replacing any prior code, with TTL.
	Save(ctx context.Context, scene, email, code string, ttl time.Duration) error
	// Verify returns true when code matches the stored one; on success the code
	// is consumed. Bounded verify attempts invalidate the code.
	Verify(ctx context.Context, scene, email, code string) (bool, error)
	// Cooldown returns true when a fresh send is allowed (and records the send
	// window); false while a previous send is still cooling down.
	Cooldown(ctx context.Context, scene, email string, window time.Duration) (bool, error)
	// Cancel removes an undelivered code and its attempt/cooldown state only when
	// expectedCode is still current, so it cannot erase a newer issuance.
	Cancel(ctx context.Context, scene, email, expectedCode string) error
}

// ClosureRepo persists account closure requests (§1.12).
type ClosureRepo interface {
	Create(ctx context.Context, req *ClosureRequest) error
	GetPendingByUser(ctx context.Context, userID int64) (*ClosureRequest, error)
}

// ClosureRequest is a pending account-closure record.
type ClosureRequest struct {
	ID              int64
	UserID          int64
	Status          string
	Reason          string
	RequestedAt     time.Time
	CancelableUntil time.Time
}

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
	MFAAuthenticated bool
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

// AuthUsecase implements registration, login, refresh rotation, and logout.
type AuthUsecase struct {
	repo         AuthRepo
	sessions     SessionRepo
	resets       PasswordResetRepo
	closures     ClosureRepo
	codes        EmailCodeRepo
	verifyMailer VerificationMailer
	provisioner  *StripeCustomerProvisioner
	loginAccess  *LoginAccessPolicy
	mfa          MFARepo
	auth         *conf.Auth
	log          *log.Helper
}

// VerificationMailer sends registration verification-code emails. A nil mailer
// degrades to a log-only side effect (dev mode: the code is printed).
type VerificationMailer interface {
	SendRegisterCode(ctx context.Context, email, code, timezone string, ttl time.Duration) error
	SendEnterpriseCode(ctx context.Context, email, code, timezone string) error
}

// NewAuthUsecase constructs the auth usecase.
func NewAuthUsecase(
	repo AuthRepo,
	sessions SessionRepo,
	resets PasswordResetRepo,
	closures ClosureRepo,
	codes EmailCodeRepo,
	verifyMailer VerificationMailer,
	provisioner *StripeCustomerProvisioner,
	loginAccess *LoginAccessPolicy,
	mfa MFARepo,
	auth *conf.Auth,
	logger log.Logger,
) *AuthUsecase {
	return &AuthUsecase{
		repo:         repo,
		sessions:     sessions,
		resets:       resets,
		closures:     closures,
		codes:        codes,
		verifyMailer: verifyMailer,
		provisioner:  provisioner,
		loginAccess:  loginAccess,
		mfa:          mfa,
		auth:         auth,
		log:          log.NewHelper(logger),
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

// Registration verification-code parameters.
const (
	registerCodeScene       = "register"
	enterpriseCodeScene     = "enterprise_activate"
	DefaultRegisterCodeTTL  = 30 * time.Minute
	EnterpriseCodeTTL       = 10 * time.Minute
	EmailCodeCooldown       = 60 * time.Second
	emailCodeLength         = 6
	EnterpriseCodeExpiresIn = int64(EnterpriseCodeTTL / time.Second)
	EmailCodeResendAfter    = int64(EmailCodeCooldown / time.Second)
)

// generateNumericCode returns an n-digit numeric code from a CSPRNG.
func generateNumericCode(n int) (string, error) {
	const digits = "0123456789"
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = digits[int(b[i])%len(digits)]
	}
	return string(b), nil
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

// RegisterInput is the register request (§1.1).
type RegisterInput struct {
	Name       string
	Email      string
	Password   string
	Code       string
	AgreeTerms bool
	Locale     string
	Timezone   string
	Device     DeviceMetadata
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

// SendRegisterCode issues a fresh email verification code for registration and
// delivers it via the verification mailer (dev: logged). Coalesced by a 60s
// cooldown per email.
func (uc *AuthUsecase) SendRegisterCode(ctx context.Context, email, timezone string, ttl time.Duration) error {
	if ttl <= 0 {
		ttl = DefaultRegisterCodeTTL
	}
	return uc.sendEmailCode(ctx, registerCodeScene, email, ttl, func(ctx context.Context, email, code string) error {
		return uc.verifyMailer.SendRegisterCode(ctx, email, code, NormalizeMailTimezone(timezone), ttl)
	})
}

// SendEnterpriseCode issues an email code scoped only to enterprise activation.
func (uc *AuthUsecase) SendEnterpriseCode(ctx context.Context, email, timezone string) error {
	return uc.sendEmailCode(ctx, enterpriseCodeScene, email, EnterpriseCodeTTL, func(ctx context.Context, email, code string) error {
		return uc.verifyMailer.SendEnterpriseCode(ctx, email, code, NormalizeMailTimezone(timezone))
	})
}

// NormalizeMailTimezone accepts untrusted browser presentation metadata. It is
// deliberately fail-open to UTC because an invalid timezone must not prevent a
// security email from being delivered.
func NormalizeMailTimezone(value string) string {
	timezone := strings.TrimSpace(value)
	if timezone == "" || timezone == "Local" {
		return "UTC"
	}
	if _, err := time.LoadLocation(timezone); err != nil {
		return "UTC"
	}
	return timezone
}

func (uc *AuthUsecase) sendEmailCode(
	ctx context.Context,
	scene string,
	email string,
	ttl time.Duration,
	send func(context.Context, string, string) error,
) error {
	email = NormalizeEmail(email)
	if !emailRe.MatchString(email) {
		return apierr.New(apierr.ValidationFailed, "invalid email")
	}
	if err := uc.AssertLoginAllowed(email); err != nil {
		return err
	}
	ok, err := uc.codes.Cooldown(ctx, scene, email, EmailCodeCooldown)
	if err != nil {
		return err
	}
	if !ok {
		return apierr.New(apierr.RateLimited, "please wait before requesting another code")
	}
	code, err := generateNumericCode(emailCodeLength)
	if err != nil {
		return apierr.New(apierr.InternalError, "generate verification code").WithCause(err)
	}
	if uc.verifyMailer != nil {
		if err := send(ctx, email, code); err != nil {
			if cancelErr := uc.codes.Cancel(ctx, scene, email, code); cancelErr != nil {
				uc.log.Errorw("msg", "release undelivered email code cooldown failed", "scene", scene, "email", email, "err", cancelErr)
			}
			return err
		}
	} else {
		// Log-only development delivery is synchronous, so the code becomes
		// usable immediately. Asynchronous mail activates it after delivery.
		if err := uc.codes.Save(ctx, scene, email, code, ttl); err != nil {
			return err
		}
		uc.log.Infow("msg", "email code issued (no mailer configured)", "scene", scene, "email", email, "code", code)
	}
	return nil
}

// Register creates a new account and issues a token pair (§1.1).
func (uc *AuthUsecase) Register(ctx context.Context, in RegisterInput) (*TokenPair, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 64 {
		return nil, apierr.New(apierr.ValidationFailed, "name must be 1-64 characters")
	}
	if !in.AgreeTerms {
		return nil, apierr.New(apierr.ValidationFailed, "must agree to terms")
	}
	email := NormalizeEmail(in.Email)
	if !emailRe.MatchString(email) {
		return nil, apierr.New(apierr.ValidationFailed, "invalid email")
	}
	if perr := validatePassword(in.Password); perr != nil {
		return nil, perr
	}
	locale, localeConfirmedAt, err := resolveNewUserLocale(in.Locale)
	if err != nil {
		return nil, err
	}
	if err := uc.AssertLoginAllowed(email); err != nil {
		return nil, err
	}

	if existing, err := uc.repo.GetUserByEmail(ctx, email); err != nil {
		return nil, err
	} else if existing != nil {
		return nil, apierr.New(apierr.EmailAlreadyExists, "email already registered")
	}

	// Email verification is mandatory: the caller must present a valid code.
	if strings.TrimSpace(in.Code) == "" {
		return nil, apierr.New(apierr.VerificationCodeInvalid, "verification code required")
	}
	ok, err := uc.codes.Verify(ctx, registerCodeScene, email, strings.TrimSpace(in.Code))
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, apierr.New(apierr.VerificationCodeInvalid, "verification code invalid or expired")
	}

	hash, err := crypto.HashPassword(in.Password)
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "hash password").WithCause(err)
	}

	tz := WorkspaceTimezoneOrDefault(in.Timezone)

	user, err := uc.repo.CreateUserWithWorkspace(ctx, NewUserInput{
		Email:             email,
		Name:              name,
		PasswordHash:      hash,
		Locale:            locale,
		LocaleConfirmedAt: localeConfirmedAt,
		Timezone:          tz,
		Registration:      RegistrationSource{Channel: RegistrationChannelPassword},
	})
	if err != nil {
		return nil, err
	}
	// Best-effort: ensure a Stripe customer exists for the newly-created
	// personal workspace. Failure never blocks registration — backfill worker
	// retries later. See internal/biz/stripe_customer_provisioner.go.
	_ = uc.provisioner.Ensure(ctx, user.DefaultWorkspaceID, user.Email, "个人空间", "personal")
	return uc.issueTokenPair(ctx, user, true, in.Device)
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
func (uc *AuthUsecase) Login(ctx context.Context, in LoginInput) (*AuthenticationResult, error) {
	email := NormalizeEmail(in.Email)
	user, err := uc.repo.GetUserByEmail(ctx, email)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, apierr.New(apierr.InvalidCredentials, "invalid email or password")
	}
	if user.Status == "closed" || user.Status == "closing" {
		return nil, apierr.New(apierr.PermissionDenied, "account is closed; contact support")
	}
	if !crypto.CheckPassword(in.Password, user.passwordHash()) {
		return nil, apierr.New(apierr.InvalidCredentials, "invalid email or password")
	}
	if err := uc.AssertLoginAllowed(user.Email); err != nil {
		return nil, err
	}
	factor, err := uc.activeMFAFactor(ctx, user.ID)
	if err != nil {
		return nil, err
	}
	if factor != nil {
		return uc.createMFAChallenge(ctx, user, in.Remember, in.Device)
	}
	_ = uc.repo.TouchLastLogin(ctx, user.ID)
	pair, err := uc.issueTokenPair(ctx, user, in.Remember, in.Device)
	if err != nil {
		return nil, err
	}
	return authenticatedResult(pair), nil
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
	if user == nil {
		return nil, apierr.New(apierr.InvalidToken, "user not found")
	}
	// Prepare the replacement first, then atomically revoke-and-create. A
	// concurrent rotation loses the CAS and is treated as token reuse.
	metadata.DeviceKeyHash = sess.DeviceKeyHash
	pair, replacement, err := uc.prepareTokenPair(user, metadata, sess.ExpiresAt, hash)
	if err != nil {
		return nil, err
	}
	replacement.MFAAuthenticated = sess.MFAAuthenticated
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
	wsUID := idcodec.Encode(idcodec.PrefixWorkspace, user.DefaultWorkspaceID)
	userUID := idcodec.Encode(idcodec.PrefixUser, user.ID)
	sessionID := idcodec.New()
	if metadata.DeviceKeyHash == "" {
		metadata.DeviceKeyHash = crypto.HashSHA256("session:" + strconv.FormatInt(sessionID, 10))
	}

	accessToken, expiresIn, err := jwt.GenerateSessionAccessToken(
		uc.auth.JWTSecret, userUID, wsUID, "owner", "", strconv.FormatInt(sessionID, 10), accessTokenTTL(uc.auth),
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
	if user == nil || user.Status != "active" {
		return apierr.New(apierr.InvalidToken, "access token user is inactive")
	}
	if user.PasswordChangedAt != nil && claims.IssuedAt.Unix() < user.PasswordChangedAt.Unix() {
		return apierr.New(apierr.InvalidToken, "access token predates password change")
	}
	if factor, factorErr := uc.activeMFAFactor(ctx, userID); factorErr != nil {
		return factorErr
	} else if factor != nil && !sess.MFAAuthenticated {
		return apierr.New(apierr.InvalidToken, "access token session lacks mfa assurance")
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
	if uc.mfa != nil {
		factor, factorErr := uc.mfa.GetActiveFactor(ctx, userID)
		if factorErr != nil {
			return nil, factorErr
		}
		user.MFAEnabled = factor != nil
		if factor != nil {
			remaining, remainingErr := uc.mfa.RecoveryCodesRemaining(ctx, userID)
			if remainingErr != nil {
				return nil, remainingErr
			}
			user.MFARecoveryCodes = remaining
		}
	}
	return user, nil
}

// UpdateProfileInput is the account/update request (§1.11).
type UpdateProfileInput struct {
	Name               *string
	AccountContact     *string
	BillingContact     *string
	DefaultWorkspaceID *int64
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
	if in.DefaultWorkspaceID != nil {
		fields["default_workspace_id"] = *in.DefaultWorkspaceID
	}
	if len(fields) == 0 {
		return uc.GetProfile(ctx, userID)
	}
	return uc.repo.UpdateUser(ctx, userID, fields)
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

// --- §1.7 ForgotPassword -----------------------------------------------------

// PasswordResetTokenTTL is the one-time-use window for password reset tokens.
const PasswordResetTokenTTL = 30 * time.Minute

const MailKindPasswordReset = "auth.password_reset"

// resetDedupeWindow throttles reset emails to at most one per 5 min per email (§1.7).
const resetDedupeWindow = 5 * time.Minute

// ForgotPassword issues a password-reset token and emails it. Returns silently
// on unknown emails (no user enumeration).
func (uc *AuthUsecase) ForgotPassword(ctx context.Context, email string) error {
	email = NormalizeEmail(email)
	if email == "" {
		return nil
	}
	user, err := uc.repo.GetUserByEmail(ctx, email)
	if err != nil {
		return err
	}
	if user == nil {
		return nil // don't reveal that the email is unknown
	}
	rawToken, err := crypto.GenerateRandomToken(32)
	if err != nil {
		return apierr.New(apierr.InternalError, "generate reset token").WithCause(err)
	}
	token := "rst_" + rawToken
	expiresAt := time.Now().Add(PasswordResetTokenTTL)
	mail := MailIntent{
		Kind: MailKindPasswordReset, To: email, ExpiresAt: expiresAt, Timezone: NormalizeMailTimezone(user.Timezone), Vars: map[string]string{"token": token},
	}
	issued, err := uc.resets.Issue(ctx, crypto.HashSHA256(token), user.ID, expiresAt, mail, "password_reset:"+email, resetDedupeWindow)
	if err != nil {
		// Keep the public response enumeration-safe. Issue rolls back token
		// invalidation and cooldown when the mail outbox row cannot be persisted.
		uc.log.Errorw("msg", "issue password reset failed", "err", err)
	}
	_ = issued // cooldown coalescing is intentionally indistinguishable
	return nil
}

// RequestPasswordSetup sends the existing one-time password-reset flow to the
// authenticated OAuth-only account's primary email. The caller cannot choose a
// different mailbox and possession of an access JWT alone cannot set a password.
func (uc *AuthUsecase) RequestPasswordSetup(ctx context.Context, userID int64) error {
	user, err := uc.repo.GetUserByID(ctx, userID)
	if err != nil {
		return err
	}
	if user == nil {
		return apierr.New(apierr.ResourceNotFound, "user not found")
	}
	if user.HasPassword {
		return apierr.New(apierr.Conflict, "account already has a password")
	}
	return uc.ForgotPassword(ctx, user.Email)
}

// --- §1.8 ResetPassword ------------------------------------------------------

// ResetPassword consumes a reset token and atomically sets a new password,
// invalidates login challenges, and revokes all sessions.
func (uc *AuthUsecase) ResetPassword(ctx context.Context, token, newPassword string) error {
	if strings.TrimSpace(token) == "" {
		return apierr.New(apierr.ConfirmTokenInvalid, "reset token invalid")
	}
	if perr := validatePassword(newPassword); perr != nil {
		return perr
	}
	hash, err := crypto.HashPassword(newPassword)
	if err != nil {
		return apierr.New(apierr.InternalError, "hash password").WithCause(err)
	}
	_, ok, err := uc.resets.ResetPassword(ctx, crypto.HashSHA256(token), hash)
	if err != nil {
		return err
	}
	if !ok {
		return apierr.New(apierr.ConfirmTokenInvalid, "reset token invalid or expired")
	}
	return nil
}

// --- §1.9 ChangePassword -----------------------------------------------------

// ChangePassword verifies the current password and sets a new one. The data
// transaction also invalidates login challenges and revokes all sessions.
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

// --- §1.12 CloseAccount -----------------------------------------------------

// closureCoolDown is the reversible cool-down period (§1.12).
const closureCoolDown = 7 * 24 * time.Hour

// CloseInput is the account/close request body.
type CloseInput struct {
	Confirm string
	Reason  string
}

// CloseAccount opens a 7-day closure request. The confirm string must be
// exactly "DELETE". During the cool-down window the account cannot log in.
func (uc *AuthUsecase) CloseAccount(ctx context.Context, userID int64, in CloseInput) (*ClosureRequest, error) {
	if in.Confirm != "DELETE" {
		return nil, apierr.New(apierr.ConfirmTokenInvalid, "confirm token invalid")
	}
	existing, err := uc.closures.GetPendingByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil // idempotent
	}
	now := time.Now()
	req := &ClosureRequest{
		ID:              newID(),
		UserID:          userID,
		Status:          "pending",
		Reason:          strings.TrimSpace(in.Reason),
		RequestedAt:     now,
		CancelableUntil: now.Add(closureCoolDown),
	}
	if err := uc.closures.Create(ctx, req); err != nil {
		return nil, err
	}
	// Flip the account to 'closing' so login is blocked during the window.
	if err := uc.repo.SetStatus(ctx, userID, "closing"); err != nil {
		return nil, err
	}
	// Revoke all sessions immediately.
	_ = uc.sessions.RevokeAllForUser(ctx, userID)
	return req, nil
}
