package biz

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
	pkgjwt "github.com/apigo-labs/gateway-control-plane/pkg/jwt"
)

// --- in-memory fakes --------------------------------------------------------

type authTestRepo struct {
	users     map[string]*User // keyed by normalized email
	byID      map[int64]*User
	nextID    int64
	created   *NewUserInput
	lastLogin int64
}

var _ AuthRepo = (*authTestRepo)(nil)

func newAuthTestRepo() *authTestRepo {
	return &authTestRepo{users: map[string]*User{}, byID: map[int64]*User{}, nextID: 100}
}

func (r *authTestRepo) CreateUserWithWorkspace(_ context.Context, in NewUserInput) (*User, error) {
	r.created = &in
	r.nextID++
	u := &User{
		ID:                 r.nextID,
		Email:              in.Email,
		Name:               in.Name,
		Status:             "active",
		Locale:             in.Locale,
		LocaleConfirmedAt:  in.LocaleConfirmedAt,
		Timezone:           in.Timezone,
		DefaultWorkspaceID: r.nextID + 1000,
		IsProfileComplete:  true,
	}
	u.SetPasswordHash(in.PasswordHash)
	r.users[in.Email] = u
	r.byID[u.ID] = u
	return u, nil
}

func (r *authTestRepo) GetUserByEmail(_ context.Context, email string) (*User, error) {
	return r.users[email], nil
}

func (r *authTestRepo) GetUserByID(_ context.Context, id int64) (*User, error) {
	return r.byID[id], nil
}

func (r *authTestRepo) UpdateUser(_ context.Context, id int64, fields map[string]any) (*User, error) {
	u := r.byID[id]
	if u == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "not found")
	}
	if v, ok := fields["name"].(string); ok {
		u.Name = v
	}
	if v, ok := fields["default_workspace_id"].(int64); ok {
		u.DefaultWorkspaceID = v
	}
	if v, ok := fields["locale"].(string); ok {
		u.Locale = v
	}
	if v, ok := fields["locale_confirmed_at"].(time.Time); ok {
		u.LocaleConfirmedAt = &v
	}
	return u, nil
}

func (r *authTestRepo) TouchLastLogin(_ context.Context, id int64) error {
	r.lastLogin = id
	return nil
}

func (r *authTestRepo) UpdatePasswordHash(_ context.Context, id int64, hash string) error {
	if u := r.byID[id]; u != nil {
		u.SetPasswordHash(hash)
	}
	return nil
}

func (r *authTestRepo) SetStatus(_ context.Context, id int64, status string) error {
	if u := r.byID[id]; u != nil {
		u.Status = status
	}
	return nil
}

type sessionTestRepo struct {
	byHash       map[string]*SessionRecord
	loginDevices []LoginDeviceRecord
	revokeAll    int64
	createErr    error
}

var _ SessionRepo = (*sessionTestRepo)(nil)

func newSessionTestRepo() *sessionTestRepo {
	return &sessionTestRepo{byHash: map[string]*SessionRecord{}}
}

func TestRecentLoginDevicesReturnsLatestFiveAndMarksCurrent(t *testing.T) {
	uc, _, sessions := newTestAuthUsecase()
	now := time.Date(2026, 7, 26, 6, 0, 0, 0, time.UTC)
	sessions.loginDevices = []LoginDeviceRecord{
		{ID: 1, UserID: 7, DeviceKeyHash: "oldest", UserAgent: "oldest", ClientIP: "198.51.100.1", LastLoginAt: now.Add(-6 * time.Hour)},
		{ID: 2, UserID: 7, DeviceKeyHash: "desktop", UserAgent: "desktop", ClientIP: "198.51.100.2", LastLoginAt: now.Add(-5 * time.Hour)},
		{ID: 3, UserID: 7, DeviceKeyHash: "phone", UserAgent: "phone", ClientIP: "198.51.100.3", LastLoginAt: now.Add(-4 * time.Hour)},
		{ID: 4, UserID: 7, DeviceKeyHash: "tablet", UserAgent: "tablet", ClientIP: "198.51.100.4", LastLoginAt: now.Add(-3 * time.Hour)},
		{ID: 5, UserID: 7, DeviceKeyHash: "laptop", UserAgent: "laptop", ClientIP: "198.51.100.5", LastLoginAt: now.Add(-2 * time.Hour)},
		{ID: 6, UserID: 7, DeviceKeyHash: "current", UserAgent: "current", ClientIP: "198.51.100.6", LastLoginAt: now.Add(-time.Hour)},
		{ID: 7, UserID: 8, DeviceKeyHash: "other-user", LastLoginAt: now},
	}
	sessions.byHash["current-session"] = &SessionRecord{
		ID: 99, UserID: 7, DeviceKeyHash: "current", RefreshTokenHash: "current-session",
	}

	got, err := uc.RecentLoginDevices(context.Background(), 7, 99)
	if err != nil {
		t.Fatalf("RecentLoginDevices() error = %v", err)
	}
	if len(got) != 5 {
		t.Fatalf("len(devices) = %d, want 5", len(got))
	}
	if got[0].DeviceKeyHash != "current" || !got[0].IsCurrent {
		t.Fatalf("first device = %#v, want current device", got[0])
	}
	if got[1].DeviceKeyHash != "laptop" || got[4].DeviceKeyHash != "desktop" {
		t.Fatalf("unexpected order: %#v", got)
	}
}

