package biz

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

type oauthRepoFake struct {
	auth     *authTestRepo
	sessions *sessionTestRepo
	accounts []OAuthAccount
	states   map[string]OAuthState
}

var _ OAuthRepo = (*oauthRepoFake)(nil)

func newOAuthRepoFake(auth *authTestRepo) *oauthRepoFake {
	return &oauthRepoFake{auth: auth, states: map[string]OAuthState{}}
}

func (r *oauthRepoFake) GetAccount(_ context.Context, provider, uid string) (*OAuthAccount, error) {
	for i := range r.accounts {
		if r.accounts[i].Provider == provider && r.accounts[i].ProviderUID == uid {
			copy := r.accounts[i]
			return &copy, nil
		}
	}
	return nil, nil
}

func (r *oauthRepoFake) GetAccountForUserProvider(_ context.Context, userID int64, provider string) (*OAuthAccount, error) {
	for i := range r.accounts {
		if r.accounts[i].UserID == userID && r.accounts[i].Provider == provider {
			copy := r.accounts[i]
			return &copy, nil
		}
	}
	return nil, nil
}

func (r *oauthRepoFake) Bind(_ context.Context, userID int64, identity ProviderIdentity) error {
	now := time.Now()
	r.accounts = append(r.accounts, OAuthAccount{
		ID: int64(len(r.accounts) + 1), UserID: userID, Provider: identity.Provider, ProviderUID: identity.UID,
		ProviderEmail: identity.Email, ProviderEmailVerified: identity.EmailVerified, BoundAt: now,
	})
	if user := r.auth.byID[userID]; user != nil {
		user.OAuthBindings = append(user.OAuthBindings, OAuthBinding{
			Provider: identity.Provider, ProviderEmail: identity.Email,
			ProviderEmailVerified: identity.EmailVerified, BoundAt: now,
		})
	}
	return nil
}

func (r *oauthRepoFake) UpdateProviderEmail(_ context.Context, userID int64, identity ProviderIdentity) error {
	for i := range r.accounts {
		if r.accounts[i].UserID == userID && r.accounts[i].Provider == identity.Provider && r.accounts[i].ProviderUID == identity.UID {
			r.accounts[i].ProviderEmail = identity.Email
			r.accounts[i].ProviderEmailVerified = identity.EmailVerified
		}
	}
	return nil
}

func (r *oauthRepoFake) UnbindIfAnotherMethodRemains(_ context.Context, userID int64, provider string) (bool, error) {
	if user := r.auth.byID[userID]; user != nil && !user.HasPassword && len(user.OAuthBindings) <= 1 {
		return false, nil
	}
	for i := range r.accounts {
		if r.accounts[i].UserID == userID && r.accounts[i].Provider == provider {
			r.accounts = append(r.accounts[:i], r.accounts[i+1:]...)
			break
		}
	}
	if user := r.auth.byID[userID]; user != nil {
		bindings := user.OAuthBindings[:0]
		for _, binding := range user.OAuthBindings {
			if binding.Provider != provider {
				bindings = append(bindings, binding)
			}
		}
		user.OAuthBindings = bindings
	}
	return true, nil
}

func (r *oauthRepoFake) CreateUserWithBinding(ctx context.Context, in NewUserInput, identity ProviderIdentity) (*User, error) {
	user, err := r.auth.CreateUserWithWorkspace(ctx, in)
	if err != nil {
		return nil, err
	}
	if err := r.Bind(ctx, user.ID, identity); err != nil {
		return nil, err
	}
	return user, nil
}

func (r *oauthRepoFake) SaveState(_ context.Context, state OAuthState) error {
	r.states[state.Nonce] = state
	return nil
}

func (r *oauthRepoFake) GetState(_ context.Context, nonce string, now time.Time) (*OAuthState, error) {
	state, ok := r.states[nonce]
	if !ok || !now.Before(state.ExpiresAt) {
		return nil, nil
	}
	return &state, nil
}

func (r *oauthRepoFake) ConsumeState(_ context.Context, state OAuthState) error {
	persisted, ok := r.states[state.Nonce]
	if !ok || state.Nonce != persisted.Nonce || state.Intent != persisted.Intent ||
		state.Provider != persisted.Provider || state.Redirect != persisted.Redirect ||
		state.UserID != persisted.UserID || state.SessionID != persisted.SessionID ||
		state.ExpiresAt.Unix() != persisted.ExpiresAt.Unix() || !time.Now().Before(persisted.ExpiresAt) {
		return apierr.New(apierr.ValidationFailed, "state invalid")
	}
	delete(r.states, state.Nonce)
	return nil
}

