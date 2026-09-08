package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	jwtv5 "github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type oauthRepo struct {
	data *Data
	log  *log.Helper
}

func NewOAuthRepo(data *Data, logger log.Logger) biz.OAuthRepo {
	return &oauthRepo{data: data, log: log.NewHelper(logger)}
}

func (r *oauthRepo) GetAccount(ctx context.Context, provider, providerUID string) (*biz.OAuthAccount, error) {
	var m OAuthAccount
	err := r.data.primaryDB().WithContext(ctx).Where("provider = ? AND provider_uid = ?", provider, providerUID).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizOAuthAccount(&m), nil
}

func (r *oauthRepo) GetAccountForUserProvider(ctx context.Context, userID int64, provider string) (*biz.OAuthAccount, error) {
	var m OAuthAccount
	err := r.data.primaryDB().WithContext(ctx).Where("user_id = ? AND provider = ?", userID, provider).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizOAuthAccount(&m), nil
}

func toBizOAuthAccount(m *OAuthAccount) *biz.OAuthAccount {
	if m == nil {
		return nil
	}
	acc := &biz.OAuthAccount{
		ID: m.ID, UserID: m.UserID, Provider: m.Provider, ProviderUID: m.ProviderUID,
		ProviderEmailVerified: m.ProviderEmailVerified, BoundAt: m.BoundAt,
	}
	if m.ProviderEmail != nil {
		acc.ProviderEmail = *m.ProviderEmail
	}
	return acc
}

func oauthAccountModel(userID int64, identity biz.ProviderIdentity, now time.Time) *OAuthAccount {
	m := &OAuthAccount{
		ID: idcodec.New(), UserID: userID, Provider: identity.Provider, ProviderUID: identity.UID,
		ProviderEmailVerified: identity.EmailVerified, BoundAt: now,
	}
	if identity.Email != "" {
		email := identity.Email
		m.ProviderEmail = &email
	}
	return m
}

func (r *oauthRepo) UnbindIfAnotherMethodRemains(ctx context.Context, userID int64, provider string) (bool, error) {
	removed := false
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAuthUserTx(tx, userID); err != nil {
			return err
		}
		var user User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", userID).First(&user).Error; err != nil {
			return err
		}
		var bindingCount int64
		if err := tx.Model(&OAuthAccount{}).Where("user_id = ?", userID).Count(&bindingCount).Error; err != nil {
			return err
		}
		if !biz.HasUsablePasswordHash(user.PasswordHash) && bindingCount <= 1 {
			return nil
		}
		result := tx.Where("user_id = ? AND provider = ?", userID, provider).Delete(&OAuthAccount{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		if err := invalidateMFAChallengesTx(tx, userID, time.Now()); err != nil {
			return err
		}
		removed = true
		return nil
	})
	return removed, err
}

func mapOAuthConstraintError(err error, provider string) error {
	if err == nil {
		return nil
	}
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return err
	}
	switch pgErr.ConstraintName {
	case "uk_users_email_normalized":
		return apierr.New(apierr.OAuthLinkRequired, "an account already uses this email; sign in and link the provider").
			WithDetails(map[string]any{"provider": provider})
	case "uk_oauth_provider_uid":
		return apierr.New(apierr.OAuthIdentityLinked, "oauth identity is already linked to another account")
	case "uk_oauth_user_provider":
		return apierr.New(apierr.OAuthProviderLinked, "this provider is already linked")
	default:
		return err
	}
}

func (r *oauthRepo) SaveState(ctx context.Context, state biz.OAuthState) error {
	var userID, sessionID *int64
	if state.UserID > 0 {
		userID = &state.UserID
	}
	if state.SessionID > 0 {
		sessionID = &state.SessionID
	}
	return r.data.primaryDB().WithContext(ctx).Create(&OAuthState{
		State: state.Nonce, Intent: state.Intent, Provider: state.Provider, Redirect: state.Redirect, Locale: state.Locale,
		UserID: userID, SessionID: sessionID, ExpiresAt: state.ExpiresAt,
	}).Error
}

func (r *oauthRepo) GetState(ctx context.Context, nonce string, now time.Time) (*biz.OAuthState, error) {
	var m OAuthState
	err := r.data.primaryDB().WithContext(ctx).Where("state = ? AND expires_at > ?", nonce, now).First(&m).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return toBizOAuthState(&m), nil
}

