package biz

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
)

type authTestRepo struct {
	users     map[string]*User
	byID      map[int64]*User
	nextID    int64
	lastLogin int64
}

func newAuthTestRepo() *authTestRepo {
	return &authTestRepo{users: map[string]*User{}, byID: map[int64]*User{}, nextID: 100}
}

func (r *authTestRepo) CreateUser(_ context.Context, in NewUserInput) (*User, error) {
	r.nextID++
	u := &User{ID: r.nextID, Email: in.Email, Name: in.Name, Status: "active", Role: RoleMember,
		AccessStatus: AccessActive, Locale: in.Locale, LocaleConfirmedAt: in.LocaleConfirmedAt,
		Timezone: in.Timezone, IsProfileComplete: true}
	u.SetPasswordHash(in.PasswordHash)
	r.users[in.Email], r.byID[u.ID] = u, u
	return u, nil
}
func (r *authTestRepo) BootstrapRequired(context.Context) (bool, error) {
	return len(r.users) == 0, nil
}
func (r *authTestRepo) CreateBootstrapAdmin(ctx context.Context, in NewUserInput) (*User, error) {
	if len(r.users) != 0 {
		return nil, ErrBootstrapUnavailable
	}
	u, err := r.CreateUser(ctx, in)
	if u != nil {
		u.Role = RoleAdmin
	}
	return u, err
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
	if v, ok := fields["email"].(string); ok {
		u.Email = v
	}
	if v, ok := fields["email_normalized"].(string); ok {
		delete(r.users, u.Email)
		u.Email = v
		r.users[v] = u
	}
	if v, ok := fields["name"].(string); ok {
		u.Name = v
	}
	if v, ok := fields["account_contact"].(string); ok {
		u.AccountContact = v
	}
	if v, ok := fields["billing_contact"].(string); ok {
		u.BillingContact = v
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
		now := time.Now()
		u.PasswordChangedAt = &now
	}
	return nil
}

type sessionTestRepo struct {
	byHash       map[string]*SessionRecord
	loginDevices []LoginDeviceRecord
	revokeAll    int64
	createErr    error
}