func (r *oauthRepoFake) CompleteExistingLogin(ctx context.Context, state OAuthState, userID int64, identity ProviderIdentity, session *SessionRecord) error {
	if err := r.ConsumeState(ctx, state); err != nil {
		return err
	}
	if err := r.UpdateProviderEmail(ctx, userID, identity); err != nil {
		return err
	}
	_ = r.auth.TouchLastLogin(ctx, userID)
	return r.sessions.CreateRoot(ctx, session)
}

func (r *oauthRepoFake) CompleteExistingMFA(ctx context.Context, state OAuthState, _ int64, _ ProviderIdentity, _ MFAChallenge) error {
	return r.ConsumeState(ctx, state)
}

func (r *oauthRepoFake) CompleteNewLogin(ctx context.Context, state OAuthState, in NewUserInput, identity ProviderIdentity, buildSession func(*User) (*SessionRecord, error)) (*User, error) {
	if err := r.ConsumeState(ctx, state); err != nil {
		return nil, err
	}
	user, err := r.CreateUserWithBinding(ctx, in, identity)
	if err != nil {
		return nil, err
	}
	session, err := buildSession(user)
	if err != nil {
		return nil, err
	}
	if err := r.sessions.CreateRoot(ctx, session); err != nil {
		return nil, err
	}
	return user, nil
}

func (r *oauthRepoFake) CompleteLink(ctx context.Context, state OAuthState, userID int64, identity ProviderIdentity, refreshExisting bool) error {
	if err := r.ConsumeState(ctx, state); err != nil {
		return err
	}
	if refreshExisting {
		return r.UpdateProviderEmail(ctx, userID, identity)
	}
	return r.Bind(ctx, userID, identity)
}

type oauthSignerFake struct{ states map[string]OAuthState }

func (s *oauthSignerFake) Sign(state OAuthState) (string, error) {
	if s.states == nil {
		s.states = map[string]OAuthState{}
	}
	token := "signed:" + state.Nonce
	s.states[token] = state
	return token, nil
}

func (s *oauthSignerFake) Parse(token string) (*OAuthState, error) {
	state, ok := s.states[token]
	if !ok {
		return nil, apierr.New(apierr.ValidationFailed, "bad state")
	}
	copy := state
	return &copy, nil
}

type oauthClientFake struct{ identity *ProviderIdentity }

func (c *oauthClientFake) AuthorizeURL(state, _ string) string {
	return "https://provider.test/oauth?state=" + state
}
func (c *oauthClientFake) Exchange(context.Context, string) (*ProviderIdentity, error) {
	copy := *c.identity
	return &copy, nil
}

func newOAuthTestUsecase(identity ProviderIdentity) (*OAuthUsecase, *authTestRepo, *oauthRepoFake, *sessionTestRepo) {
	authRepo := newAuthTestRepo()
	sessions := newSessionTestRepo()
	logger := log.NewStdLogger(io.Discard)
	authUC := NewAuthUsecase(authRepo, sessions, nil, nil, nil, nil, nil, nil, nil, &conf.Auth{JWTSecret: "test-secret", JWTExpireMinutes: 30, RefreshExpireDays: 7}, logger)
	oauthRepo := newOAuthRepoFake(authRepo)
	oauthRepo.sessions = sessions
	oauthUC := NewOAuthUsecase(authRepo, oauthRepo, sessions, authUC, &oauthSignerFake{}, map[string]OAuthClient{
		identity.Provider: &oauthClientFake{identity: &identity},
	}, nil, logger)
	return oauthUC, authRepo, oauthRepo, sessions
}

func startOAuth(t *testing.T, uc *OAuthUsecase, in StartInput) string {
	t.Helper()
	result, err := uc.Start(context.Background(), in)
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	return result.State
}

func TestOAuthStartAllowsCurrentWorkspaceRedirects(t *testing.T) {
	uc, _, _, _ := newOAuthTestUsecase(ProviderIdentity{
		Provider: OAuthGoogle,
		UID:      "google-workspace-redirect",
	})

	for _, redirect := range []string{
		"/workspace/overview",
		"/workspace/profile?tab=security#login-methods",
	} {
		t.Run(redirect, func(t *testing.T) {
			_, err := uc.Start(context.Background(), StartInput{
				Provider: OAuthGoogle,
				Redirect: redirect,
				Intent:   OAuthIntentLogin,
			})
			if err != nil {
				t.Fatalf("Start() error = %v", err)
			}
		})
	}
}

