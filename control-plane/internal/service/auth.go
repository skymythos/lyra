package service

import (
	"context"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	mw "github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
	pkgjwt "github.com/apigo-labs/gateway-control-plane/pkg/jwt"
)

const (
	authTransportHeader = "X-Auth-Transport"
	authTransportCookie = "cookie"
	refreshCookieName   = "gateway_control_plane_refresh_token"
)

// AuthService exposes the auth + account HTTP handlers (§1).
type AuthService struct {
	uc        *biz.AuthUsecase
	oauth     *biz.OAuthUsecase
	ws        *biz.WorkspaceUsecase
	rateLim   RateLimiter
	localeLim *localeUpdateLimiter
	live      *live.Live
	turnstile turnstileVerifier
}

// NewAuthService constructs the auth service.
func NewAuthService(uc *biz.AuthUsecase, oauth *biz.OAuthUsecase, ws *biz.WorkspaceUsecase, rateLim RateLimiter, l *live.Live, authConf *conf.Auth) *AuthService {
	secret := ""
	if authConf != nil {
		secret = authConf.TurnstileSecret
	}
	return &AuthService{
		uc: uc, oauth: oauth, ws: ws, rateLim: rateLim, localeLim: newDefaultLocaleUpdateLimiter(),
		live: l, turnstile: newTurnstileVerifier(secret),
	}
}

// ValidateAccessSession is the middleware-facing session validation seam.
func (s *AuthService) ValidateAccessSession(ctx context.Context, claims *pkgjwt.Claims) error {
	return s.uc.ValidateAccessSession(ctx, claims)
}

// userView is the user object embedded in auth responses.
type userView struct {
	ID                 string          `json:"id"`
	Name               string          `json:"name"`
	Email              string          `json:"email"`
	AvatarURL          *string         `json:"avatar_url,omitempty"`
	DefaultWorkspaceID string          `json:"default_workspace_id"`
	LastLoginAt        *string         `json:"last_login_at,omitempty"`
	PasswordChangedAt  *string         `json:"password_changed_at,omitempty"`
	AccountContact     string          `json:"account_contact,omitempty"`
	BillingContact     string          `json:"billing_contact,omitempty"`
	Locale             string          `json:"locale"`
	LocaleConfirmed    bool            `json:"locale_confirmed"`
	Timezone           string          `json:"timezone"`
	IsProfileComplete  bool            `json:"is_profile_complete"`
	HasPassword        bool            `json:"has_password"`
	MFAEnabled         bool            `json:"mfa_enabled"`
	MFARecoveryCodes   int             `json:"mfa_recovery_codes_remaining"`
	OAuthBindings      []oauthBindView `json:"oauth_bindings"`
}

type oauthBindView struct {
	Provider              string `json:"provider"`
	ProviderEmail         string `json:"provider_email"`
	ProviderEmailVerified bool   `json:"provider_email_verified"`
	BoundAt               string `json:"bound_at"`
}

func toUserView(u *biz.User) userView {
	v := userView{
		ID:                 idcodec.Encode(idcodec.PrefixUser, u.ID),
		Name:               u.Name,
		Email:              u.Email,
		DefaultWorkspaceID: idcodec.Encode(idcodec.PrefixWorkspace, u.DefaultWorkspaceID),
		AccountContact:     u.AccountContact,
		BillingContact:     u.BillingContact,
		Locale:             u.Locale,
		LocaleConfirmed:    u.LocaleConfirmedAt != nil,
		Timezone:           u.Timezone,
		IsProfileComplete:  u.IsProfileComplete,
		HasPassword:        u.HasPassword,
		MFAEnabled:         u.MFAEnabled,
		MFARecoveryCodes:   u.MFARecoveryCodes,
		OAuthBindings:      make([]oauthBindView, 0, len(u.OAuthBindings)),
	}
	if u.AvatarURL != "" {
		v.AvatarURL = &u.AvatarURL
	}
	if u.LastLoginAt != nil {
		s := u.LastLoginAt.UTC().Format("2006-01-02T15:04:05Z")
		v.LastLoginAt = &s
	}
	if u.PasswordChangedAt != nil {
		s := u.PasswordChangedAt.UTC().Format("2006-01-02T15:04:05Z")
		v.PasswordChangedAt = &s
	}
	for _, b := range u.OAuthBindings {
		v.OAuthBindings = append(v.OAuthBindings, oauthBindView{
			Provider: b.Provider, ProviderEmail: b.ProviderEmail,
			ProviderEmailVerified: b.ProviderEmailVerified,
			BoundAt:               b.BoundAt.UTC().Format("2006-01-02T15:04:05Z"),
		})
	}
	return v
}

