package biz

import (
	"context"
	"crypto/subtle"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

const (
	mfaCipherMarker   = "mfa:v1:"
	mfaChallengeTTL   = 5 * time.Minute
	mfaMaxAttempts    = 5
	mfaRecoveryCount  = 10
	mfaOAuthReauthTTL = 10 * time.Minute
)

type MFAFactor struct {
	ID                  int64
	UserID              int64
	Status              string
	SecretCiphertext    string
	EnrollmentSessionID int64
	LastAcceptedStep    *int64
	ExpiresAt           *time.Time
	CreatedAt           time.Time
}

type MFAChallenge struct {
	TokenHash string
	UserID    int64
	Remember  bool
	Device    DeviceMetadata
	Attempts  int
	ExpiresAt time.Time
	CreatedAt time.Time
}

type MFARepo interface {
	GetActiveFactor(ctx context.Context, userID int64) (*MFAFactor, error)
	GetPendingFactor(ctx context.Context, userID int64) (*MFAFactor, error)
	ReplacePendingFactor(ctx context.Context, factor MFAFactor) error
	ActivateFactor(ctx context.Context, userID, factorID, acceptedStep int64, recoveryHashes []string) error
	CreateLoginChallenge(ctx context.Context, challenge MFAChallenge) error
	GetLoginChallenge(ctx context.Context, tokenHash string, now time.Time) (*MFAChallenge, *MFAFactor, error)
	RecordLoginFailure(ctx context.Context, tokenHash string, maxAttempts int) error
	CompleteLogin(ctx context.Context, tokenHash string, acceptedStep *int64, recoveryHash string, session *SessionRecord) (bool, error)
	DisableFactor(ctx context.Context, userID int64, acceptedStep *int64, recoveryHash string) (bool, error)
	RegenerateRecoveryCodes(ctx context.Context, userID int64, acceptedStep *int64, recoveryHash string, hashes []string) (bool, error)
	RecoveryCodesRemaining(ctx context.Context, userID int64) (int, error)
}

type AuthenticationResult struct {
	*TokenPair
	AuthenticationState string
	ChallengeToken      string
	ChallengeExpiresIn  int64
}

type MFAEnrollment struct {
	Secret     string
	OTPAuthURI string
}

func (uc *AuthUsecase) activeMFAFactor(ctx context.Context, userID int64) (*MFAFactor, error) {
	if uc.mfa == nil {
		return nil, nil
	}
	return uc.mfa.GetActiveFactor(ctx, userID)
}

func (uc *AuthUsecase) createMFAChallenge(ctx context.Context, user *User, remember bool, device DeviceMetadata) (*AuthenticationResult, error) {
	raw, record, err := uc.prepareMFAChallenge(user.ID, remember, device)
	if err != nil {
		return nil, err
	}
	if err := uc.mfa.CreateLoginChallenge(ctx, record); err != nil {
		return nil, apierr.New(apierr.InternalError, "create mfa challenge").WithCause(err)
	}
	return mfaRequiredResult(raw), nil
}

func (uc *AuthUsecase) prepareMFAChallenge(userID int64, remember bool, device DeviceMetadata) (string, MFAChallenge, error) {
	raw, err := crypto.GenerateRandomToken(32)
	if err != nil {
		return "", MFAChallenge{}, apierr.New(apierr.InternalError, "generate mfa challenge").WithCause(err)
	}
	token := "mfa_" + raw
	now := time.Now()
	return token, MFAChallenge{
		TokenHash: crypto.HashSHA256(token), UserID: userID, Remember: remember,
		Device: device, ExpiresAt: now.Add(mfaChallengeTTL), CreatedAt: now,
	}, nil
}

func mfaRequiredResult(token string) *AuthenticationResult {
	return &AuthenticationResult{
		AuthenticationState: "mfa_required",
		ChallengeToken:      token,
		ChallengeExpiresIn:  int64(mfaChallengeTTL / time.Second),
	}
}

func authenticatedResult(pair *TokenPair) *AuthenticationResult {
	return &AuthenticationResult{TokenPair: pair, AuthenticationState: "authenticated"}
}

func (uc *AuthUsecase) StartMFAEnrollment(ctx context.Context, userID, sessionID int64, currentPassword string) (*MFAEnrollment, error) {
	if uc.mfa == nil || uc.auth == nil || strings.TrimSpace(uc.auth.MFAEncryptKey) == "" {
		return nil, apierr.New(apierr.InternalError, "mfa encryption is not configured")
	}
	if active, err := uc.mfa.GetActiveFactor(ctx, userID); err != nil {
		return nil, err
	} else if active != nil {
		return nil, apierr.New(apierr.MFAAlreadyEnabled, "mfa is already enabled")
	}
	user, err := uc.repo.GetUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "user not found")
	}
	session, err := uc.sessions.GetByID(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if session == nil || session.UserID != userID || session.RevokedAt != nil || !time.Now().Before(session.ExpiresAt) {
		return nil, apierr.New(apierr.InvalidToken, "mfa enrollment requires an active session")
	}
	if user.HasPassword {
		if !crypto.CheckPassword(currentPassword, user.passwordHash()) {
			return nil, apierr.New(apierr.InvalidCredentials, "current password is invalid")
		}
	} else if session.ParentTokenHash != "" || time.Since(session.CreatedAt) < 0 || time.Since(session.CreatedAt) > mfaOAuthReauthTTL {
		return nil, apierr.New(apierr.InvalidCredentials, "mfa enrollment requires a fresh oauth login")
	}
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer: "Gateway Control Plane", AccountName: user.Email, Period: 30, SecretSize: 20,
		Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1,
	})
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "generate totp secret").WithCause(err)
	}
	factorID := newID()
	ciphertext, err := crypto.EncryptWithAAD(key.Secret(), uc.auth.MFAEncryptKey, mfaFactorAAD(userID, factorID))
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "encrypt totp secret").WithCause(err)
	}
	factor := MFAFactor{
		ID: factorID, UserID: userID, Status: "pending", EnrollmentSessionID: sessionID,
		SecretCiphertext: mfaCipherMarker + ciphertext, CreatedAt: time.Now(),
	}
	expiresAt := time.Now().Add(mfaOAuthReauthTTL)
	factor.ExpiresAt = &expiresAt
	if err := uc.mfa.ReplacePendingFactor(ctx, factor); err != nil {
		return nil, apierr.New(apierr.InternalError, "save pending mfa factor").WithCause(err)
	}
	return &MFAEnrollment{Secret: key.Secret(), OTPAuthURI: key.URL()}, nil
}