func TestOAuthNewUserKeepsExplicitLocaleFromState(t *testing.T) {
	identity := ProviderIdentity{
		Provider: OAuthGoogle, UID: "google-locale", Email: "locale@example.com",
		EmailVerified: true, Name: "Locale User",
	}
	uc, users, _, _ := newOAuthTestUsecase(identity)
	state := startOAuth(t, uc, StartInput{
		Provider: OAuthGoogle, Redirect: "/", Intent: OAuthIntentLogin, Locale: UserLocaleEnglish,
	})

	result, err := uc.Callback(context.Background(), CallbackInput{
		Provider: OAuthGoogle, State: state, Code: "code",
	})
	if err != nil {
		t.Fatalf("Callback() error = %v", err)
	}
	if result.TokenPair == nil || users.created == nil {
		t.Fatalf("OAuth result = %#v created = %#v", result, users.created)
	}
	if users.created.Locale != UserLocaleEnglish || users.created.LocaleConfirmedAt == nil {
		t.Fatalf("locale = %q confirmed_at = %v", users.created.Locale, users.created.LocaleConfirmedAt)
	}
}

func TestOAuthStartRejectsAllowlistPrefixLookalikes(t *testing.T) {
	uc, _, _, _ := newOAuthTestUsecase(ProviderIdentity{
		Provider: OAuthGoogle,
		UID:      "google-unsafe-redirect",
	})

	for _, redirect := range []string{
		"/workspace-evil",
		"/console-evil",
		"/chat-evil",
	} {
		t.Run(redirect, func(t *testing.T) {
			_, err := uc.Start(context.Background(), StartInput{
				Provider: OAuthGoogle,
				Redirect: redirect,
				Intent:   OAuthIntentLogin,
			})
			if apierr.From(err).Code != apierr.RedirectUnsafe {
				t.Fatalf("Start() code = %v, want RedirectUnsafe", apierr.From(err).Code)
			}
		})
	}
}

func TestOAuthCallbackRequiresExplicitLinkForExistingEmail(t *testing.T) {
	identity := ProviderIdentity{Provider: OAuthGoogle, UID: "google-2", Email: "same@example.com", EmailVerified: true, Name: "Same"}
	uc, users, oauth, sessions := newOAuthTestUsecase(identity)
	existing, _ := users.CreateUserWithWorkspace(context.Background(), NewUserInput{Email: identity.Email, Name: "Existing", PasswordHash: "hash"})
	state := startOAuth(t, uc, StartInput{Provider: OAuthGoogle, Redirect: "/console", Intent: OAuthIntentLogin})

	_, err := uc.Callback(context.Background(), CallbackInput{Provider: OAuthGoogle, State: state, Code: "code"})
	if apierr.From(err).Code != apierr.OAuthLinkRequired {
		t.Fatalf("Callback() code = %v, want OAuthLinkRequired", apierr.From(err).Code)
	}
	if len(oauth.accounts) != 0 || len(sessions.byHash) != 0 || users.lastLogin == existing.ID {
		t.Fatal("same-email callback must not bind, touch login, or create a session")
	}
}

func TestOAuthCallbackWithActiveMFAIssuesChallengeWithoutSession(t *testing.T) {
	for _, provider := range []string{OAuthGoogle, OAuthGitHub} {
		t.Run(provider, func(t *testing.T) {
			identity := ProviderIdentity{
				Provider: provider, UID: "subject-mfa", Email: "mfa@example.com",
				EmailVerified: true, Name: "MFA User",
			}
			uc, authRepo, oauthRepo, sessions := newOAuthTestUsecase(identity)
			user := &User{
				ID: 77, Email: identity.Email, Name: identity.Name, Status: "active",
				DefaultWorkspaceID: 88, IsProfileComplete: true,
			}
			authRepo.users[user.Email] = user
			authRepo.byID[user.ID] = user
			oauthRepo.accounts = append(oauthRepo.accounts, OAuthAccount{
				ID: 1, UserID: user.ID, Provider: identity.Provider, ProviderUID: identity.UID,
				ProviderEmail: identity.Email, ProviderEmailVerified: true, BoundAt: time.Now(),
			})
			uc.auth.mfa = &mfaTestRepo{active: &MFAFactor{
				ID: 9, UserID: user.ID, Status: "active", SecretCiphertext: mfaCipherMarker + "ciphertext",
			}}

			state := startOAuth(t, uc, StartInput{Provider: provider, Redirect: "/"})
			result, err := uc.Callback(context.Background(), CallbackInput{
				Provider: provider, Code: "provider-code", State: state,
			})
			if err != nil {
				t.Fatalf("Callback() error = %v", err)
			}
			if result.AuthenticationState != "mfa_required" || result.TokenPair != nil || result.ChallengeToken == "" {
				t.Fatalf("Callback() result = %#v", result)
			}
			if len(sessions.byHash) != 0 {
				t.Fatalf("OAuth first factor created %d sessions", len(sessions.byHash))
			}
		})
	}
}