func tokenPairResponse(pair *biz.TokenPair, includeUser bool) map[string]interface{} {
	resp := map[string]interface{}{
		"access_token":  pair.AccessToken,
		"refresh_token": pair.RefreshToken,
		"expires_in":    pair.ExpiresIn,
	}
	if includeUser && pair.User != nil {
		view := toUserView(pair.User)
		resp["user"] = view
	}
	return resp
}

func tokenPairTransportResponse(ctx transporthttp.Context, pair *biz.TokenPair, includeUser bool) map[string]interface{} {
	resp := tokenPairResponse(pair, includeUser)
	if !usesRefreshCookie(ctx) {
		return resp
	}
	setRefreshCookie(ctx, pair)
	delete(resp, "refresh_token")
	return resp
}

func authenticationResponse(result *biz.AuthenticationResult, includeUser bool) map[string]interface{} {
	if result.AuthenticationState == "mfa_required" {
		return map[string]interface{}{
			"authentication_state": result.AuthenticationState,
			"challenge_token":      result.ChallengeToken,
			"expires_in":           result.ChallengeExpiresIn,
		}
	}
	resp := tokenPairResponse(result.TokenPair, includeUser)
	resp["authentication_state"] = "authenticated"
	return resp
}

func authenticationTransportResponse(ctx transporthttp.Context, result *biz.AuthenticationResult, includeUser bool) map[string]interface{} {
	if result.AuthenticationState == "mfa_required" {
		return authenticationResponse(result, includeUser)
	}
	resp := tokenPairTransportResponse(ctx, result.TokenPair, includeUser)
	resp["authentication_state"] = "authenticated"
	return resp
}

func usesRefreshCookie(ctx transporthttp.Context) bool {
	return strings.EqualFold(strings.TrimSpace(ctx.Request().Header.Get(authTransportHeader)), authTransportCookie)
}

func setRefreshCookie(ctx transporthttp.Context, pair *biz.TokenPair) {
	if pair == nil {
		return
	}
	prefix := "s."
	cookie := &http.Cookie{
		Name:     refreshCookieName,
		Path:     "/",
		HttpOnly: true,
		Secure:   requestIsHTTPS(ctx.Request()),
		SameSite: http.SameSiteLaxMode,
	}
	if pair.RefreshCookiePersistent {
		prefix = "p."
		cookie.Expires = pair.RefreshExpiresAt
		remaining := time.Until(pair.RefreshExpiresAt)
		if remaining > 0 {
			cookie.MaxAge = int(remaining / time.Second)
		}
	}
	cookie.Value = prefix + pair.RefreshToken
	http.SetCookie(ctx.Response(), cookie)
}

func requestIsHTTPS(req *http.Request) bool {
	if req.TLS != nil {
		return true
	}
	for _, proto := range strings.Split(req.Header.Get("X-Forwarded-Proto"), ",") {
		if strings.EqualFold(strings.TrimSpace(proto), "https") {
			return true
		}
	}
	return strings.Contains(strings.ToLower(req.Header.Get("Forwarded")), "proto=https")
}

func refreshTokenFromCookie(ctx transporthttp.Context) (string, bool, error) {
	if err := validateCookieRequest(ctx.Request()); err != nil {
		return "", false, err
	}
	cookie, err := ctx.Request().Cookie(refreshCookieName)
	if err != nil {
		return "", false, apierr.New(apierr.InvalidToken, "refresh cookie missing")
	}
	token, persistent, ok := parseRefreshCookieValue(cookie.Value)
	if !ok {
		return "", false, apierr.New(apierr.InvalidToken, "refresh cookie invalid")
	}
	return token, persistent, nil
}

func parseRefreshCookieValue(value string) (token string, persistent bool, ok bool) {
	switch {
	case strings.HasPrefix(value, "s."):
		return strings.TrimPrefix(value, "s."), false, true
	case strings.HasPrefix(value, "p."):
		return strings.TrimPrefix(value, "p."), true, true
	default:
		return "", false, false
	}
}

