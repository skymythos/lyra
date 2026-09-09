package biz

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
)

const (
	OAuthGoogle = "google"
	OAuthGitHub = "github"

	OAuthIntentLogin = "login"
	OAuthIntentLink  = "link"
)

const oauthOnlyPasswordHash = "!oauth-only!"

var oauthRedirectRE = regexp.MustCompile(`^/[a-zA-Z0-9._~!$&'()*+,;=:@/?%#-]*$`)
var oauthAllowedPrefixes = []string{"/workspace", "/console", "/chat", "/"}

type OAuthUsecase struct {
	repo        AuthRepo
	oauthRepo   OAuthRepo
	sessions    SessionRepo
	auth        *AuthUsecase
	signer      OAuthStateSigner
	clients     map[string]OAuthClient
	provisioner *StripeCustomerProvisioner
	log         *log.Helper
}

// OAuthRepo owns OAuth bindings and one-shot OAuth state challenges. Creating
// an OAuth-only account and its first binding is atomic at this boundary.
type OAuthRepo interface {
	GetAccount(ctx context.Context, provider, providerUID string) (*OAuthAccount, error)
	GetAccountForUserProvider(ctx context.Context, userID int64, provider string) (*OAuthAccount, error)
	UnbindIfAnotherMethodRemains(ctx context.Context, userID int64, provider string) (bool, error)
	SaveState(ctx context.Context, state OAuthState) error
	GetState(ctx context.Context, nonce string, now time.Time) (*OAuthState, error)
	ConsumeState(ctx context.Context, state OAuthState) error
	CompleteExistingLogin(ctx context.Context, state OAuthState, userID int64, identity ProviderIdentity, session *SessionRecord) error
	CompleteExistingMFA(ctx context.Context, state OAuthState, userID int64, identity ProviderIdentity, challenge MFAChallenge) error
	CompleteNewLogin(ctx context.Context, state OAuthState, in NewUserInput, identity ProviderIdentity, buildSession func(*User) (*SessionRecord, error)) (*User, error)
	CompleteLink(ctx context.Context, state OAuthState, userID int64, identity ProviderIdentity, refreshExisting bool) error
}

type OAuthAccount struct {
	ID                    int64
	UserID                int64
	Provider              string
	ProviderUID           string
	ProviderEmail         string
	ProviderEmailVerified bool
	BoundAt               time.Time
}

type ProviderIdentity struct {
	Provider      string
	UID           string
	Email         string
	EmailVerified bool
	Name          string
}

type OAuthState struct {
	Nonce     string
	Intent    string
	Provider  string
	Redirect  string
	Locale    string
	UserID    int64
	SessionID int64
	ExpiresAt time.Time
}

type OAuthStateSigner interface {
	Sign(state OAuthState) (string, error)
	Parse(state string) (*OAuthState, error)
}

type OAuthClient interface {
	AuthorizeURL(state, redirect string) string
	Exchange(ctx context.Context, code string) (*ProviderIdentity, error)
}

func NewOAuthUsecase(repo AuthRepo, oauthRepo OAuthRepo, sessions SessionRepo, auth *AuthUsecase, signer OAuthStateSigner, clients map[string]OAuthClient, provisioner *StripeCustomerProvisioner, logger log.Logger) *OAuthUsecase {
	return &OAuthUsecase{repo: repo, oauthRepo: oauthRepo, sessions: sessions, auth: auth, signer: signer, clients: clients, provisioner: provisioner, log: log.NewHelper(logger)}
}

type StartInput struct {
	Provider  string
	Redirect  string
	Intent    string
	Locale    string
	UserID    int64
	SessionID int64
}

type StartResult struct {
	AuthorizeURL string
	State        string
}

const oauthStateTTL = 10 * time.Minute