func TestOAuthCallbackRejectsUnverifiedProviderEmail(t *testing.T) {
	identity := ProviderIdentity{Provider: OAuthGoogle, UID: "google-3", Email: "victim@example.com", EmailVerified: false}
	uc, _, oauth, sessions := newOAuthTestUsecase(identity)
	state := startOAuth(t, uc, StartInput{Provider: OAuthGoogle, Redirect: "/", Intent: OAuthIntentLogin})

	_, err := uc.Callback(context.Background(), CallbackInput{Provider: OAuthGoogle, State: state, Code: "code"})
	if apierr.From(err).Code != apierr.InvalidCredentials {
		t.Fatalf("Callback() code = %v, want InvalidCredentials", apierr.From(err).Code)
	}
	if len(oauth.accounts) != 0 || len(sessions.byHash) != 0 {
		t.Fatal("unverified identity must not bind or create a session")
	}
}

func TestOAuthCallbackAllowlistRejectsBeforeAccountOrSessionSideEffects(t *testing.T) {
	identity := ProviderIdentity{
		Provider: OAuthGoogle, UID: "google-blocked", Email: "blocked@example.com",
		EmailVerified: true, Name: "Blocked",
	}
	uc, users, oauth, sessions := newOAuthTestUsecase(identity)
	uc.auth.loginAccess = NewLoginAccessPolicy(live.New(&live.Snapshot{
		LoginAllowlist: conf.LoginAllowlist{Emails: []string{"allowed@example.com"}},
	}))
	state := startOAuth(t, uc, StartInput{Provider: OAuthGoogle, Redirect: "/", Intent: OAuthIntentLogin})

	_, err := uc.Callback(context.Background(), CallbackInput{
		Provider: OAuthGoogle, State: state, Code: "code",
	})
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("Callback() error = %v, want PermissionDenied", err)
	}
	if len(users.users) != 0 || len(oauth.accounts) != 0 || len(sessions.byHash) != 0 {
		t.Fatal("blocked OAuth login created account, binding, or session")
	}
}

func TestOAuthFirstLoginCreatesOAuthOnlyAccountAndBinding(t *testing.T) {
	identity := ProviderIdentity{Provider: OAuthGitHub, UID: "42", Email: "new@example.com", EmailVerified: true, Name: "New"}
	uc, _, oauth, sessions := newOAuthTestUsecase(identity)
	state := startOAuth(t, uc, StartInput{Provider: OAuthGitHub, Redirect: "/chat", Intent: OAuthIntentLogin})

	pair, err := uc.Callback(context.Background(), CallbackInput{Provider: OAuthGitHub, State: state, Code: "code"})
	if err != nil {
		t.Fatalf("Callback() error = %v", err)
	}
	if pair.User == nil || pair.User.HasPassword || len(pair.User.OAuthBindings) != 1 {
		t.Fatalf("created user = %+v, want OAuth-only account with one binding", pair.User)
	}
	if len(oauth.accounts) != 1 || len(sessions.byHash) != 1 {
		t.Fatal("first login must atomically create binding then create a session")
	}
	if oauth.auth.created == nil || oauth.auth.created.Registration.Channel != RegistrationChannelOAuth || oauth.auth.created.Registration.Provider != OAuthGitHub {
		t.Fatalf("registration source = %+v, want oauth/github", oauth.auth.created)
	}
}