func (r *oauthRepo) ConsumeState(ctx context.Context, state biz.OAuthState) error {
	return r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return consumeOAuthStateTx(tx, state)
	})
}

func (r *oauthRepo) CompleteExistingLogin(ctx context.Context, state biz.OAuthState, userID int64, identity biz.ProviderIdentity, session *biz.SessionRecord) error {
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAuthUserTx(tx, userID); err != nil {
			return err
		}
		if err := consumeOAuthStateTx(tx, state); err != nil {
			return err
		}
		result := tx.Model(&OAuthAccount{}).
			Where("user_id = ? AND provider = ? AND provider_uid = ?", userID, identity.Provider, identity.UID).
			Updates(map[string]any{"provider_email": identity.Email, "provider_email_verified": identity.EmailVerified})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		now := time.Now()
		if err := tx.Model(&User{}).Where("id = ?", userID).Updates(map[string]any{"last_login_at": now, "updated_at": now}).Error; err != nil {
			return err
		}
		return createRootSession(tx, session)
	})
	return mapOAuthConstraintError(err, identity.Provider)
}

func (r *oauthRepo) CompleteExistingMFA(ctx context.Context, state biz.OAuthState, userID int64, identity biz.ProviderIdentity, challenge biz.MFAChallenge) error {
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAuthUserTx(tx, userID); err != nil {
			return err
		}
		if err := consumeOAuthStateTx(tx, state); err != nil {
			return err
		}
		result := tx.Model(&OAuthAccount{}).
			Where("user_id = ? AND provider = ? AND provider_uid = ?", userID, identity.Provider, identity.UID).
			Updates(map[string]any{"provider_email": identity.Email, "provider_email_verified": identity.EmailVerified})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		return createMFAChallengeTx(tx, challenge)
	})
	return mapOAuthConstraintError(err, identity.Provider)
}

func (r *oauthRepo) CompleteNewLogin(ctx context.Context, state biz.OAuthState, in biz.NewUserInput, identity biz.ProviderIdentity, buildSession func(*biz.User) (*biz.SessionRecord, error)) (*biz.User, error) {
	userID, wsID, memberID := idcodec.New(), idcodec.New(), idcodec.New()
	now := time.Now()
	user := &biz.User{
		ID: userID, Email: in.Email, Name: in.Name, Status: "active", Locale: in.Locale,
		Timezone: in.Timezone, DefaultWorkspaceID: wsID, IsProfileComplete: true,
		OAuthBindings: []biz.OAuthBinding{{Provider: identity.Provider, ProviderEmail: identity.Email, ProviderEmailVerified: identity.EmailVerified, BoundAt: now}},
	}
	user.SetPasswordHash(in.PasswordHash)
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := consumeOAuthStateTx(tx, state); err != nil {
			return err
		}
		if err := createUserWorkspaceRows(tx, in, userID, wsID, memberID, now); err != nil {
			return err
		}
		if err := tx.Create(oauthAccountModel(userID, identity, now)).Error; err != nil {
			return err
		}
		session, err := buildSession(user)
		if err != nil {
			return err
		}
		return createRootSession(tx, session)
	})
	if err != nil {
		return nil, mapOAuthConstraintError(err, identity.Provider)
	}
	return user, nil
}

func (r *oauthRepo) CompleteLink(ctx context.Context, state biz.OAuthState, userID int64, identity biz.ProviderIdentity, refreshExisting bool) error {
	err := r.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := consumeOAuthStateTx(tx, state); err != nil {
			return err
		}
		if refreshExisting {
			result := tx.Model(&OAuthAccount{}).
				Where("user_id = ? AND provider = ? AND provider_uid = ?", userID, identity.Provider, identity.UID).
				Updates(map[string]any{"provider_email": identity.Email, "provider_email_verified": identity.EmailVerified})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
			return nil
		}
		return tx.Create(oauthAccountModel(userID, identity, time.Now())).Error
	})
	return mapOAuthConstraintError(err, identity.Provider)
}