func validateCookieRequest(req *http.Request) error {
	if strings.EqualFold(strings.TrimSpace(req.Header.Get("Sec-Fetch-Site")), "cross-site") {
		return forbiddenCookieRequest()
	}
	origin := strings.TrimSpace(req.Header.Get("Origin"))
	if origin == "" {
		return nil
	}
	if mw.BrowserOriginAllowed(req.Context()) {
		return nil
	}
	scheme := "http"
	if requestIsHTTPS(req) {
		scheme = "https"
	}
	if !strings.EqualFold(origin, scheme+"://"+req.Host) {
		return forbiddenCookieRequest()
	}
	return nil
}

func forbiddenCookieRequest() error {
	err := apierr.New(apierr.PermissionDenied, "cross-site cookie authentication is forbidden")
	err.HTTPStatus = http.StatusForbidden
	return err
}

func clearRefreshCookie(ctx transporthttp.Context) {
	http.SetCookie(ctx.Response(), &http.Cookie{
		Name:     refreshCookieName,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(1, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   requestIsHTTPS(ctx.Request()),
		SameSite: http.SameSiteLaxMode,
	})
}

type registerRequest struct {
	Name       string `json:"name"`
	Email      string `json:"email"`
	Password   string `json:"password"`
	Code       string `json:"code"`
	AgreeTerms bool   `json:"agree_terms"`
	Timezone   string `json:"timezone"`
	Locale     string `json:"locale"`
}

type sendRegisterCodeRequest struct {
	Email             string `json:"email"`
	Timezone          string `json:"timezone"`
	TurnstileResponse string `json:"cf-turnstile-response"`
}

// SendRegisterCode handles POST /api/v1/auth/register/send_code (§1.1). Issues
// an email verification code required by Register.
func (s *AuthService) SendRegisterCode(ctx transporthttp.Context) error {
	var req sendRegisterCodeRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if err := s.verifyTurnstile(ctx, req.TurnstileResponse); err != nil {
		return fail(ctx, err)
	}
	rule, policyVersion := s.registerCodeRateLimit()
	if rule.Enabled {
		window := time.Duration(rule.WindowSeconds) * time.Second
		scope := "register_code:v" + strconv.Itoa(policyVersion) + ":" +
			strconv.Itoa(rule.EmailLimit) + ":" +
			strconv.Itoa(rule.IPLimit) + ":" + strconv.Itoa(rule.WindowSeconds)
		if err := s.enforceAuthIdentityLimit(ctx, scope, req.Email, rule.EmailLimit, window); err != nil {
			return fail(ctx, err)
		}
		if err := s.enforceAuthIPLimit(ctx, scope+"_ip", rule.IPLimit, window); err != nil {
			return fail(ctx, err)
		}
	}
	ttl := time.Duration(rule.ExpiresInSeconds) * time.Second
	if err := s.uc.SendRegisterCode(ctx, req.Email, req.Timezone, ttl); err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]interface{}{
		"queued": true, "expires_in": int64(ttl / time.Second), "resend_after": biz.EmailCodeResendAfter,
	})
}

func (s *AuthService) registerCodeRateLimit() (conf.AuthRateLimitRule, int) {
	defaultRule := conf.DefaultAuthRateLimits().RegisterCode
	if s == nil || s.live == nil || s.live.Snapshot() == nil {
		return defaultRule, 0
	}
	snapshot := s.live.Snapshot()
	rule := snapshot.AuthRateLimits.RegisterCode
	if rule.EmailLimit < 1 || rule.IPLimit < 1 || rule.WindowSeconds < 1 || rule.ExpiresInSeconds < 300 || rule.ExpiresInSeconds > 3600 {
		return defaultRule, 0
	}
	return rule, snapshot.AuthRateLimitsVersion
}

// Register handles POST /api/v1/auth/register (§1.1).
func (s *AuthService) Register(ctx transporthttp.Context) error {
	var req registerRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	metadata := deviceMetadata(ctx)
	pair, err := s.uc.Register(ctx, biz.RegisterInput{
		Name:       req.Name,
		Email:      req.Email,
		Password:   req.Password,
		Code:       req.Code,
		AgreeTerms: req.AgreeTerms,
		Locale:     req.Locale,
		Timezone:   req.Timezone,
		Device:     metadata,
	})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, tokenPairTransportResponse(ctx, pair, true))
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Remember bool   `json:"remember"`
}

