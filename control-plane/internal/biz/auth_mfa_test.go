package biz

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
	"github.com/pquerna/otp/totp"
)

const testMFAKey = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type mfaTestRepo struct {
	active        *MFAFactor
	pending       *MFAFactor
	challenge     *MFAChallenge
	challengeUsed bool
	lastStep      *int64
	recovery      map[string]bool
	session       *SessionRecord
	revoked       bool
}

var _ MFARepo = (*mfaTestRepo)(nil)

func (r *mfaTestRepo) GetActiveFactor(context.Context, int64) (*MFAFactor, error) {
	return r.active, nil
}
func (r *mfaTestRepo) GetPendingFactor(context.Context, int64) (*MFAFactor, error) {
	return r.pending, nil
}
func (r *mfaTestRepo) ReplacePendingFactor(_ context.Context, factor MFAFactor) error {
	r.pending = &factor
	return nil
}
func (r *mfaTestRepo) ActivateFactor(_ context.Context, _ int64, _ int64, step int64, hashes []string) error {
	r.active = r.pending
	r.active.Status = "active"
	r.active.LastAcceptedStep = &step
	r.pending = nil
	r.recovery = map[string]bool{}
	for _, hash := range hashes {
		r.recovery[hash] = true
	}
	r.revoked = true
	return nil
}
func (r *mfaTestRepo) CreateLoginChallenge(_ context.Context, challenge MFAChallenge) error {
	r.challenge = &challenge
	r.challengeUsed = false
	return nil
}
func (r *mfaTestRepo) GetLoginChallenge(_ context.Context, hash string, now time.Time) (*MFAChallenge, *MFAFactor, error) {
	if r.challenge == nil || r.challenge.TokenHash != hash || r.challengeUsed || !now.Before(r.challenge.ExpiresAt) {
		return nil, nil, nil
	}
	return r.challenge, r.active, nil
}
func (r *mfaTestRepo) RecordLoginFailure(context.Context, string, int) error { return nil }
func (r *mfaTestRepo) CompleteLogin(_ context.Context, hash string, step *int64, recoveryHash string, session *SessionRecord) (bool, error) {
	if r.challenge == nil || r.challenge.TokenHash != hash || r.challengeUsed {
		return false, nil
	}
	if step != nil {
		if r.lastStep != nil && *step <= *r.lastStep {
			return false, nil
		}
		copyStep := *step
		r.lastStep = &copyStep
	} else if !r.recovery[recoveryHash] {
		return false, nil
	} else {
		delete(r.recovery, recoveryHash)
	}
	r.challengeUsed = true
	r.session = session
	return true, nil
}
func (r *mfaTestRepo) DisableFactor(context.Context, int64, *int64, string) (bool, error) {
	r.active = nil
	r.revoked = true
	return true, nil
}
func (r *mfaTestRepo) RegenerateRecoveryCodes(_ context.Context, _ int64, _ *int64, _ string, hashes []string) (bool, error) {
	r.recovery = map[string]bool{}
	for _, hash := range hashes {
		r.recovery[hash] = true
	}
	r.revoked = true
	return true, nil
}
func (r *mfaTestRepo) RecoveryCodesRemaining(context.Context, int64) (int, error) {
	return len(r.recovery), nil
}

func newMFAAuthUsecase(t *testing.T) (*AuthUsecase, *authTestRepo, *sessionTestRepo, *mfaTestRepo, string) {
	t.Helper()
	authRepo := newAuthTestRepo()
	sessions := newSessionTestRepo()
	mfa := &mfaTestRepo{}
	hash, err := crypto.HashPassword("Password!123")
	if err != nil {
		t.Fatal(err)
	}
	user := &User{
		ID: 7, Email: "user@example.com", Name: "User", Status: "active",
		DefaultWorkspaceID: 9, IsProfileComplete: true,
	}
	user.SetPasswordHash(hash)
	authRepo.users[user.Email] = user
	authRepo.byID[user.ID] = user

	secret := "JBSWY3DPEHPK3PXP"
	ciphertext, err := crypto.EncryptWithAAD(secret, testMFAKey, mfaFactorAAD(user.ID, 11))
	if err != nil {
		t.Fatal(err)
	}
	mfa.active = &MFAFactor{
		ID: 11, UserID: user.ID, Status: "active",
		SecretCiphertext: mfaCipherMarker + ciphertext,
	}
	uc := NewAuthUsecase(
		authRepo, sessions, nil, nil, nil, nil, nil, nil, mfa,
		&conf.Auth{JWTSecret: "test-secret", RefreshExpireDays: 7, MFAEncryptKey: testMFAKey},
		log.NewStdLogger(io.Discard),
	)
	return uc, authRepo, sessions, mfa, secret
}