func consumeOAuthStateTx(tx *gorm.DB, state biz.OAuthState) error {
	db := tx.Where("state = ? AND intent = ? AND provider = ? AND redirect = ? AND expires_at > ?", state.Nonce, state.Intent, state.Provider, state.Redirect, time.Now())
	if state.UserID > 0 {
		db = db.Where("user_id = ?", state.UserID)
	} else {
		db = db.Where("user_id IS NULL")
	}
	if state.SessionID > 0 {
		db = db.Where("session_id = ?", state.SessionID)
	} else {
		db = db.Where("session_id IS NULL")
	}
	result := db.Delete(&OAuthState{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return apierr.New(apierr.ValidationFailed, "state invalid, expired, or already used")
	}
	return nil
}

func toBizOAuthState(m *OAuthState) *biz.OAuthState {
	if m == nil {
		return nil
	}
	state := &biz.OAuthState{Nonce: m.State, Intent: m.Intent, Provider: m.Provider, Redirect: m.Redirect, Locale: m.Locale, ExpiresAt: m.ExpiresAt}
	if m.UserID != nil {
		state.UserID = *m.UserID
	}
	if m.SessionID != nil {
		state.SessionID = *m.SessionID
	}
	return state
}

type oauthStateSigner struct{ secret []byte }

func NewOAuthStateSigner(authConf *conf.Auth) biz.OAuthStateSigner {
	sec := ""
	if authConf != nil {
		sec = authConf.JWTSecret
	}
	return &oauthStateSigner{secret: []byte(sec)}
}

const statePrefix = "st_"

type stateClaims struct {
	Nonce string `json:"n"`
	jwtv5.RegisteredClaims
}

func (s *oauthStateSigner) Sign(state biz.OAuthState) (string, error) {
	if len(s.secret) == 0 {
		return "", errors.New("oauth state signer: empty secret")
	}
	claims := &stateClaims{
		Nonce: state.Nonce,
		RegisteredClaims: jwtv5.RegisteredClaims{
			ExpiresAt: jwtv5.NewNumericDate(state.ExpiresAt), IssuedAt: jwtv5.NewNumericDate(time.Now()),
		},
	}
	token := jwtv5.NewWithClaims(jwtv5.SigningMethodHS256, claims)
	signed, err := token.SignedString(s.secret)
	if err != nil {
		return "", err
	}
	return statePrefix + signed, nil
}

func (s *oauthStateSigner) Parse(state string) (*biz.OAuthState, error) {
	if !strings.HasPrefix(state, statePrefix) {
		return nil, fmt.Errorf("state: bad prefix")
	}
	parsed, err := jwtv5.ParseWithClaims(strings.TrimPrefix(state, statePrefix), &stateClaims{}, func(t *jwtv5.Token) (interface{}, error) {
		if t.Method != jwtv5.SigningMethodHS256 {
			return nil, fmt.Errorf("state: unexpected signing method")
		}
		return s.secret, nil
	}, jwtv5.WithValidMethods([]string{jwtv5.SigningMethodHS256.Alg()}))
	if err != nil {
		return nil, err
	}
	c, ok := parsed.Claims.(*stateClaims)
	if !ok || !parsed.Valid || c.ExpiresAt == nil {
		return nil, fmt.Errorf("state: invalid claims")
	}
	return &biz.OAuthState{
		Nonce: c.Nonce, ExpiresAt: c.ExpiresAt.Time,
	}, nil
}

type liveOAuthClient struct {
	provider string
	live     *live.Live
	http     *http.Client
	log      *log.Helper
}

func NewOAuthClients(l *live.Live, logger log.Logger) map[string]biz.OAuthClient {
	helper := log.NewHelper(logger)
	shared := &http.Client{Timeout: 15 * time.Second}
	return map[string]biz.OAuthClient{
		biz.OAuthGoogle: &liveOAuthClient{provider: biz.OAuthGoogle, live: l, http: shared, log: helper},
		biz.OAuthGitHub: &liveOAuthClient{provider: biz.OAuthGitHub, live: l, http: shared, log: helper},
	}
}

func (c *liveOAuthClient) resolve() *conf.OAuthProvider {
	if c.live == nil || c.live.Snapshot() == nil {
		return nil
	}
	switch c.provider {
	case biz.OAuthGoogle:
		return c.live.Snapshot().OAuth.Google
	case biz.OAuthGitHub:
		return c.live.Snapshot().OAuth.GitHub
	default:
		return nil
	}
}

func (c *liveOAuthClient) AuthorizeURL(state, redirect string) string {
	p := c.resolve()
	if p == nil || p.ClientID == "" {
		return ""
	}
	base, _, _, scope, path := endpointsForProvider(c.provider, p)
	q := url.Values{"client_id": {p.ClientID}, "state": {state}, "scope": {scope}, "response_type": {"code"}}
	if p.RedirectURL != "" {
		q.Set("redirect_uri", p.RedirectURL)
	}
	return base + path + "?" + q.Encode()
}

func (c *liveOAuthClient) Exchange(ctx context.Context, code string) (*biz.ProviderIdentity, error) {
	p := c.resolve()
	if p == nil || p.ClientID == "" {
		return nil, fmt.Errorf("oauth provider %s is not configured", c.provider)
	}
	_, tokenURL, userInfoURL, _, _ := endpointsForProvider(c.provider, p)
	form := url.Values{"client_id": {p.ClientID}, "client_secret": {p.ClientSecret}, "code": {code}, "grant_type": {"authorization_code"}}
	if p.RedirectURL != "" {
		form.Set("redirect_uri", p.RedirectURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	body, status, err := readOAuthResponse(resp)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, fmt.Errorf("token exchange failed with status %d", status)
	}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal(body, &tok); err != nil || tok.AccessToken == "" {
		return nil, fmt.Errorf("decode token response")
	}
	ubody, status, err := c.getOAuthJSON(ctx, userInfoURL, tok.AccessToken)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, fmt.Errorf("userinfo failed with status %d", status)
	}
	if c.provider == biz.OAuthGoogle {
		var u struct {
			Sub           string `json:"sub"`
			Email         string `json:"email"`
			EmailVerified bool   `json:"email_verified"`
			Name          string `json:"name"`
		}
		if err := json.Unmarshal(ubody, &u); err != nil {
			return nil, err
		}
		if strings.TrimSpace(u.Sub) == "" || !u.EmailVerified {
			return nil, fmt.Errorf("google identity is missing a stable subject or verified email")
		}
		return &biz.ProviderIdentity{Provider: c.provider, UID: u.Sub, Email: u.Email, EmailVerified: true, Name: u.Name}, nil
	}

	var u struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Login string `json:"login"`
	}
	if err := json.Unmarshal(ubody, &u); err != nil {
		return nil, err
	}
	if u.ID <= 0 {
		return nil, fmt.Errorf("github identity is missing a stable id")
	}
	apiBase := strings.TrimSuffix(userInfoURL, "/user")
	emailBody, status, err := c.getOAuthJSON(ctx, apiBase+"/user/emails", tok.AccessToken)
	if err != nil {
		return nil, err
	}
	if status >= 400 {
		return nil, fmt.Errorf("github emails failed with status %d", status)
	}
	var emails []struct {
		Email    string `json:"email"`
		Primary  bool   `json:"primary"`
		Verified bool   `json:"verified"`
	}
	if err := json.Unmarshal(emailBody, &emails); err != nil {
		return nil, err
	}
	primaryEmail := ""
	for _, candidate := range emails {
		if candidate.Primary && candidate.Verified {
			primaryEmail = candidate.Email
			break
		}
	}
	if primaryEmail == "" {
		return nil, fmt.Errorf("github did not return a verified primary email")
	}
	name := u.Name
	if name == "" {
		name = u.Login
	}
	return &biz.ProviderIdentity{Provider: c.provider, UID: strconv.FormatInt(u.ID, 10), Email: primaryEmail, EmailVerified: true, Name: name}, nil
}