// Login handles POST /api/v1/auth/login (§1.2).
func (s *AuthService) Login(ctx transporthttp.Context) error {
	var req loginRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if err := s.enforceAuthIdentityLimit(ctx, "login_email", req.Email, 5, 15*time.Minute); err != nil {
		return fail(ctx, err)
	}
	if err := s.enforceAuthIPLimit(ctx, "login_ip", 30, 5*time.Minute); err != nil {
		return fail(ctx, err)
	}
	metadata := deviceMetadata(ctx)
	result, err := s.uc.Login(ctx, biz.LoginInput{
		Email:    req.Email,
		Password: req.Password,
		Remember: req.Remember,
		Device:   metadata,
	})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, authenticationTransportResponse(ctx, result, true))
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token"`
}

// RefreshToken handles POST /api/v1/auth/refresh (§1.3).
func (s *AuthService) RefreshToken(ctx transporthttp.Context) error {
	var req refreshRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	persistentCookie := false
	if usesRefreshCookie(ctx) {
		var err error
		req.RefreshToken, persistentCookie, err = refreshTokenFromCookie(ctx)
		if err != nil {
			return fail(ctx, err)
		}
	}
	if err := s.enforceAuthLimit(ctx, "refresh", req.RefreshToken, 20, 5*time.Minute); err != nil {
		return fail(ctx, err)
	}
	pair, err := s.uc.Refresh(ctx, req.RefreshToken, deviceMetadata(ctx))
	if err != nil {
		return fail(ctx, err)
	}
	pair.RefreshCookiePersistent = persistentCookie
	return success(ctx, tokenPairTransportResponse(ctx, pair, false))
}

// Logout handles POST /api/v1/auth/logout (§1.4).
func (s *AuthService) Logout(ctx transporthttp.Context) error {
	var req refreshRequest
	_ = ctx.Bind(&req) // body optional
	if usesRefreshCookie(ctx) {
		if err := validateCookieRequest(ctx.Request()); err != nil {
			return fail(ctx, err)
		}
		if cookie, err := ctx.Request().Cookie(refreshCookieName); err == nil {
			req.RefreshToken, _, _ = parseRefreshCookieValue(cookie.Value)
		}
	}
	if err := s.uc.Logout(ctx, req.RefreshToken); err != nil {
		return fail(ctx, err)
	}
	if usesRefreshCookie(ctx) {
		clearRefreshCookie(ctx)
	}
	return success(ctx, map[string]any{"ok": true})
}

// GetMe handles GET /api/v1/account/me (§1.10).
func (s *AuthService) GetMe(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	user, err := s.uc.GetProfile(ctx, userID)
	if err != nil {
		return fail(ctx, err)
	}
	view := toUserView(user)
	return success(ctx, view)
}

type loginDeviceView struct {
	Device      string `json:"device"`
	Browser     string `json:"browser"`
	IP          string `json:"ip,omitempty"`
	LastLoginAt string `json:"last_login_at"`
	IsCurrent   bool   `json:"is_current"`
}

// LoginDevices handles GET /api/v1/account/login_devices/list.
func (s *AuthService) LoginDevices(ctx transporthttp.Context) error {
	userID, sessionID, err := authIdentityFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	devices, err := s.uc.RecentLoginDevices(ctx, userID, sessionID)
	if err != nil {
		return fail(ctx, err)
	}
	items := make([]loginDeviceView, 0, len(devices))
	for _, device := range devices {
		view := toLoginDeviceView(device.UserAgent, device.ClientIP)
		view.LastLoginAt = device.LastLoginAt.UTC().Format(time.RFC3339Nano)
		view.IsCurrent = device.IsCurrent
		items = append(items, view)
	}
	return success(ctx, map[string]any{"items": items, "limit": biz.RecentLoginDeviceLimit})
}

type updateAccountRequest struct {
	WorkspaceID        string  `json:"workspace_id"`
	Name               *string `json:"name"`
	AccountContact     *string `json:"account_contact"`
	BillingContact     *string `json:"billing_contact"`
	DefaultWorkspaceID *string `json:"default_workspace_id"`
}

type updateLocaleRequest struct {
	Locale string `json:"locale"`
}