func (r *sessionTestRepo) CreateRoot(_ context.Context, s *SessionRecord) error {
	if r.createErr != nil {
		return r.createErr
	}
	cloned := *s
	r.byHash[s.RefreshTokenHash] = &cloned
	return nil
}

func (r *sessionTestRepo) Rotate(_ context.Context, oldSessionID int64, replacement *SessionRecord) (bool, error) {
	if r.createErr != nil {
		return false, r.createErr
	}
	var old *SessionRecord
	for _, session := range r.byHash {
		if session.ID == oldSessionID {
			old = session
			break
		}
	}
	if old == nil || old.RevokedAt != nil || time.Now().After(old.ExpiresAt) {
		return false, nil
	}
	cloned := *replacement
	now := time.Now()
	old.RevokedAt = &now
	r.byHash[replacement.RefreshTokenHash] = &cloned
	return true, nil
}

func (r *sessionTestRepo) GetByID(_ context.Context, id int64) (*SessionRecord, error) {
	for _, s := range r.byHash {
		if s.ID == id {
			return s, nil
		}
	}
	return nil, nil
}

func (r *sessionTestRepo) GetByRefreshHash(_ context.Context, hash string) (*SessionRecord, error) {
	return r.byHash[hash], nil
}

func (r *sessionTestRepo) Revoke(_ context.Context, id int64, _ string) error {
	for _, s := range r.byHash {
		if s.ID == id {
			now := time.Now()
			s.RevokedAt = &now
		}
	}
	return nil
}

func (r *sessionTestRepo) RevokeAllForUser(_ context.Context, userID int64) error {
	r.revokeAll = userID
	now := time.Now()
	for _, s := range r.byHash {
		if s.UserID == userID {
			s.RevokedAt = &now
		}
	}
	return nil
}

func (r *sessionTestRepo) RevokeAllExcept(_ context.Context, userID int64, keepHash string) error {
	now := time.Now()
	for _, s := range r.byHash {
		if s.UserID == userID && s.RefreshTokenHash != keepHash {
			s.RevokedAt = &now
		}
	}
	return nil
}

func (r *sessionTestRepo) MarkReused(_ context.Context, id int64) error {
	for _, s := range r.byHash {
		if s.ID == id {
			now := time.Now()
			s.ReusedAt = &now
		}
	}
	return nil
}

func (r *sessionTestRepo) ListRecentLoginDevices(_ context.Context, userID int64, limit int) ([]LoginDeviceRecord, error) {
	var out []LoginDeviceRecord
	for i := len(r.loginDevices) - 1; i >= 0 && len(out) < limit; i-- {
		if r.loginDevices[i].UserID == userID {
			out = append(out, r.loginDevices[i])
		}
	}
	return out, nil
}

func newTestAuthUsecase() (*AuthUsecase, *authTestRepo, *sessionTestRepo) {
	repo := newAuthTestRepo()
	sess := newSessionTestRepo()
	uc := NewAuthUsecase(repo, sess, nil, nil, &emailCodeTestRepo{}, nil, nil, nil, nil,
		&conf.Auth{JWTSecret: "test-secret", JWTExpireMinutes: 30, RefreshExpireDays: 7},
		log.NewStdLogger(io.Discard))
	return uc, repo, sess
}

func TestAccessTokenTTLDefaultsToThirtyMinutes(t *testing.T) {
	if got := accessTokenTTL(nil); got != 30*time.Minute {
		t.Fatalf("accessTokenTTL(nil) = %s, want 30m", got)
	}
}

// testRegisterCode is the fixed code the in-memory code fake accepts.
const testRegisterCode = "123456"

type emailCodeTestRepo struct {
	cooldownBlocked bool
	sends           int
	savedScene      string
	savedTTL        time.Duration
	verifiedScene   string
	cancelled       bool
}

func (r *emailCodeTestRepo) Save(_ context.Context, scene, _, _ string, ttl time.Duration) error {
	r.savedScene = scene
	r.savedTTL = ttl
	return nil
}

func (r *emailCodeTestRepo) Verify(_ context.Context, scene, _, code string) (bool, error) {
	r.verifiedScene = scene
	return code == testRegisterCode, nil
}

func (r *emailCodeTestRepo) Cooldown(context.Context, string, string, time.Duration) (bool, error) {
	if r.cooldownBlocked {
		return false, nil
	}
	r.sends++
	r.cooldownBlocked = true
	return true, nil
}

func (r *emailCodeTestRepo) Cancel(context.Context, string, string, string) error {
	r.cancelled = true
	r.cooldownBlocked = false
	return nil
}

// --- tests ------------------------------------------------------------------