func (uc *AuthUsecase) ConfirmMFAEnrollment(ctx context.Context, userID, sessionID int64, code string) ([]string, error) {
	factor, err := uc.mfa.GetPendingFactor(ctx, userID)
	if err != nil {
		return nil, err
	}
	if factor == nil || factor.EnrollmentSessionID != sessionID {
		return nil, apierr.New(apierr.MFANotEnabled, "pending mfa enrollment not found")
	}
	step, err := uc.validateTOTP(factor, code, time.Now())
	if err != nil {
		return nil, err
	}
	codes, hashes, err := generateRecoveryCodes()
	if err != nil {
		return nil, err
	}
	if err := uc.mfa.ActivateFactor(ctx, userID, factor.ID, step, hashes); err != nil {
		return nil, apierr.New(apierr.InternalError, "activate mfa factor").WithCause(err)
	}
	return codes, nil
}

func (uc *AuthUsecase) VerifyMFAChallenge(ctx context.Context, token, code string) (*TokenPair, error) {
	tokenHash := crypto.HashSHA256(strings.TrimSpace(token))
	challenge, factor, err := uc.mfa.GetLoginChallenge(ctx, tokenHash, time.Now())
	if err != nil {
		return nil, err
	}
	if challenge == nil || factor == nil {
		return nil, apierr.New(apierr.MFAChallengeInvalid, "mfa challenge is invalid or expired")
	}
	step, recoveryHash, verifyErr := uc.verifyFactorCode(factor, code)
	if verifyErr != nil {
		_ = uc.mfa.RecordLoginFailure(ctx, tokenHash, mfaMaxAttempts)
		return nil, verifyErr
	}
	user, err := uc.repo.GetUserByID(ctx, challenge.UserID)
	if err != nil {
		return nil, err
	}
	if user == nil || user.Status != "active" {
		return nil, apierr.New(apierr.MFAChallengeInvalid, "mfa challenge user is inactive")
	}
	pair, session, err := uc.prepareIssuedTokenPair(user, challenge.Remember, challenge.Device)
	if err != nil {
		return nil, err
	}
	session.MFAAuthenticated = true
	ok, err := uc.mfa.CompleteLogin(ctx, tokenHash, step, recoveryHash, session)
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "complete mfa login").WithCause(err)
	}
	if !ok {
		_ = uc.mfa.RecordLoginFailure(ctx, tokenHash, mfaMaxAttempts)
		return nil, apierr.New(apierr.MFACodeInvalid, "mfa code is invalid or already used")
	}
	now := time.Now()
	user.LastLoginAt = &now
	pair.User = user
	return pair, nil
}