// UpdateLocale records a language explicitly selected by the authenticated
// user. Browser Accept-Language is deliberately not consulted here.
func (s *AuthService) UpdateLocale(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	if s.localeLim == nil {
		return fail(ctx, apierr.New(apierr.InternalError, "locale update rate limiter unavailable"))
	}
	allowed, retryAfter := s.localeLim.Allow(userID)
	if !allowed {
		retryAfterSeconds := int64((retryAfter + time.Second - 1) / time.Second)
		if retryAfterSeconds < 1 {
			retryAfterSeconds = 1
		}
		ctx.Response().Header().Set("Retry-After", strconv.FormatInt(retryAfterSeconds, 10))
		return fail(ctx, apierr.New(apierr.RateLimited, "too many locale update attempts"))
	}
	var req updateLocaleRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	user, err := s.uc.UpdateLocale(ctx, userID, req.Locale)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toUserView(user))
}

// UpdateAccount handles POST /api/v1/account/update (§1.11).
func (s *AuthService) UpdateAccount(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req updateAccountRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, req.WorkspaceID)
	if derr != nil {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid workspace_id"))
	}
	if _, err := s.ws.ResolveAccess(ctx, userID, wsID); err != nil {
		return fail(ctx, err)
	}
	in := biz.UpdateProfileInput{
		Name:           req.Name,
		AccountContact: req.AccountContact,
		BillingContact: req.BillingContact,
	}
	if req.DefaultWorkspaceID != nil {
		wsID, derr := idcodec.Decode(idcodec.PrefixWorkspace, *req.DefaultWorkspaceID)
		if derr != nil {
			return fail(ctx, apierr.New(apierr.ValidationFailed, "invalid default_workspace_id"))
		}
		if _, err := s.ws.ResolveAccess(ctx, userID, wsID); err != nil {
			return fail(ctx, err)
		}
		in.DefaultWorkspaceID = &wsID
	}
	user, err := s.uc.UpdateProfile(ctx, userID, in)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, toUserView(user))
}

// --- §1.7 forgot password ---------------------------------------------------

type forgotPasswordRequest struct {
	Email string `json:"email"`
}

// ForgotPassword handles POST /api/v1/auth/password/forgot (§1.7). Always
// returns accepted=true to avoid user enumeration; it does not expose whether
// an account exists or whether an email was queued.
func (s *AuthService) ForgotPassword(ctx transporthttp.Context) error {
	var req forgotPasswordRequest
	_ = ctx.Bind(&req)
	if err := s.enforceAuthLimit(ctx, "forgot", req.Email, 5, time.Hour); err != nil {
		return fail(ctx, err)
	}
	if err := s.uc.ForgotPassword(ctx, req.Email); err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"accepted": true})
}

// --- §1.8 reset password ----------------------------------------------------

type resetPasswordRequest struct {
	Token       string `json:"token"`
	NewPassword string `json:"new_password"`
}

// ResetPassword handles POST /api/v1/auth/password/reset (§1.8).
func (s *AuthService) ResetPassword(ctx transporthttp.Context) error {
	var req resetPasswordRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if err := s.uc.ResetPassword(ctx, req.Token, req.NewPassword); err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"ok": true, "requires_login": true})
}

// --- §1.9 change password ---------------------------------------------------

type changePasswordRequest struct {
	Current string `json:"current"`
	Next    string `json:"next"`
}

// ChangePassword handles POST /api/v1/account/password/change (§1.9).
func (s *AuthService) ChangePassword(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req changePasswordRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	changedAt, err := s.uc.ChangePassword(ctx, userID, req.Current, req.Next, "")
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{
		"ok":                  true,
		"password_changed_at": changedAt.UTC().Format("2006-01-02T15:04:05Z"),
	})
}

// RequestPasswordSetup sends a password setup link to the authenticated
// OAuth-only account's primary email.
func (s *AuthService) RequestPasswordSetup(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	if err := s.uc.RequestPasswordSetup(ctx, userID); err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"queued": true})
}

// --- §1.12 close account ----------------------------------------------------

type closeAccountRequest struct {
	Confirm string `json:"confirm"`
	Reason  string `json:"reason"`
}

// CloseAccount handles POST /api/v1/account/close (§1.12).
func (s *AuthService) CloseAccount(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req closeAccountRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	closure, err := s.uc.CloseAccount(ctx, userID, biz.CloseInput{Confirm: req.Confirm, Reason: req.Reason})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{
		"closure_id":       idcodec.Encode(idcodec.PrefixClosure, closure.ID),
		"processing_days":  7,
		"cancelable_until": closure.CancelableUntil.UTC().Format("2006-01-02T15:04:05Z"),
	})
}