func TestRegisterSuccess(t *testing.T) {
	uc, repo, sessions := newTestAuthUsecase()
	pair, err := uc.Register(context.Background(), RegisterInput{
		Name: "Alex", Email: "  Alex@Example.com ", Password: "correct1horse", Code: testRegisterCode, AgreeTerms: true,
		Locale: UserLocaleEnglish,
	})
	if err != nil {
		t.Fatalf("Register error = %v", err)
	}
	if pair.AccessToken == "" || pair.RefreshToken == "" {
		t.Fatalf("expected token pair")
	}
	if repo.created.Email != "alex@example.com" {
		t.Fatalf("email not normalized: %q", repo.created.Email)
	}
	if repo.created.Locale != UserLocaleEnglish || repo.created.LocaleConfirmedAt == nil {
		t.Fatalf("locale = %q confirmed_at = %v, want explicit English", repo.created.Locale, repo.created.LocaleConfirmedAt)
	}
	if repo.created.Registration.Channel != RegistrationChannelPassword || repo.created.Registration.Provider != "" {
		t.Fatalf("registration source = %+v, want password", repo.created.Registration)
	}
	claims, err := pkgjwt.ParseToken("test-secret", pair.AccessToken)
	if err != nil {
		t.Fatalf("ParseToken error = %v", err)
	}
	if claims.ID == "" {
		t.Fatal("access token jti is empty")
	}
	if pair.ExpiresIn < 29*60 || pair.ExpiresIn > 30*60 {
		t.Fatalf("expires_in = %d, want approximately 30 minutes", pair.ExpiresIn)
	}
	if len(sessions.byHash) != 1 {
		t.Fatalf("persisted sessions = %d, want 1", len(sessions.byHash))
	}
}

func TestRegisterRejectsUnsupportedExplicitLocale(t *testing.T) {
	uc, repo, _ := newTestAuthUsecase()
	_, err := uc.Register(context.Background(), RegisterInput{
		Name: "Alex", Email: "alex@example.com", Password: "correct1horse", Code: testRegisterCode,
		AgreeTerms: true, Locale: "fr-FR",
	})
	if apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("Register() code = %v, want ValidationFailed", apierr.From(err).Code)
	}
	if repo.created != nil {
		t.Fatal("unsupported locale must not create a user")
	}
}

func TestUpdateLocaleConfirmsExplicitPreference(t *testing.T) {
	uc, repo, _ := newTestAuthUsecase()
	repo.byID[7] = &User{ID: 7, Locale: UserLocaleChinese}

	user, err := uc.UpdateLocale(context.Background(), 7, UserLocaleEnglish)
	if err != nil {
		t.Fatalf("UpdateLocale() error = %v", err)
	}
	if user.Locale != UserLocaleEnglish || user.LocaleConfirmedAt == nil {
		t.Fatalf("user locale = %q confirmed_at = %v", user.Locale, user.LocaleConfirmedAt)
	}
}

func TestIssueTokenPairDoesNotReturnTokenWhenSessionCreateFails(t *testing.T) {
	uc, _, sessions := newTestAuthUsecase()
	sessions.createErr = errors.New("database unavailable")

	pair, err := uc.issueTokenPair(context.Background(), &User{ID: 7, DefaultWorkspaceID: 9}, true, DeviceMetadata{UserAgent: "browser"})
	if err == nil {
		t.Fatal("issueTokenPair error = nil, want session persistence error")
	}
	if pair != nil {
		t.Fatal("issueTokenPair returned usable tokens after session persistence failed")
	}
}

func TestRememberOnlyExtendsRefreshSession(t *testing.T) {
	for _, tt := range []struct {
		name            string
		remember        bool
		wantRefreshDays int
	}{
		{name: "default", remember: false, wantRefreshDays: 1},
		{name: "remember", remember: true, wantRefreshDays: 7},
	} {
		t.Run(tt.name, func(t *testing.T) {
			uc, _, sessions := newTestAuthUsecase()
			pair, err := uc.issueTokenPair(context.Background(), &User{ID: 7, DefaultWorkspaceID: 9}, tt.remember, DeviceMetadata{UserAgent: "browser"})
			if err != nil {
				t.Fatalf("issueTokenPair error = %v", err)
			}
			if pair.ExpiresIn < 29*60 || pair.ExpiresIn > 30*60 {
				t.Fatalf("access expires_in = %d, want approximately 30 minutes", pair.ExpiresIn)
			}
			for _, session := range sessions.byHash {
				got := time.Until(session.ExpiresAt)
				want := time.Duration(tt.wantRefreshDays) * 24 * time.Hour
				if got < want-time.Minute || got > want+time.Minute {
					t.Fatalf("refresh ttl = %v, want approximately %v", got, want)
				}
			}
		})
	}
}

func TestValidateAccessSessionRejectsRevokedAndStaleTokens(t *testing.T) {
	uc, repo, sessions := newTestAuthUsecase()
	user := &User{ID: 7, Status: "active", DefaultWorkspaceID: 9}
	repo.byID[user.ID] = user
	pair, err := uc.issueTokenPair(context.Background(), user, false, DeviceMetadata{UserAgent: "browser"})
	if err != nil {
		t.Fatalf("issueTokenPair error = %v", err)
	}
	claims, err := pkgjwt.ParseToken("test-secret", pair.AccessToken)
	if err != nil {
		t.Fatalf("ParseToken error = %v", err)
	}
	if err := uc.ValidateAccessSession(context.Background(), claims); err != nil {
		t.Fatalf("ValidateAccessSession active error = %v", err)
	}

	for _, session := range sessions.byHash {
		now := time.Now()
		session.RevokedAt = &now
	}
	if err := uc.ValidateAccessSession(context.Background(), claims); apierr.From(err).Code != apierr.InvalidToken {
		t.Fatalf("revoked session error = %v, want InvalidToken", err)
	}

	for _, session := range sessions.byHash {
		session.RevokedAt = nil
	}
	changedAt := claims.IssuedAt.Time.Add(time.Second)
	user.PasswordChangedAt = &changedAt
	if err := uc.ValidateAccessSession(context.Background(), claims); apierr.From(err).Code != apierr.InvalidToken {
		t.Fatalf("pre-password-change token error = %v, want InvalidToken", err)
	}

	claims.ID = ""
	if err := uc.ValidateAccessSession(context.Background(), claims); apierr.From(err).Code != apierr.InvalidToken {
		t.Fatalf("legacy token error = %v, want InvalidToken", err)
	}
}