func (uc *OAuthUsecase) Start(ctx context.Context, in StartInput) (*StartResult, error) {
	if in.Provider != OAuthGoogle && in.Provider != OAuthGitHub {
		return nil, apierr.New(apierr.ValidationFailed, "provider must be google or github")
	}
	redirect := strings.TrimSpace(in.Redirect)
	if !isSafeRedirect(redirect) {
		return nil, apierr.New(apierr.RedirectUnsafe, "redirect not allowed")
	}
	intent := in.Intent
	if intent == "" {
		intent = OAuthIntentLogin
	}
	if intent != OAuthIntentLogin && intent != OAuthIntentLink {
		return nil, apierr.New(apierr.ValidationFailed, "oauth intent invalid")
	}
	if intent == OAuthIntentLink && (in.UserID <= 0 || in.SessionID <= 0) {
		return nil, apierr.New(apierr.Unauthenticated, "link requires an authenticated session")
	}
	if in.Locale != "" {
		if _, _, err := resolveNewUserLocale(in.Locale); err != nil {
			return nil, err
		}
	}
	client, ok := uc.clients[in.Provider]
	if !ok || client == nil {
		return nil, apierr.New(apierr.ValidationFailed, "provider not configured")
	}
	nonce, err := crypto.GenerateRandomToken(24)
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "generate oauth state").WithCause(err)
	}
	stateRecord := OAuthState{
		Nonce: nonce, Intent: intent, Provider: in.Provider, Redirect: redirect, Locale: strings.TrimSpace(in.Locale),
		UserID: in.UserID, SessionID: in.SessionID, ExpiresAt: time.Now().Add(oauthStateTTL),
	}
	signed, err := uc.signer.Sign(stateRecord)
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "sign state").WithCause(err)
	}
	authorizeURL := client.AuthorizeURL(signed, redirect)
	if strings.TrimSpace(authorizeURL) == "" {
		return nil, apierr.New(apierr.ValidationFailed, "provider not configured")
	}
	if err := uc.oauthRepo.SaveState(ctx, stateRecord); err != nil {
		return nil, apierr.New(apierr.InternalError, "save oauth state").WithCause(err)
	}
	return &StartResult{AuthorizeURL: authorizeURL, State: signed}, nil
}

type CallbackInput struct {
	Provider  string
	Code      string
	State     string
	Device    DeviceMetadata
	UserID    int64
	SessionID int64
}