// --- §1.5 OAuth start -------------------------------------------------------

type oauthStartRequest struct {
	Provider          string `json:"provider"`
	Redirect          string `json:"redirect"`
	Locale            string `json:"locale"`
	TurnstileResponse string `json:"cf-turnstile-response"`
}

// OAuthStart handles POST /api/v1/auth/oauth/start (§1.5).
func (s *AuthService) OAuthStart(ctx transporthttp.Context) error {
	var req oauthStartRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if err := s.verifyTurnstile(ctx, req.TurnstileResponse); err != nil {
		return fail(ctx, err)
	}
	res, err := s.oauth.Start(ctx, biz.StartInput{Provider: req.Provider, Redirect: req.Redirect, Intent: biz.OAuthIntentLogin, Locale: req.Locale})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{
		"authorize_url": res.AuthorizeURL,
		"state":         res.State,
	})
}

// --- §1.6 OAuth callback ----------------------------------------------------

type oauthCallbackRequest struct {
	Provider string `json:"provider"`
	Code     string `json:"code"`
	State    string `json:"state"`
}

// OAuthCallback handles POST /api/v1/auth/oauth/callback (§1.6).
func (s *AuthService) OAuthCallback(ctx transporthttp.Context) error {
	var req oauthCallbackRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	metadata := deviceMetadata(ctx)
	result, err := s.oauth.Callback(ctx, biz.CallbackInput{
		Provider: req.Provider,
		Code:     req.Code,
		State:    req.State,
		Device:   metadata,
	})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, authenticationTransportResponse(ctx, result, true))
}

type mfaCodeRequest struct {
	Code string `json:"code"`
}

type mfaEnrollStartRequest struct {
	CurrentPassword string `json:"current_password"`
}

type mfaVerifyRequest struct {
	ChallengeToken string `json:"challenge_token"`
	Code           string `json:"code"`
}

func noStore(ctx transporthttp.Context) {
	ctx.Response().Header().Set("Cache-Control", "no-store")
	ctx.Response().Header().Set("Pragma", "no-cache")
}

// MFAVerify finishes a first-factor login challenge and only then creates the
// formal access/refresh Session.
func (s *AuthService) MFAVerify(ctx transporthttp.Context) error {
	var req mfaVerifyRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if err := s.enforceAuthLimit(ctx, "mfa_challenge", req.ChallengeToken, 5, 5*time.Minute); err != nil {
		return fail(ctx, err)
	}
	if err := s.enforceAuthIPLimit(ctx, "mfa_ip", 30, 5*time.Minute); err != nil {
		return fail(ctx, err)
	}
	pair, err := s.uc.VerifyMFAChallenge(ctx, req.ChallengeToken, req.Code)
	if err != nil {
		return fail(ctx, err)
	}
	noStore(ctx)
	return success(ctx, tokenPairTransportResponse(ctx, pair, true))
}

func (s *AuthService) MFAEnrollStart(ctx transporthttp.Context) error {
	userID, sessionID, err := authIdentityFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req mfaEnrollStartRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	enrollment, err := s.uc.StartMFAEnrollment(ctx, userID, sessionID, req.CurrentPassword)
	if err != nil {
		return fail(ctx, err)
	}
	noStore(ctx)
	return success(ctx, map[string]any{
		"secret": enrollment.Secret, "otpauth_uri": enrollment.OTPAuthURI,
	})
}

func (s *AuthService) MFAEnrollConfirm(ctx transporthttp.Context) error {
	userID, sessionID, err := authIdentityFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req mfaCodeRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if err := s.enforceAuthLimit(ctx, "mfa_enroll", strconv.FormatInt(userID, 10), 5, 5*time.Minute); err != nil {
		return fail(ctx, err)
	}
	codes, err := s.uc.ConfirmMFAEnrollment(ctx, userID, sessionID, req.Code)
	if err != nil {
		return fail(ctx, err)
	}
	noStore(ctx)
	return success(ctx, map[string]any{"recovery_codes": codes})
}

func (s *AuthService) MFADisable(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req mfaCodeRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if err := s.enforceAuthLimit(ctx, "mfa_settings", strconv.FormatInt(userID, 10), 5, 5*time.Minute); err != nil {
		return fail(ctx, err)
	}
	if err := s.uc.DisableMFA(ctx, userID, req.Code); err != nil {
		return fail(ctx, err)
	}
	noStore(ctx)
	return success(ctx, map[string]any{"ok": true, "reauthentication_required": true})
}