func TestRegisterRequiresCode(t *testing.T) {
	uc, _, _ := newTestAuthUsecase()
	_, err := uc.Register(context.Background(), RegisterInput{
		Name: "A", Email: "a@b.com", Password: "correct1horse", AgreeTerms: true,
	})
	if apierr.From(err).Code != apierr.VerificationCodeInvalid {
		t.Fatalf("expected VerificationCodeInvalid for missing code, got %v", err)
	}
}

func TestRegisterRejectsWrongCode(t *testing.T) {
	uc, _, _ := newTestAuthUsecase()
	_, err := uc.Register(context.Background(), RegisterInput{
		Name: "A", Email: "a@b.com", Password: "correct1horse", Code: "000000", AgreeTerms: true,
	})
	if apierr.From(err).Code != apierr.VerificationCodeInvalid {
		t.Fatalf("expected VerificationCodeInvalid for wrong code, got %v", err)
	}
}

func TestRegisterAllowlistRejectsBeforeCodeOrAccountSideEffects(t *testing.T) {
	uc, repo, sessions := newTestAuthUsecase()
	uc.loginAccess = NewLoginAccessPolicy(live.New(&live.Snapshot{
		LoginAllowlist: conf.LoginAllowlist{Emails: []string{"allowed@example.com"}},
	}))
	codes := uc.codes.(*emailCodeTestRepo)

	_, err := uc.Register(context.Background(), RegisterInput{
		Name: "Blocked", Email: "blocked@example.com", Password: "correct1horse",
		Code: testRegisterCode, AgreeTerms: true,
	})
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("Register() code = %v, want PermissionDenied", apierr.From(err).Code)
	}
	if codes.verifiedScene != "" || repo.created != nil || len(sessions.byHash) != 0 {
		t.Fatal("blocked registration consumed code, created account, or issued session")
	}
}

func TestSendRegisterCodeCooldown(t *testing.T) {
	repo := newAuthTestRepo()
	sess := newSessionTestRepo()
	codes := &emailCodeTestRepo{}
	uc := NewAuthUsecase(repo, sess, nil, nil, codes, nil, nil, nil, nil,
		&conf.Auth{JWTSecret: "test-secret"}, log.NewStdLogger(io.Discard))

	wantTTL := 27 * time.Minute
	if err := uc.SendRegisterCode(context.Background(), "a@b.com", "UTC", wantTTL); err != nil {
		t.Fatalf("first send error = %v", err)
	}
	if codes.sends != 1 {
		t.Fatalf("expected 1 send, got %d", codes.sends)
	}
	if codes.savedTTL != wantTTL {
		t.Fatalf("saved TTL = %s, want %s", codes.savedTTL, wantTTL)
	}
	codes.cooldownBlocked = true
	err := uc.SendRegisterCode(context.Background(), "a@b.com", "UTC", DefaultRegisterCodeTTL)
	if apierr.From(err).Code != apierr.RateLimited {
		t.Fatalf("expected RateLimited during cooldown, got %v", err)
	}
}

func TestNormalizeMailTimezoneFallsBackToUTC(t *testing.T) {
	if got := NormalizeMailTimezone(" America/New_York "); got != "America/New_York" {
		t.Fatalf("valid timezone = %q", got)
	}
	for _, value := range []string{"", "Local", "Not/AZone"} {
		if got := NormalizeMailTimezone(value); got != "UTC" {
			t.Fatalf("NormalizeMailTimezone(%q) = %q, want UTC", value, got)
		}
	}
}

func TestSendRegisterCodeAllowlistRejectsBeforeCooldown(t *testing.T) {
	repo := newAuthTestRepo()
	sess := newSessionTestRepo()
	codes := &emailCodeTestRepo{}
	policy := NewLoginAccessPolicy(live.New(&live.Snapshot{
		LoginAllowlist: conf.LoginAllowlist{Emails: []string{"allowed@example.com"}},
	}))
	uc := NewAuthUsecase(repo, sess, nil, nil, codes, nil, nil, policy, nil,
		&conf.Auth{JWTSecret: "test-secret"}, log.NewStdLogger(io.Discard))

	err := uc.SendRegisterCode(context.Background(), "blocked@example.com", "UTC", DefaultRegisterCodeTTL)
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("SendRegisterCode() error = %v, want PermissionDenied", err)
	}
	if codes.sends != 0 || codes.cooldownBlocked {
		t.Fatal("blocked code request consumed cooldown or sent a code")
	}
}

type failingVerificationMailer struct{}

func (failingVerificationMailer) SendRegisterCode(context.Context, string, string, string, time.Duration) error {
	return errors.New("outbox unavailable")
}

func (failingVerificationMailer) SendEnterpriseCode(context.Context, string, string, string) error {
	return errors.New("outbox unavailable")
}