func newSessionTestRepo() *sessionTestRepo {
	return &sessionTestRepo{byHash: map[string]*SessionRecord{}}
}
func (r *sessionTestRepo) CreateRoot(_ context.Context, s *SessionRecord) error {
	if r.createErr != nil {
		return r.createErr
	}
	clone := *s
	r.byHash[s.RefreshTokenHash] = &clone
	return nil
}
func (r *sessionTestRepo) Rotate(_ context.Context, oldID int64, replacement *SessionRecord) (bool, error) {
	if r.createErr != nil {
		return false, r.createErr
	}
	var old *SessionRecord
	for _, s := range r.byHash {
		if s.ID == oldID {
			old = s
			break
		}
	}
	if old == nil || old.RevokedAt != nil || time.Now().After(old.ExpiresAt) {
		return false, nil
	}
	now := time.Now()
	old.RevokedAt = &now
	clone := *replacement
	r.byHash[clone.RefreshTokenHash] = &clone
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
	for hash, s := range r.byHash {
		if s.UserID == userID && hash != keepHash {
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
	out := make([]LoginDeviceRecord, 0, limit)
	for i := len(r.loginDevices) - 1; i >= 0 && len(out) < limit; i-- {
		if r.loginDevices[i].UserID == userID {
			out = append(out, r.loginDevices[i])
		}
	}
	return out, nil
}

func newTestAuthUsecase() (*AuthUsecase, *authTestRepo, *sessionTestRepo) {
	repo, sessions := newAuthTestRepo(), newSessionTestRepo()
	auth := &conf.Auth{JWTSecret: "test-secret", JWTExpireMinutes: 30, RefreshExpireDays: 7}
	return NewAuthUsecase(repo, sessions, nil, auth, log.NewStdLogger(io.Discard)), repo, sessions
}

func addPasswordUser(t *testing.T, repo *authTestRepo, email, password string) *User {
	t.Helper()
	hash, err := crypto.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	u, err := repo.CreateUser(context.Background(), NewUserInput{Email: email, Name: "Member", PasswordHash: hash, Locale: UserLocaleEnglish, Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestBootstrapAdminCreatesPasswordAccountWithoutSession(t *testing.T) {
	uc, repo, sessions := newTestAuthUsecase()
	if err := uc.BootstrapAdmin(context.Background(), BootstrapInput{Name: "Admin", Email: "Admin@Example.com", Password: "strong-pass-1", Locale: UserLocaleEnglish}); err != nil {
		t.Fatal(err)
	}
	u := repo.users["admin@example.com"]
	if u == nil || u.Role != RoleAdmin || !u.HasPassword {
		t.Fatalf("bootstrap user = %#v", u)
	}
	if len(sessions.byHash) != 0 {
		t.Fatal("bootstrap must not create a session")
	}
	if err := uc.BootstrapAdmin(context.Background(), BootstrapInput{Name: "Other", Email: "other@example.com", Password: "strong-pass-2"}); apierr.From(err).Code != apierr.BootstrapCompleted {
		t.Fatalf("second bootstrap error = %v", err)
	}
}

func TestPasswordLoginAndBadPassword(t *testing.T) {
	uc, repo, sessions := newTestAuthUsecase()
	u := addPasswordUser(t, repo, "member@example.com", "correct-pass-1")
	if _, err := uc.Login(context.Background(), LoginInput{Email: u.Email, Password: "wrong"}); apierr.From(err).Code != apierr.InvalidCredentials {
		t.Fatalf("bad password error = %v", err)
	}
	pair, err := uc.Login(context.Background(), LoginInput{Email: u.Email, Password: "correct-pass-1", Remember: true})
	if err != nil {
		t.Fatal(err)
	}
	if pair.AccessToken == "" || pair.RefreshToken == "" || repo.lastLogin != u.ID || len(sessions.byHash) != 1 {
		t.Fatalf("login result = %#v", pair)
	}
}

func TestLoginRejectsSuspendedAccess(t *testing.T) {
	uc, repo, _ := newTestAuthUsecase()
	u := addPasswordUser(t, repo, "member@example.com", "correct-pass-1")
	u.AccessStatus = AccessSuspended
	if _, err := uc.Login(context.Background(), LoginInput{Email: u.Email, Password: "correct-pass-1"}); apierr.From(err).Code != apierr.AccountSuspended {
		t.Fatalf("error = %v", err)
	}
}

func TestRefreshRotationReuseRevokesAllSessions(t *testing.T) {
	uc, repo, sessions := newTestAuthUsecase()
	u := addPasswordUser(t, repo, "member@example.com", "correct-pass-1")
	pair, err := uc.Login(context.Background(), LoginInput{Email: u.Email, Password: "correct-pass-1"})
	if err != nil {
		t.Fatal(err)
	}
	replacement, err := uc.Refresh(context.Background(), pair.RefreshToken, DeviceMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	if replacement.RefreshToken == pair.RefreshToken {
		t.Fatal("refresh token was not rotated")
	}
	if _, err := uc.Refresh(context.Background(), pair.RefreshToken, DeviceMetadata{}); apierr.From(err).Code != apierr.InvalidToken {
		t.Fatalf("reuse error = %v", err)
	}
	if sessions.revokeAll != u.ID {
		t.Fatalf("revokeAll = %d", sessions.revokeAll)
	}
}

func TestChangePasswordRequiresOldPassword(t *testing.T) {
	uc, repo, _ := newTestAuthUsecase()
	u := addPasswordUser(t, repo, "member@example.com", "correct-pass-1")
	if _, err := uc.Login(context.Background(), LoginInput{Email: u.Email, Password: "correct-pass-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := uc.ChangePassword(context.Background(), u.ID, "wrong", "new-correct-pass-2", ""); apierr.From(err).Code != apierr.InvalidCredentials {
		t.Fatalf("wrong current error = %v", err)
	}
	if _, err := uc.ChangePassword(context.Background(), u.ID, "correct-pass-1", "new-correct-pass-2", ""); err != nil {
		t.Fatal(err)
	}
	if !crypto.CheckPassword("new-correct-pass-2", u.passwordHash()) {
		t.Fatal("new password hash was not stored")
	}
}

func TestChangeEmailRequiresCurrentPassword(t *testing.T) {
	uc, repo, _ := newTestAuthUsecase()
	u := addPasswordUser(t, repo, "member@example.com", "correct-pass-1")
	if _, err := uc.ChangeEmail(context.Background(), u.ID, "new@example.com", ""); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("empty current password error = %v", err)
	}
	if _, err := uc.ChangeEmail(context.Background(), u.ID, "new@example.com", "wrong"); apierr.From(err).Code != apierr.InvalidCredentials {
		t.Fatalf("wrong current password error = %v", err)
	}
	if _, err := uc.ChangeEmail(context.Background(), u.ID, "not-an-email", "correct-pass-1"); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("invalid email error = %v", err)
	}
	if _, err := uc.ChangeEmail(context.Background(), u.ID, "Member@Example.com", "correct-pass-1"); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("unchanged email error = %v", err)
	}
	got, err := uc.ChangeEmail(context.Background(), u.ID, "New@Example.com", "correct-pass-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Email != "new@example.com" {
		t.Fatalf("changed email = %q", got.Email)
	}
	if _, err := uc.Login(context.Background(), LoginInput{Email: "new@example.com", Password: "correct-pass-1"}); err != nil {
		t.Fatalf("login with new email = %v", err)
	}
}

func TestUpdateProfileAndLocale(t *testing.T) {
	uc, repo, _ := newTestAuthUsecase()
	u := addPasswordUser(t, repo, "member@example.com", "correct-pass-1")
	name, contact := "Renamed", "ops@example.com"
	got, err := uc.UpdateProfile(context.Background(), u.ID, UpdateProfileInput{Name: &name, AccountContact: &contact})
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != name || got.AccountContact != contact {
		t.Fatalf("profile = %#v", got)
	}
	got, err = uc.UpdateLocale(context.Background(), u.ID, UserLocaleChinese)
	if err != nil {
		t.Fatal(err)
	}
	if got.Locale != UserLocaleChinese || got.LocaleConfirmedAt == nil {
		t.Fatalf("locale = %#v", got)
	}
}