func (s *AuthService) MFARecoveryCodesRegenerate(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req mfaCodeRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if err := s.enforceAuthLimit(ctx, "mfa_settings", strconv.FormatInt(userID, 10), 5, 5*time.Minute); err != nil {
		return fail(ctx, err)
	}
	codes, err := s.uc.RegenerateMFARecoveryCodes(ctx, userID, req.Code)
	if err != nil {
		return fail(ctx, err)
	}
	noStore(ctx)
	return success(ctx, map[string]any{
		"recovery_codes": codes, "reauthentication_required": true,
	})
}

// OAuthLinkStart creates a one-shot provider challenge bound to the current
// user and current persisted login session.
func (s *AuthService) OAuthLinkStart(ctx transporthttp.Context) error {
	userID, sessionID, err := authIdentityFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req oauthStartRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	res, err := s.oauth.Start(ctx, biz.StartInput{
		Provider: req.Provider, Redirect: req.Redirect, Intent: biz.OAuthIntentLink,
		UserID: userID, SessionID: sessionID,
	})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"authorize_url": res.AuthorizeURL, "state": res.State})
}

// OAuthLinkCallback consumes the link challenge and attaches the verified
// provider identity to the same authenticated account.
func (s *AuthService) OAuthLinkCallback(ctx transporthttp.Context) error {
	userID, sessionID, err := authIdentityFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req oauthCallbackRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	user, err := s.oauth.Link(ctx, biz.CallbackInput{
		Provider: req.Provider, Code: req.Code, State: req.State,
		UserID: userID, SessionID: sessionID,
	})
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"user": toUserView(user)})
}

type oauthUnlinkRequest struct {
	Provider string `json:"provider"`
}

func (s *AuthService) OAuthUnlink(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	var req oauthUnlinkRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	user, err := s.oauth.Unlink(ctx, userID, req.Provider)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{"user": toUserView(user)})
}

// --- helpers ----------------------------------------------------------------

// userIDFromCtx extracts and decodes the authenticated user's ID from the JWT
// context (set by JWTAuthFilter as the encoded u_<base36> subject).
func userIDFromCtx(ctx transporthttp.Context) (int64, error) {
	enc := mw.UserIDFromContext(ctx)
	if enc == "" {
		return 0, apierr.New(apierr.Unauthenticated, "not authenticated")
	}
	id, err := idcodec.Decode(idcodec.PrefixUser, enc)
	if err != nil {
		return 0, apierr.New(apierr.InvalidToken, "invalid subject")
	}
	return id, nil
}

func authIdentityFromCtx(ctx transporthttp.Context) (int64, int64, error) {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return 0, 0, err
	}
	sessionID, err := strconv.ParseInt(mw.SessionIDFromContext(ctx), 10, 64)
	if err != nil || sessionID <= 0 {
		return 0, 0, apierr.New(apierr.InvalidToken, "invalid session")
	}
	return userID, sessionID, nil
}

func deviceMetadata(ctx transporthttp.Context) biz.DeviceMetadata {
	req := ctx.Request()
	if req == nil {
		return biz.DeviceMetadata{}
	}
	return buildDeviceMetadata(req.Header.Get("User-Agent"), mw.ClientIPFromContext(ctx), req.Header.Get("X-Device-ID"))
}

func (s *AuthService) verifyTurnstile(ctx transporthttp.Context, token string) error {
	if s == nil {
		return turnstileForbidden()
	}
	return verifyTurnstileRequest(ctx, s.turnstile, token)
}