func TestSendRegisterCodeFailureCancelsCodeAndCooldown(t *testing.T) {
	codes := &emailCodeTestRepo{}
	uc := NewAuthUsecase(newAuthTestRepo(), newSessionTestRepo(), nil, nil, codes, failingVerificationMailer{}, nil, nil, nil,
		&conf.Auth{JWTSecret: "test-secret"}, log.NewStdLogger(io.Discard))
	if err := uc.SendRegisterCode(context.Background(), "a@b.com", "UTC", DefaultRegisterCodeTTL); err == nil {
		t.Fatal("expected mail failure")
	}
	if !codes.cancelled || codes.cooldownBlocked {
		t.Fatalf("cancelled=%v cooldownBlocked=%v", codes.cancelled, codes.cooldownBlocked)
	}
	if err := uc.SendRegisterCode(context.Background(), "a@b.com", "UTC", DefaultRegisterCodeTTL); err == nil {
		t.Fatal("immediate retry should reach mailer rather than rate limit")
	}
	if codes.sends != 2 {
		t.Fatalf("send attempts=%d, want 2", codes.sends)
	}
}

func TestRegisterRejectsWeakPassword(t *testing.T) {
	uc, _, _ := newTestAuthUsecase()
	_, err := uc.Register(context.Background(), RegisterInput{Name: "A", Email: "a@b.com", Password: "short", AgreeTerms: true})
	appErr := apierr.From(err)
	if appErr.Code != apierr.WeakPassword {
		t.Fatalf("expected WeakPassword, got %d", appErr.Code)
	}
}

func TestRegisterRequiresAgreeTerms(t *testing.T) {
	uc, _, _ := newTestAuthUsecase()
	_, err := uc.Register(context.Background(), RegisterInput{Name: "A", Email: "a@b.com", Password: "correct1horse", AgreeTerms: false})
	if apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("expected ValidationFailed for missing agree_terms")
	}
}

func TestRegisterRejectsDuplicateEmail(t *testing.T) {
	uc, repo, _ := newTestAuthUsecase()
	existing := &User{ID: 1, Email: "a@b.com"}
	repo.users["a@b.com"] = existing
	_, err := uc.Register(context.Background(), RegisterInput{Name: "A", Email: "a@b.com", Password: "correct1horse", AgreeTerms: true})
	if apierr.From(err).Code != apierr.EmailAlreadyExists {
		t.Fatalf("expected EmailAlreadyExists")
	}
}

func TestLoginSuccessAndBadPassword(t *testing.T) {
	uc, repo, _ := newTestAuthUsecase()
	hash, _ := crypto.HashPassword("correct1horse")
	u := &User{ID: 5, Email: "a@b.com", Status: "active", DefaultWorkspaceID: 9}
	u.SetPasswordHash(hash)
	repo.users["a@b.com"] = u
	repo.byID[5] = u

	if _, err := uc.Login(context.Background(), LoginInput{Email: "a@b.com", Password: "correct1horse"}); err != nil {
		t.Fatalf("Login error = %v", err)
	}
	if repo.lastLogin != 5 {
		t.Fatalf("expected TouchLastLogin(5)")
	}
	_, err := uc.Login(context.Background(), LoginInput{Email: "a@b.com", Password: "wrong"})
	if apierr.From(err).Code != apierr.InvalidCredentials {
		t.Fatalf("expected InvalidCredentials for bad password")
	}
}

func TestLoginAllowlistBlocksOnlyNonMembersWhenConfigured(t *testing.T) {
	uc, repo, sessions := newTestAuthUsecase()
	uc.loginAccess = NewLoginAccessPolicy(live.New(&live.Snapshot{
		LoginAllowlist: conf.LoginAllowlist{Emails: []string{"  Allowed@Example.com "}},
	}))
	hash, _ := crypto.HashPassword("correct1horse")
	for id, email := range map[int64]string{5: "allowed@example.com", 6: "blocked@example.com"} {
		user := &User{ID: id, Email: email, Status: "active", DefaultWorkspaceID: 9}
		user.SetPasswordHash(hash)
		repo.users[email] = user
		repo.byID[id] = user
	}

	if _, err := uc.Login(context.Background(), LoginInput{
		Email: " ALLOWED@example.com ", Password: "correct1horse",
	}); err != nil {
		t.Fatalf("allowlisted Login() error = %v", err)
	}
	sessionCount := len(sessions.byHash)
	_, err := uc.Login(context.Background(), LoginInput{
		Email: "blocked@example.com", Password: "correct1horse",
	})
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("blocked Login() code = %v, want PermissionDenied", apierr.From(err).Code)
	}
	if len(sessions.byHash) != sessionCount || repo.lastLogin != 5 {
		t.Fatal("blocked login continued into last-login/session side effects")
	}

	uc.loginAccess = NewLoginAccessPolicy(live.New(&live.Snapshot{}))
	if _, err := uc.Login(context.Background(), LoginInput{
		Email: "blocked@example.com", Password: "correct1horse",
	}); err != nil {
		t.Fatalf("empty allowlist must open login: %v", err)
	}
}

func TestLoginRejectsClosedAccount(t *testing.T) {
	uc, repo, _ := newTestAuthUsecase()
	hash, _ := crypto.HashPassword("correct1horse")
	u := &User{ID: 5, Email: "a@b.com", Status: "closed"}
	u.SetPasswordHash(hash)
	repo.users["a@b.com"] = u
	repo.byID[5] = u
	_, err := uc.Login(context.Background(), LoginInput{Email: "a@b.com", Password: "correct1horse"})
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("expected PermissionDenied for closed account")
	}
}