func (c *liveOAuthClient) getOAuthJSON(ctx context.Context, endpoint, accessToken string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	body, status, err := readOAuthResponse(resp)
	return body, status, err
}

func readOAuthResponse(resp *http.Response) ([]byte, int, error) {
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return body, resp.StatusCode, err
}

func endpointsForProvider(provider string, p *conf.OAuthProvider) (string, string, string, string, string) {
	switch provider {
	case biz.OAuthGoogle:
		base := strings.TrimRight(or(p.BaseURL, "https://accounts.google.com"), "/")
		tokenURL := or(p.TokenURL, "https://oauth2.googleapis.com/token")
		apiBase := strings.TrimRight(or(p.APIBaseURL, "https://www.googleapis.com"), "/")
		return base, tokenURL, apiBase + "/oauth2/v3/userinfo", "openid email profile", "/o/oauth2/v2/auth"
	default:
		base := strings.TrimRight(or(p.BaseURL, "https://github.com"), "/")
		tokenURL := or(p.TokenURL, base+"/login/oauth/access_token")
		apiBase := strings.TrimRight(or(p.APIBaseURL, "https://api.github.com"), "/")
		return base, tokenURL, apiBase + "/user", "read:user user:email", "/login/oauth/authorize"
	}
}

func or(a, fallback string) string {
	if a != "" {
		return a
	}
	return fallback
}