func TestPasswordLoginWithMFAIssuesChallengeBeforeSession(t *testing.T) {
	uc, authRepo, sessions, mfa, _ := newMFAAuthUsecase(t)
	result, err := uc.Login(context.Background(), LoginInput{
		Email: "user@example.com", Password: "Password!123", Remember: true,
		Device: DeviceMetadata{DeviceKeyHash: "device"},
	})
	if err != nil {
		t.Fatalf("Login() error = %v", err)
	}
	if result.AuthenticationState != "mfa_required" || result.TokenPair != nil || result.ChallengeToken == "" {
		t.Fatalf("Login() result = %#v", result)
	}
	if authRepo.lastLogin != 0 || len(sessions.byHash) != 0 || mfa.challenge == nil {
		t.Fatalf("first factor created side effects: last_login=%d sessions=%d challenge=%#v", authRepo.lastLogin, len(sessions.byHash), mfa.challenge)
	}
}

func TestMFAChallengeCreatesSessionOnceAndRejectsStepReplay(t *testing.T) {
	uc, _, _, mfa, secret := newMFAAuthUsecase(t)
	first, err := uc.Login(context.Background(), LoginInput{
		Email: "user@example.com", Password: "Password!123", Remember: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	pair, err := uc.VerifyMFAChallenge(context.Background(), first.ChallengeToken, code)
	if err != nil {
		t.Fatalf("VerifyMFAChallenge() error = %v", err)
	}
	if pair.AccessToken == "" || pair.RefreshToken == "" || mfa.session == nil {
		t.Fatalf("pair=%#v session=%#v", pair, mfa.session)
	}
	if _, err := uc.VerifyMFAChallenge(context.Background(), first.ChallengeToken, code); err == nil {
		t.Fatal("reused challenge unexpectedly succeeded")
	}

	second, err := uc.Login(context.Background(), LoginInput{
		Email: "user@example.com", Password: "Password!123",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := uc.VerifyMFAChallenge(context.Background(), second.ChallengeToken, code); err == nil {
		t.Fatal("same TOTP time-step unexpectedly succeeded twice")
	}
}

func TestMFARecoveryCodeIsSingleUse(t *testing.T) {
	uc, _, _, mfa, _ := newMFAAuthUsecase(t)
	recovery := "abcd-ef01-2345-6789-abcd"
	mfa.recovery = map[string]bool{crypto.HashSHA256(recovery): true}
	first, err := uc.Login(context.Background(), LoginInput{
		Email: "user@example.com", Password: "Password!123",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := uc.VerifyMFAChallenge(context.Background(), first.ChallengeToken, recovery); err != nil {
		t.Fatalf("recovery login error = %v", err)
	}
	second, err := uc.Login(context.Background(), LoginInput{
		Email: "user@example.com", Password: "Password!123",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := uc.VerifyMFAChallenge(context.Background(), second.ChallengeToken, recovery); err == nil {
		t.Fatal("recovery code unexpectedly succeeded twice")
	}
}

func TestMFAEnrollmentRequiresPasswordReauthenticationAndBindsSession(t *testing.T) {
	uc, _, sessions, mfa, _ := newMFAAuthUsecase(t)
	mfa.active = nil
	session := &SessionRecord{
		ID: 99, UserID: 7, RefreshTokenHash: "current", ExpiresAt: time.Now().Add(time.Hour),
		CreatedAt: time.Now(),
	}
	sessions.byHash[session.RefreshTokenHash] = session

	if _, err := uc.StartMFAEnrollment(context.Background(), 7, session.ID, "wrong"); err == nil {
		t.Fatal("enrollment accepted an invalid current password")
	}
	if mfa.pending != nil {
		t.Fatal("failed reauthentication created a pending factor")
	}
	enrollment, err := uc.StartMFAEnrollment(context.Background(), 7, session.ID, "Password!123")
	if err != nil {
		t.Fatalf("StartMFAEnrollment() error = %v", err)
	}
	if enrollment.Secret == "" || enrollment.OTPAuthURI == "" || mfa.pending == nil {
		t.Fatalf("enrollment=%#v pending=%#v", enrollment, mfa.pending)
	}
	if mfa.pending.EnrollmentSessionID != session.ID || mfa.pending.ExpiresAt == nil {
		t.Fatalf("pending factor is not session-bound/expiring: %#v", mfa.pending)
	}
	code, err := totp.GenerateCode(enrollment.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := uc.ConfirmMFAEnrollment(context.Background(), 7, session.ID+1, code); err == nil {
		t.Fatal("another session confirmed the pending factor")
	}
	recoveryCodes, err := uc.ConfirmMFAEnrollment(context.Background(), 7, session.ID, code)
	if err != nil {
		t.Fatalf("ConfirmMFAEnrollment() error = %v", err)
	}
	if len(recoveryCodes) != mfaRecoveryCount || !mfa.revoked || mfa.active == nil {
		t.Fatalf("codes=%d revoked=%v active=%#v", len(recoveryCodes), mfa.revoked, mfa.active)
	}
}

func TestOAuthOnlyMFAEnrollmentRequiresFreshUnrefreshedRootSession(t *testing.T) {
	uc, authRepo, sessions, mfa, _ := newMFAAuthUsecase(t)
	mfa.active = nil
	authRepo.byID[7].SetPasswordHash(oauthOnlyPasswordHash)
	root := &SessionRecord{
		ID: 100, UserID: 7, RefreshTokenHash: "oauth-root",
		ExpiresAt: time.Now().Add(time.Hour), CreatedAt: time.Now(),
	}
	sessions.byHash[root.RefreshTokenHash] = root
	if _, err := uc.StartMFAEnrollment(context.Background(), 7, root.ID, ""); err != nil {
		t.Fatalf("fresh OAuth root session rejected: %v", err)
	}

	mfa.pending = nil
	refreshed := &SessionRecord{
		ID: 101, UserID: 7, RefreshTokenHash: "oauth-refreshed", ParentTokenHash: "parent",
		ExpiresAt: time.Now().Add(time.Hour), CreatedAt: time.Now(),
	}
	sessions.byHash[refreshed.RefreshTokenHash] = refreshed
	if _, err := uc.StartMFAEnrollment(context.Background(), 7, refreshed.ID, ""); err == nil {
		t.Fatal("refreshed OAuth session unexpectedly satisfied enrollment reauthentication")
	}
}

func TestMFASettingsChangesRevokeAllSessions(t *testing.T) {
	uc, _, _, mfa, _ := newMFAAuthUsecase(t)
	code := "abcd-ef01-2345-6789-abcd"
	mfa.recovery = map[string]bool{crypto.HashSHA256(code): true}
	if _, err := uc.RegenerateMFARecoveryCodes(context.Background(), 7, code); err != nil {
		t.Fatalf("RegenerateMFARecoveryCodes() error = %v", err)
	}
	if !mfa.revoked || len(mfa.recovery) != mfaRecoveryCount {
		t.Fatalf("regenerate revoked=%v codes=%d", mfa.revoked, len(mfa.recovery))
	}

	mfa.revoked = false
	disableCode := "1234-5678-90ab-cdef-1234"
	mfa.recovery[crypto.HashSHA256(disableCode)] = true
	if err := uc.DisableMFA(context.Background(), 7, disableCode); err != nil {
		t.Fatalf("DisableMFA() error = %v", err)
	}
	if !mfa.revoked || mfa.active != nil {
		t.Fatalf("disable revoked=%v active=%#v", mfa.revoked, mfa.active)
	}
}