func TestRefreshRotationAndReuseDetection(t *testing.T) {
	uc, repo, sess := newTestAuthUsecase()
	u := &User{ID: 5, Email: "a@b.com", Status: "active", DefaultWorkspaceID: 9}
	repo.byID[5] = u

	pair, err := uc.issueTokenPair(context.Background(), u, true, DeviceMetadata{DeviceKeyHash: "stable-device"})
	if err != nil {
		t.Fatalf("issue error = %v", err)
	}
	// First refresh rotates successfully.
	newPair, err := uc.Refresh(context.Background(), pair.RefreshToken, DeviceMetadata{})
	if err != nil {
		t.Fatalf("Refresh error = %v", err)
	}
	if newPair.RefreshToken == pair.RefreshToken {
		t.Fatalf("refresh token should rotate")
	}
	replacement := sess.byHash[crypto.HashSHA256(newPair.RefreshToken)]
	if replacement == nil || replacement.DeviceKeyHash != "stable-device" {
		t.Fatalf("replacement device key = %#v, want inherited stable-device", replacement)
	}
	// Reusing the old (now-revoked) refresh token triggers a leak response and
	// revokes all sessions for the user.
	_, err = uc.Refresh(context.Background(), pair.RefreshToken, DeviceMetadata{})
	if apierr.From(err).Code != apierr.InvalidToken {
		t.Fatalf("expected InvalidToken on reuse, got %d", apierr.From(err).Code)
	}
	if sess.revokeAll != 5 {
		t.Fatalf("expected RevokeAllForUser(5) on reuse detection")
	}
}

func TestRefreshRotationFailureKeepsOriginalSessionActive(t *testing.T) {
	uc, repo, sessions := newTestAuthUsecase()
	user := &User{ID: 5, Email: "a@b.com", Status: "active", DefaultWorkspaceID: 9}
	repo.byID[user.ID] = user

	pair, err := uc.issueTokenPair(context.Background(), user, true, DeviceMetadata{})
	if err != nil {
		t.Fatalf("issue token pair: %v", err)
	}
	original := sessions.byHash[crypto.HashSHA256(pair.RefreshToken)]
	sessions.createErr = errors.New("insert replacement failed")

	if _, err := uc.Refresh(context.Background(), pair.RefreshToken, DeviceMetadata{}); err == nil {
		t.Fatal("Refresh() error = nil, want replacement insert failure")
	}
	if original.RevokedAt != nil {
		t.Fatal("original session was revoked even though replacement creation failed")
	}
}

// --- password/close --------------------------------------------------------

type passwordResetTestRepo struct {
	byHash   map[string]int64 // hash -> user id
	used     map[string]bool
	expiry   map[string]time.Time
	hash     map[int64]string
	mailer   *recordedMailer
	issueErr error
	dedupe   map[string]time.Time
}

func newPasswordResetTestRepo() *passwordResetTestRepo {
	return &passwordResetTestRepo{byHash: map[string]int64{}, used: map[string]bool{}, expiry: map[string]time.Time{}, hash: map[int64]string{}}
}

func (r *passwordResetTestRepo) Issue(_ context.Context, hash string, userID int64, exp time.Time, mail MailIntent, dedupeKey string, cooldown time.Duration) (bool, error) {
	if r.issueErr != nil {
		return false, r.issueErr
	}
	if until := r.dedupe[dedupeKey]; until.After(time.Now()) {
		return false, nil
	}
	for existingHash, uid := range r.byHash {
		if uid == userID && !r.used[existingHash] {
			r.used[existingHash] = true
		}
	}
	r.byHash[hash] = userID
	r.expiry[hash] = exp
	if r.mailer != nil {
		r.mailer.sent = append(r.mailer.sent, struct{ email, token string }{mail.To, mail.Vars["token"]})
	}
	if r.dedupe == nil {
		r.dedupe = map[string]time.Time{}
	}
	r.dedupe[dedupeKey] = time.Now().Add(cooldown)
	return true, nil
}

func (r *passwordResetTestRepo) ResetPassword(_ context.Context, tokenHash, passwordHash string) (int64, bool, error) {
	uid, ok := r.byHash[tokenHash]
	if !ok || r.used[tokenHash] || !r.expiry[tokenHash].After(time.Now()) {
		return 0, false, nil
	}
	r.hash[uid] = passwordHash
	for hash, tokenUID := range r.byHash {
		if tokenUID == uid && !r.used[hash] {
			r.used[hash] = true
		}
	}
	return uid, true, nil
}

type closureTestRepo struct {
	created *ClosureRequest
	pending map[int64]*ClosureRequest
}

func (r *closureTestRepo) Create(_ context.Context, req *ClosureRequest) error {
	if r.pending == nil {
		r.pending = map[int64]*ClosureRequest{}
	}
	r.created = req
	r.pending[req.UserID] = req
	return nil
}

func (r *closureTestRepo) GetPendingByUser(_ context.Context, userID int64) (*ClosureRequest, error) {
	return r.pending[userID], nil
}

type recordedMailer struct {
	sent []struct{ email, token string }
}

func newPasswordUsecase() (*AuthUsecase, *authTestRepo, *sessionTestRepo, *passwordResetTestRepo, *closureTestRepo, *recordedMailer) {
	repo := newAuthTestRepo()
	sess := newSessionTestRepo()
	resets := newPasswordResetTestRepo()
	closures := &closureTestRepo{}
	mailer := &recordedMailer{}
	resets.mailer = mailer
	uc := NewAuthUsecase(repo, sess, resets, closures, &emailCodeTestRepo{}, nil, nil, nil, nil,
		&conf.Auth{JWTSecret: "test-secret", RefreshExpireDays: 7},
		log.NewStdLogger(io.Discard))
	return uc, repo, sess, resets, closures, mailer
}