var (
	deviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{15,127}$`)
	chromePattern   = regexp.MustCompile(`(?:Chrome|CriOS)/([0-9]+)`)
	edgePattern     = regexp.MustCompile(`Edg/([0-9]+)`)
	firefoxPattern  = regexp.MustCompile(`(?:Firefox|FxiOS)/([0-9]+)`)
	safariPattern   = regexp.MustCompile(`Version/([0-9]+).+Safari/`)
)

func buildDeviceMetadata(userAgent, clientIP, rawDeviceID string) biz.DeviceMetadata {
	runes := []rune(strings.TrimSpace(userAgent))
	if len(runes) > 512 {
		runes = runes[:512]
	}
	metadata := biz.DeviceMetadata{UserAgent: string(runes), ClientIP: strings.TrimSpace(clientIP)}
	rawDeviceID = strings.TrimSpace(rawDeviceID)
	if deviceIDPattern.MatchString(rawDeviceID) {
		metadata.DeviceKeyHash = crypto.HashSHA256(rawDeviceID)
	}
	return metadata
}

func toLoginDeviceView(userAgent, clientIP string) loginDeviceView {
	device := "Unknown device"
	switch {
	case strings.Contains(userAgent, "iPhone"):
		device = "iPhone"
	case strings.Contains(userAgent, "iPad"):
		device = "iPad"
	case strings.Contains(userAgent, "Android"):
		device = "Android"
	case strings.Contains(userAgent, "Macintosh"):
		device = "macOS"
	case strings.Contains(userAgent, "Windows"):
		device = "Windows"
	case strings.Contains(userAgent, "Linux"):
		device = "Linux"
	case strings.HasPrefix(strings.ToLower(userAgent), "curl/"):
		device = "Command line"
	}
	browser := "Unknown browser"
	for _, candidate := range []struct {
		name    string
		pattern *regexp.Regexp
	}{
		{"Edge", edgePattern}, {"Chrome", chromePattern}, {"Firefox", firefoxPattern}, {"Safari", safariPattern},
	} {
		if match := candidate.pattern.FindStringSubmatch(userAgent); len(match) == 2 {
			browser = candidate.name + " " + match[1]
			break
		}
	}
	if strings.HasPrefix(strings.ToLower(userAgent), "curl/") {
		browser = "curl"
	}
	return loginDeviceView{Device: device, Browser: browser, IP: maskClientIP(clientIP)}
}

func maskClientIP(raw string) string {
	ip := net.ParseIP(strings.TrimSpace(raw))
	if ip == nil {
		return ""
	}
	if ipv4 := ip.To4(); ipv4 != nil {
		return strconv.Itoa(int(ipv4[0])) + "." + strconv.Itoa(int(ipv4[1])) + "." +
			strconv.Itoa(int(ipv4[2])) + ".*"
	}
	masked := ip.Mask(net.CIDRMask(64, 128))
	return masked.String() + "/64"
}

func (s *AuthService) enforceAuthLimit(ctx transporthttp.Context, scope, identity string, limit int, window time.Duration) error {
	if err := s.enforceAuthIdentityLimit(ctx, scope, identity, limit, window); err != nil {
		return err
	}
	return s.enforceAuthIPLimit(ctx, scope+"_ip", limit*3, window)
}

func (s *AuthService) enforceAuthIdentityLimit(ctx transporthttp.Context, scope, identity string, limit int, window time.Duration) error {
	identity = strings.ToLower(strings.TrimSpace(identity))
	if identity == "" {
		identity = "empty"
	}
	key := "rl:auth:" + scope + ":" + crypto.HashSHA256(identity)[:24]
	return s.checkAuthLimit(ctx, key, limit, window)
}

func (s *AuthService) enforceAuthIPLimit(ctx transporthttp.Context, scope string, limit int, window time.Duration) error {
	ip := strings.TrimSpace(mw.ClientIPFromContext(ctx))
	if ip == "" {
		ip = "unknown"
	}
	return s.checkAuthLimit(ctx, "rl:auth:"+scope+":"+crypto.HashSHA256(ip)[:24], limit, window)
}

func (s *AuthService) checkAuthLimit(ctx transporthttp.Context, key string, limit int, window time.Duration) error {
	if s.rateLim == nil {
		return apierr.New(apierr.InternalError, "authentication rate limiter unavailable")
	}
	allowed, err := s.rateLim.Allow(ctx, key, limit, window)
	if err != nil {
		return apierr.New(apierr.InternalError, "authentication rate limiter unavailable").WithCause(err)
	}
	if !allowed {
		retryAfter := window
		if reader, ok := s.rateLim.(interface {
			RetryAfter(context.Context, string) (time.Duration, error)
		}); ok {
			if remaining, retryErr := reader.RetryAfter(ctx, key); retryErr == nil && remaining > 0 {
				retryAfter = remaining
			}
		}
		retryAfterSeconds := int64((retryAfter + time.Second - 1) / time.Second)
		ctx.Response().Header().Set("Retry-After", strconv.FormatInt(retryAfterSeconds, 10))
		return apierr.New(apierr.RateLimited, "too many authentication attempts")
	}
	return nil
}