func (uc *AuthUsecase) DisableMFA(ctx context.Context, userID int64, code string) error {
	factor, err := uc.mfa.GetActiveFactor(ctx, userID)
	if err != nil {
		return err
	}
	if factor == nil {
		return apierr.New(apierr.MFANotEnabled, "mfa is not enabled")
	}
	step, recoveryHash, err := uc.verifyFactorCode(factor, code)
	if err != nil {
		return err
	}
	ok, err := uc.mfa.DisableFactor(ctx, userID, step, recoveryHash)
	if err != nil {
		return apierr.New(apierr.InternalError, "disable mfa").WithCause(err)
	}
	if !ok {
		return apierr.New(apierr.MFACodeInvalid, "mfa code is invalid or already used")
	}
	return nil
}

func (uc *AuthUsecase) RegenerateMFARecoveryCodes(ctx context.Context, userID int64, code string) ([]string, error) {
	factor, err := uc.mfa.GetActiveFactor(ctx, userID)
	if err != nil {
		return nil, err
	}
	if factor == nil {
		return nil, apierr.New(apierr.MFANotEnabled, "mfa is not enabled")
	}
	step, recoveryHash, err := uc.verifyFactorCode(factor, code)
	if err != nil {
		return nil, err
	}
	codes, hashes, err := generateRecoveryCodes()
	if err != nil {
		return nil, err
	}
	ok, err := uc.mfa.RegenerateRecoveryCodes(ctx, userID, step, recoveryHash, hashes)
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "regenerate mfa recovery codes").WithCause(err)
	}
	if !ok {
		return nil, apierr.New(apierr.MFACodeInvalid, "mfa code is invalid or already used")
	}
	return codes, nil
}

func (uc *AuthUsecase) verifyFactorCode(factor *MFAFactor, code string) (*int64, string, error) {
	trimmed := strings.TrimSpace(code)
	if len(trimmed) == 6 {
		step, err := uc.validateTOTP(factor, trimmed, time.Now())
		if err != nil {
			return nil, "", err
		}
		return &step, "", nil
	}
	if trimmed != "" {
		return nil, crypto.HashSHA256(trimmed), nil
	}
	return nil, "", apierr.New(apierr.MFACodeInvalid, "mfa code is invalid")
}

func (uc *AuthUsecase) validateTOTP(factor *MFAFactor, code string, now time.Time) (int64, error) {
	if factor == nil || !strings.HasPrefix(factor.SecretCiphertext, mfaCipherMarker) {
		return 0, apierr.New(apierr.InternalError, "mfa factor ciphertext is invalid")
	}
	secret, err := crypto.DecryptWithAAD(
		strings.TrimPrefix(factor.SecretCiphertext, mfaCipherMarker),
		uc.auth.MFAEncryptKey,
		mfaFactorAAD(factor.UserID, factor.ID),
	)
	if err != nil {
		return 0, apierr.New(apierr.InternalError, "decrypt mfa factor").WithCause(err)
	}
	currentStep := now.Unix() / 30
	opts := totp.ValidateOpts{Period: 30, Skew: 0, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1}
	for _, candidateStep := range []int64{currentStep, currentStep - 1, currentStep + 1} {
		candidate, genErr := totp.GenerateCodeCustom(secret, time.Unix(candidateStep*30, 0), opts)
		if genErr != nil {
			return 0, apierr.New(apierr.InternalError, "generate totp code").WithCause(genErr)
		}
		if subtle.ConstantTimeCompare([]byte(candidate), []byte(code)) == 1 {
			if factor.LastAcceptedStep != nil && candidateStep <= *factor.LastAcceptedStep {
				return 0, apierr.New(apierr.MFACodeInvalid, "totp code was already used")
			}
			return candidateStep, nil
		}
	}
	return 0, apierr.New(apierr.MFACodeInvalid, "mfa code is invalid")
}

func mfaFactorAAD(userID, factorID int64) []byte {
	return []byte("gateway-control-plane:mfa:totp:" + strconv.FormatInt(userID, 10) + ":" + strconv.FormatInt(factorID, 10))
}

func generateRecoveryCodes() ([]string, []string, error) {
	codes := make([]string, 0, mfaRecoveryCount)
	hashes := make([]string, 0, mfaRecoveryCount)
	for range mfaRecoveryCount {
		raw, err := crypto.GenerateRandomToken(10)
		if err != nil {
			return nil, nil, apierr.New(apierr.InternalError, "generate recovery code").WithCause(err)
		}
		code := fmt.Sprintf("%s-%s-%s-%s-%s", raw[0:4], raw[4:8], raw[8:12], raw[12:16], raw[16:20])
		codes = append(codes, code)
		hashes = append(hashes, crypto.HashSHA256(code))
	}
	return codes, hashes, nil
}