func TestForgotPasswordIssuesTokenAndThrottles(t *testing.T) {
	uc, repo, _, _, _, mailer := newPasswordUsecase()
	hash, _ := crypto.HashPassword("correct1horse")
	u := &User{ID: 7, Email: "x@y.com", Status: "active"}
	u.SetPasswordHash(hash)
	repo.users["x@y.com"] = u
	repo.byID[7] = u

	if err := uc.ForgotPassword(context.Background(), "X@Y.com"); err != nil {
		t.Fatalf("ForgotPassword error = %v", err)
	}
	if len(mailer.sent) != 1 || mailer.sent[0].email != "x@y.com" {
		t.Fatalf("expected one reset email to x@y.com, got %+v", mailer.sent)
	}

	// Second call within window is throttled - no additional email.
	if err := uc.ForgotPassword(context.Background(), "x@y.com"); err != nil {
		t.Fatalf("throttled ForgotPassword should not error: %v", err)
	}
	if len(mailer.sent) != 1 {
		t.Fatalf("throttled call must not send a second email, got %d", len(mailer.sent))
	}
}

func TestForgotPasswordSilentOnUnknownEmail(t *testing.T) {
	uc, _, _, _, _, mailer := newPasswordUsecase()
	if err := uc.ForgotPassword(context.Background(), "nobody@nowhere.com"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(mailer.sent) != 0 {
		t.Fatalf("must not email unknown addresses (enumeration guard)")
	}
}

func TestRequestPasswordSetupUsesAuthenticatedUsersPrimaryEmail(t *testing.T) {
	uc, repo, _, _, _, mailer := newPasswordUsecase()
	user := &User{ID: 17, Email: "oauth-only@example.com", Status: "active"}
	user.SetPasswordHash(oauthOnlyPasswordHash)
	repo.users[user.Email] = user
	repo.byID[user.ID] = user

	if err := uc.RequestPasswordSetup(context.Background(), user.ID); err != nil {
		t.Fatalf("RequestPasswordSetup() error = %v", err)
	}
	if len(mailer.sent) != 1 || mailer.sent[0].email != user.Email {
		t.Fatalf("setup mail = %+v, want current user's primary email", mailer.sent)
	}
}

func TestRequestPasswordSetupRejectsAccountWithPassword(t *testing.T) {
	uc, repo, _, _, _, mailer := newPasswordUsecase()
	user := &User{ID: 18, Email: "password@example.com", Status: "active"}
	user.SetPasswordHash("argon2-hash")
	repo.users[user.Email] = user
	repo.byID[user.ID] = user

	if err := uc.RequestPasswordSetup(context.Background(), user.ID); apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("RequestPasswordSetup() code = %v, want Conflict", apierr.From(err).Code)
	}
	if len(mailer.sent) != 0 {
		t.Fatal("password account must not receive setup email")
	}
}

func TestForgotPasswordIssueFailureIsSilentAndKeepsPreviousToken(t *testing.T) {
	uc, repo, _, resets, _, mailer := newPasswordUsecase()
	u := &User{ID: 8, Email: "rollback@example.com", Status: "active"}
	repo.users[u.Email] = u
	repo.byID[u.ID] = u
	oldToken := "rst_still-valid"
	oldHash := crypto.HashSHA256(oldToken)
	resets.byHash[oldHash] = u.ID
	resets.expiry[oldHash] = time.Now().Add(time.Hour)
	resets.issueErr = errors.New("outbox unavailable")

	if err := uc.ForgotPassword(context.Background(), u.Email); err != nil {
		t.Fatalf("public response must remain enumeration-safe, got %v", err)
	}
	if resets.used[oldHash] {
		t.Fatal("failed issue must not invalidate previous token")
	}
	if len(mailer.sent) != 0 {
		t.Fatalf("failed issue must not publish mail, got %+v", mailer.sent)
	}
	resets.issueErr = nil
	if err := uc.ForgotPassword(context.Background(), u.Email); err != nil {
		t.Fatalf("retry after rolled-back issue must be accepted, got %v", err)
	}
	if len(mailer.sent) != 1 {
		t.Fatalf("rolled-back cooldown must allow immediate retry, got %d mails", len(mailer.sent))
	}
}

func TestResetPasswordDelegatesAtomicCredentialUpdate(t *testing.T) {
	uc, repo, _, resets, _, mailer := newPasswordUsecase()
	hash, _ := crypto.HashPassword("correct1horse")
	u := &User{ID: 9, Email: "r@s.com", Status: "active"}
	u.SetPasswordHash(hash)
	repo.users["r@s.com"] = u
	repo.byID[9] = u

	_ = uc.ForgotPassword(context.Background(), "r@s.com")
	token := mailer.sent[0].token

	if err := uc.ResetPassword(context.Background(), token, "brand-new-hash-9"); err != nil {
		t.Fatalf("ResetPassword error = %v", err)
	}
	if resets.hash[9] == "" || !crypto.CheckPassword("brand-new-hash-9", resets.hash[9]) {
		t.Fatal("reset repository must persist the new password hash")
	}
	if err := uc.ResetPassword(context.Background(), token, "again-brand-new-9"); apierr.From(err).Code != apierr.ConfirmTokenInvalid {
		t.Fatalf("second consume must be rejected, got %v", err)
	}
	_ = resets
}