func TestOAuthLinkAllowsRefreshRotatedSession(t *testing.T) {
	identity := ProviderIdentity{Provider: OAuthGitHub, UID: "43", Email: "linked@example.com", EmailVerified: true}
	uc, users, oauth, _ := newOAuthTestUsecase(identity)
	user, _ := users.CreateUserWithWorkspace(context.Background(), NewUserInput{Email: "owner@example.com", Name: "Owner", PasswordHash: "hash"})
	// Provider redirect forces a full page reload; Website restores the access
	// token via refresh cookie, which rotates SessionID before link/callback.
	state := startOAuth(t, uc, StartInput{Provider: OAuthGitHub, Redirect: "/console", Intent: OAuthIntentLink, UserID: user.ID, SessionID: 77})

	linked, err := uc.Link(context.Background(), CallbackInput{Provider: OAuthGitHub, State: state, Code: "code", UserID: user.ID, SessionID: 88})
	if err != nil {
		t.Fatalf("Link() after refresh rotation error = %v", err)
	}
	if linked == nil || len(oauth.accounts) != 1 {
		t.Fatalf("linked user = %+v accounts=%d, want binding created", linked, len(oauth.accounts))
	}
}

func TestOAuthLinkRejectsDifferentUser(t *testing.T) {
	identity := ProviderIdentity{Provider: OAuthGitHub, UID: "44", Email: "other@example.com", EmailVerified: true}
	uc, users, oauth, _ := newOAuthTestUsecase(identity)
	owner, _ := users.CreateUserWithWorkspace(context.Background(), NewUserInput{Email: "owner@example.com", Name: "Owner", PasswordHash: "hash"})
	other, _ := users.CreateUserWithWorkspace(context.Background(), NewUserInput{Email: "intruder@example.com", Name: "Intruder", PasswordHash: "hash"})
	state := startOAuth(t, uc, StartInput{Provider: OAuthGitHub, Redirect: "/console", Intent: OAuthIntentLink, UserID: owner.ID, SessionID: 77})

	_, err := uc.Link(context.Background(), CallbackInput{Provider: OAuthGitHub, State: state, Code: "code", UserID: other.ID, SessionID: 77})
	if apierr.From(err).Code != apierr.InvalidToken {
		t.Fatalf("Link() code = %v, want InvalidToken", apierr.From(err).Code)
	}
	if len(oauth.accounts) != 0 {
		t.Fatal("cross-user link must not bind")
	}
}

func TestOAuthUnlinkProtectsLastLoginMethod(t *testing.T) {
	identity := ProviderIdentity{Provider: OAuthGoogle, UID: "google-last", Email: "only@example.com", EmailVerified: true}
	uc, users, oauth, _ := newOAuthTestUsecase(identity)
	user, _ := oauth.CreateUserWithBinding(context.Background(), NewUserInput{Email: identity.Email, Name: "Only", PasswordHash: oauthOnlyPasswordHash}, identity)

	if _, err := uc.Unlink(context.Background(), user.ID, OAuthGoogle); apierr.From(err).Code != apierr.LastLoginMethod {
		t.Fatalf("Unlink() code = %v, want LastLoginMethod", apierr.From(err).Code)
	}
	user.SetPasswordHash("real-hash")
	users.byID[user.ID] = user
	if _, err := uc.Unlink(context.Background(), user.ID, OAuthGoogle); err != nil {
		t.Fatalf("Unlink() with password error = %v", err)
	}
	if len(oauth.accounts) != 0 {
		t.Fatal("binding should be removed when another login method remains")
	}
}

func TestOAuthStateIsOneShot(t *testing.T) {
	identity := ProviderIdentity{Provider: OAuthGoogle, UID: "google-replay", Email: "replay@example.com", EmailVerified: true}
	uc, _, _, _ := newOAuthTestUsecase(identity)
	state := startOAuth(t, uc, StartInput{Provider: OAuthGoogle, Redirect: "/", Intent: OAuthIntentLogin})
	if _, err := uc.Callback(context.Background(), CallbackInput{Provider: OAuthGoogle, State: state, Code: "code"}); err != nil {
		t.Fatalf("first Callback() error = %v", err)
	}
	if _, err := uc.Callback(context.Background(), CallbackInput{Provider: OAuthGoogle, State: state, Code: "code"}); apierr.From(err).Code != apierr.ValidationFailed {
		t.Fatalf("replayed Callback() code = %v, want ValidationFailed", apierr.From(err).Code)
	}
}