func (uc *OAuthUsecase) Callback(ctx context.Context, in CallbackInput) (*AuthenticationResult, error) {
	state, err := uc.validateState(ctx, in)
	if err != nil {
		return nil, err
	}
	if state.Intent != OAuthIntentLogin {
		return nil, apierr.New(apierr.ValidationFailed, "oauth state intent mismatch")
	}
	identity, err := uc.exchangeIdentity(ctx, state.Provider, in.Code)
	if err != nil {
		return nil, err
	}
	if acc, err := uc.oauthRepo.GetAccount(ctx, state.Provider, identity.UID); err != nil {
		return nil, err
	} else if acc != nil {
		user, err := uc.repo.GetUserByID(ctx, acc.UserID)
		if err != nil {
			return nil, err
		}
		if user == nil {
			return nil, apierr.New(apierr.InternalError, "oauth account references missing user")
		}
		if err := uc.auth.AssertLoginAllowed(user.Email); err != nil {
			return nil, err
		}
		if user.Status == "closed" || user.Status == "closing" {
			return nil, apierr.New(apierr.PermissionDenied, "account is closed; contact support")
		}
		factor, err := uc.auth.activeMFAFactor(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		if factor != nil {
			raw, challenge, err := uc.auth.prepareMFAChallenge(user.ID, true, in.Device)
			if err != nil {
				return nil, err
			}
			if err := uc.oauthRepo.CompleteExistingMFA(ctx, *state, user.ID, *identity, challenge); err != nil {
				return nil, err
			}
			return mfaRequiredResult(raw), nil
		}
		pair, session, err := uc.prepareOAuthTokenPair(user, in.Device)
		if err != nil {
			return nil, err
		}
		if err := uc.oauthRepo.CompleteExistingLogin(ctx, *state, user.ID, *identity, session); err != nil {
			return nil, err
		}
		refreshOAuthBinding(user, *identity)
		now := time.Now()
		user.LastLoginAt = &now
		pair.User = user
		return authenticatedResult(pair), nil
	}

	email := NormalizeEmail(identity.Email)
	if err := uc.auth.AssertLoginAllowed(email); err != nil {
		return nil, err
	}
	if existing, err := uc.repo.GetUserByEmail(ctx, email); err != nil {
		return nil, err
	} else if existing != nil {
		if err := uc.oauthRepo.ConsumeState(ctx, *state); err != nil {
			return nil, err
		}
		return nil, apierr.New(apierr.OAuthLinkRequired, "an account already uses this email; sign in and link the provider").
			WithDetails(map[string]any{"provider": state.Provider})
	}

	name := strings.TrimSpace(identity.Name)
	if name == "" {
		name = strings.SplitN(email, "@", 2)[0]
	}
	locale, localeConfirmedAt, err := resolveNewUserLocale(state.Locale)
	if err != nil {
		return nil, err
	}
	var pair *TokenPair
	newUser, err := uc.oauthRepo.CompleteNewLogin(ctx, *state, NewUserInput{
		Email: email, Name: name, PasswordHash: oauthOnlyPasswordHash, Locale: locale,
		LocaleConfirmedAt: localeConfirmedAt, Timezone: "Asia/Shanghai",
		Registration: RegistrationSource{Channel: RegistrationChannelOAuth, Provider: state.Provider},
	}, *identity, func(user *User) (*SessionRecord, error) {
		var session *SessionRecord
		var buildErr error
		pair, session, buildErr = uc.prepareOAuthTokenPair(user, in.Device)
		return session, buildErr
	})
	if err != nil {
		return nil, err
	}
	if uc.provisioner != nil {
		_ = uc.provisioner.Ensure(ctx, newUser.DefaultWorkspaceID, newUser.Email, "个人空间", "personal")
	}
	pair.User = newUser
	return authenticatedResult(pair), nil
}

// Link binds a verified provider identity to the currently authenticated
// account. The one-shot state must target the same user as the current JWT.
// Exact SessionID is not required: returning from the provider forces a full
// page reload, and Website restores access via refresh cookie rotation which
// issues a replacement Session before link/callback runs.
func (uc *OAuthUsecase) Link(ctx context.Context, in CallbackInput) (*User, error) {
	state, err := uc.validateState(ctx, in)
	if err != nil {
		return nil, err
	}
	if state.Intent != OAuthIntentLink || state.UserID <= 0 || state.UserID != in.UserID {
		return nil, apierr.New(apierr.InvalidToken, "oauth link state does not match the current session")
	}
	user, err := uc.repo.GetUserByID(ctx, in.UserID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "user not found")
	}
	identity, err := uc.exchangeIdentity(ctx, state.Provider, in.Code)
	if err != nil {
		return nil, err
	}
	if acc, err := uc.oauthRepo.GetAccount(ctx, state.Provider, identity.UID); err != nil {
		return nil, err
	} else if acc != nil {
		if acc.UserID != in.UserID {
			if err := uc.oauthRepo.ConsumeState(ctx, *state); err != nil {
				return nil, err
			}
			return nil, apierr.New(apierr.OAuthIdentityLinked, "oauth identity is already linked to another account")
		}
		if err := uc.oauthRepo.CompleteLink(ctx, *state, in.UserID, *identity, true); err != nil {
			return nil, err
		}
		refreshOAuthBinding(user, *identity)
		return user, nil
	}
	if existing, err := uc.oauthRepo.GetAccountForUserProvider(ctx, in.UserID, state.Provider); err != nil {
		return nil, err
	} else if existing != nil {
		if err := uc.oauthRepo.ConsumeState(ctx, *state); err != nil {
			return nil, err
		}
		return nil, apierr.New(apierr.OAuthProviderLinked, "this provider is already linked")
	}
	if err := uc.oauthRepo.CompleteLink(ctx, *state, in.UserID, *identity, false); err != nil {
		return nil, err
	}
	user.OAuthBindings = append(user.OAuthBindings, OAuthBinding{
		Provider: identity.Provider, ProviderEmail: identity.Email,
		ProviderEmailVerified: identity.EmailVerified, BoundAt: time.Now(),
	})
	return user, nil
}