func TestPasswordResetNewTokenInvalidatesPreviousAndSuccessInvalidatesAll(t *testing.T) {
	uc, repo, _, resets, _, _ := newPasswordUsecase()
	u := &User{ID: 19, Email: "latest@example.com", Status: "active"}
	repo.users[u.Email] = u
	repo.byID[u.ID] = u

	oldToken := "rst_old"
	newToken := "rst_new"
	if _, err := resets.Issue(context.Background(), crypto.HashSHA256(oldToken), u.ID, time.Now().Add(time.Hour), MailIntent{}, "old", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := resets.Issue(context.Background(), crypto.HashSHA256(newToken), u.ID, time.Now().Add(time.Hour), MailIntent{}, "new", 0); err != nil {
		t.Fatal(err)
	}
	if err := uc.ResetPassword(context.Background(), oldToken, "new-password-1"); apierr.From(err).Code != apierr.ConfirmTokenInvalid {
		t.Fatalf("superseded token must fail, got %v", err)
	}

	legacyToken := "rst_legacy"
	legacyHash := crypto.HashSHA256(legacyToken)
	resets.byHash[legacyHash] = u.ID
	resets.expiry[legacyHash] = time.Now().Add(time.Hour)
	if err := uc.ResetPassword(context.Background(), newToken, "new-password-2"); err != nil {
		t.Fatal(err)
	}
	if err := uc.ResetPassword(context.Background(), legacyToken, "new-password-3"); apierr.From(err).Code != apierr.ConfirmTokenInvalid {
		t.Fatalf("successful reset must invalidate every token for the user, got %v", err)
	}
}

func TestResetPasswordRejectsExpiredToken(t *testing.T) {
	uc, repo, _, resets, _, _ := newPasswordUsecase()
	u := &User{ID: 20, Email: "expired@example.com", Status: "active"}
	repo.users[u.Email] = u
	repo.byID[u.ID] = u
	token := "rst_expired"
	if _, err := resets.Issue(context.Background(), crypto.HashSHA256(token), u.ID, time.Now().Add(-time.Second), MailIntent{}, "expired", 0); err != nil {
		t.Fatal(err)
	}
	if err := uc.ResetPassword(context.Background(), token, "new-password-4"); apierr.From(err).Code != apierr.ConfirmTokenInvalid {
		t.Fatalf("expired token must fail, got %v", err)
	}
}

func TestChangePasswordVerifiesCurrentAndDelegatesAtomicUpdate(t *testing.T) {
	uc, repo, _, _, _, _ := newPasswordUsecase()
	oldHash, _ := crypto.HashPassword("correct1horse")
	u := &User{ID: 11, Email: "c@d.com", Status: "active"}
	u.SetPasswordHash(oldHash)
	repo.users["c@d.com"] = u
	repo.byID[11] = u
	if _, err := uc.ChangePassword(context.Background(), 11, "wrong", "brand-new-1", "h_current"); apierr.From(err).Code != apierr.InvalidCredentials {
		t.Fatalf("wrong current password must return INVALID_CREDENTIALS, got %v", err)
	}
	if _, err := uc.ChangePassword(context.Background(), 11, "correct1horse", "correct1horse", "h_current"); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("same-password change must be VALIDATION_FAILED, got %v", err)
	}
	if _, err := uc.ChangePassword(context.Background(), 11, "correct1horse", "brand-new-1", "h_current"); err != nil {
		t.Fatalf("ChangePassword error = %v", err)
	}
}

func TestCloseAccountRequiresConfirmAndBlocksLogin(t *testing.T) {
	uc, repo, sess, _, closures, _ := newPasswordUsecase()
	hash, _ := crypto.HashPassword("correct1horse")
	u := &User{ID: 13, Email: "z@z.com", Status: "active"}
	u.SetPasswordHash(hash)
	repo.users["z@z.com"] = u
	repo.byID[13] = u
	sess.byHash["h"] = &SessionRecord{ID: 200, UserID: 13, RefreshTokenHash: "h"}

	if _, err := uc.CloseAccount(context.Background(), 13, CloseInput{Confirm: "wrong"}); apierr.From(err).Code != apierr.ConfirmTokenInvalid {
		t.Fatalf("wrong confirm must return CONFIRM_TOKEN_INVALID, got %v", err)
	}
	closure, err := uc.CloseAccount(context.Background(), 13, CloseInput{Confirm: "DELETE", Reason: "moving on"})
	if err != nil {
		t.Fatalf("CloseAccount error = %v", err)
	}
	if closure == nil || closure.Status != "pending" {
		t.Fatalf("expected pending closure, got %+v", closure)
	}
	if u.Status != "closing" {
		t.Fatalf("user status must flip to closing, got %q", u.Status)
	}
	if sess.revokeAll != 13 {
		t.Fatalf("closure must revoke all sessions")
	}
	// Login must fail while closing.
	if _, err := uc.Login(context.Background(), LoginInput{Email: "z@z.com", Password: "correct1horse"}); apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("login must be blocked while closing, got %v", err)
	}
	// Idempotent second call returns the same request.
	closure2, _ := uc.CloseAccount(context.Background(), 13, CloseInput{Confirm: "DELETE"})
	if closure2.ID != closure.ID {
		t.Fatalf("second close call must be idempotent, got %d vs %d", closure2.ID, closure.ID)
	}
	if closures.created == nil {
		t.Fatalf("closureTestRepo.Create should have recorded the request")
	}
}