func (uc *OAuthUsecase) Unlink(ctx context.Context, userID int64, provider string) (*User, error) {
	if provider != OAuthGoogle && provider != OAuthGitHub {
		return nil, apierr.New(apierr.ValidationFailed, "provider must be google or github")
	}
	user, err := uc.repo.GetUserByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if user == nil {
		return nil, apierr.New(apierr.ResourceNotFound, "user not found")
	}
	found := false
	for _, binding := range user.OAuthBindings {
		if binding.Provider == provider {
			found = true
			break
		}
	}
	if !found {
		return nil, apierr.New(apierr.ResourceNotFound, "oauth binding not found")
	}
	removed, err := uc.oauthRepo.UnbindIfAnotherMethodRemains(ctx, userID, provider)
	if err != nil {
		return nil, err
	}
	if !removed {
		return nil, apierr.New(apierr.LastLoginMethod, "cannot remove the last login method")
	}
	bindings := user.OAuthBindings[:0]
	for _, binding := range user.OAuthBindings {
		if binding.Provider != provider {
			bindings = append(bindings, binding)
		}
	}
	user.OAuthBindings = bindings
	return user, nil
}

func (uc *OAuthUsecase) exchangeIdentity(ctx context.Context, provider, code string) (*ProviderIdentity, error) {
	client, ok := uc.clients[provider]
	if !ok || client == nil {
		return nil, apierr.New(apierr.ValidationFailed, "provider not configured")
	}
	identity, err := client.Exchange(ctx, code)
	if err != nil {
		return nil, apierr.New(apierr.InvalidCredentials, "provider exchange failed").WithCause(err)
	}
	if identity == nil || strings.TrimSpace(identity.UID) == "" || !identity.EmailVerified || !emailRe.MatchString(NormalizeEmail(identity.Email)) {
		return nil, apierr.New(apierr.InvalidCredentials, "provider did not return a verified identity")
	}
	identity.Provider = provider
	identity.UID = strings.TrimSpace(identity.UID)
	identity.Email = NormalizeEmail(identity.Email)
	return identity, nil
}

func (uc *OAuthUsecase) validateState(ctx context.Context, in CallbackInput) (*OAuthState, error) {
	signed, err := uc.signer.Parse(in.State)
	if err != nil {
		return nil, apierr.New(apierr.ValidationFailed, "state invalid or expired")
	}
	persisted, err := uc.oauthRepo.GetState(ctx, signed.Nonce, time.Now())
	if err != nil {
		return nil, err
	}
	if persisted == nil || signed.Nonce != persisted.Nonce || signed.ExpiresAt.Unix() != persisted.ExpiresAt.Unix() {
		return nil, apierr.New(apierr.ValidationFailed, "state invalid or expired")
	}
	if in.Provider != "" && in.Provider != persisted.Provider {
		return nil, apierr.New(apierr.ValidationFailed, "provider mismatch")
	}
	return persisted, nil
}

func (uc *OAuthUsecase) prepareOAuthTokenPair(user *User, metadata DeviceMetadata) (*TokenPair, *SessionRecord, error) {
	expiresAt := time.Now().Add(time.Duration(refreshDaysOrDefault(uc.auth.auth.RefreshExpireDays)) * 24 * time.Hour)
	pair, session, err := uc.auth.prepareTokenPair(user, metadata, expiresAt, "")
	if pair != nil {
		pair.RefreshCookiePersistent = true
	}
	return pair, session, err
}

func refreshOAuthBinding(user *User, identity ProviderIdentity) {
	if user == nil {
		return
	}
	for i := range user.OAuthBindings {
		if user.OAuthBindings[i].Provider == identity.Provider {
			user.OAuthBindings[i].ProviderEmail = identity.Email
			user.OAuthBindings[i].ProviderEmailVerified = identity.EmailVerified
			return
		}
	}
}

func isSafeRedirect(redirect string) bool {
	if !oauthRedirectRE.MatchString(redirect) || strings.Contains(redirect, "..") || strings.Contains(redirect, "//") {
		return false
	}
	for _, p := range oauthAllowedPrefixes {
		if p == "/" && redirect == "/" {
			return true
		}
		if p != "/" && (redirect == p ||
			strings.HasPrefix(redirect, p+"/") ||
			strings.HasPrefix(redirect, p+"?") ||
			strings.HasPrefix(redirect, p+"#")) {
			return true
		}
	}
	return false
}
