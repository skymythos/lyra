package service

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net/http"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// IntegrationService exposes only installation-scoped identity and credential operations.
// Its token is independent from internal administrative tokens and inference credentials.
type IntegrationService struct {
	uc     *biz.IntegrationUsecase
	oidc   *biz.OIDCUsecase
	config conf.Integration
}

func NewIntegrationService(uc *biz.IntegrationUsecase, oidc *biz.OIDCUsecase, config conf.Integration) *IntegrationService {
	return &IntegrationService{uc: uc, oidc: oidc, config: config}
}
func (s *IntegrationService) authorize(ctx transporthttp.Context) error {
	actual := sha256.Sum256([]byte(ctx.Request().Header.Get("X-Platform-Authorization")))
	expected := sha256.Sum256([]byte(s.config.Token))
	if s.config.Token == "" || subtle.ConstantTimeCompare(actual[:], expected[:]) != 1 {
		return apierr.New(apierr.PermissionDenied, "integration authentication failed")
	}
	ctx.Response().Header().Set("Cache-Control", "no-store")
	return nil
}
func integrationFailure(ctx transporthttp.Context, err error) error {
	if errors.Is(err, biz.ErrIntegrationUnavailable) {
		return ctx.Result(http.StatusServiceUnavailable, map[string]any{"code": 503, "message": "integration propagation pending; retry the same ensure", "data": nil})
	}
	appErr := apierr.From(err)
	status := appErr.HTTPStatus
	switch appErr.Code {
	case apierr.PermissionDenied:
		status = http.StatusForbidden
	case apierr.ValidationFailed:
		status = http.StatusUnprocessableEntity
	case apierr.ResourceNotFound:
		status = http.StatusNotFound
	}
	return ctx.Result(status, map[string]any{"code": int(appErr.Code), "message": appErr.Message, "data": nil})
}
func (s *IntegrationService) Capabilities(ctx transporthttp.Context) error {
	if err := s.authorize(ctx); err != nil {
		return integrationFailure(ctx, err)
	}
	return success(ctx, map[string]any{"version": "v1", "catalog_version": "ai-gateway.v1", "operations": []string{"members.ensure", "members.get", "credentials.ensure", "platform-credential.ensure"}})
}
func (s *IntegrationService) EnsureMember(ctx transporthttp.Context) error {
	if err := s.authorize(ctx); err != nil {
		return integrationFailure(ctx, err)
	}
	var in biz.ManagedMemberInput
	if err := bindJSON(ctx, &in); err != nil {
		return integrationFailure(ctx, err)
	}
	member, err := s.uc.EnsureMember(ctx, in)
	if err != nil {
		return integrationFailure(ctx, err)
	}
	return success(ctx, map[string]any{"member": member})
}
func (s *IntegrationService) GetMember(ctx transporthttp.Context) error {
	if err := s.authorize(ctx); err != nil {
		return integrationFailure(ctx, err)
	}
	member, err := s.uc.GetMember(ctx, ctx.Query().Get("external_id"))
	if err != nil {
		return integrationFailure(ctx, err)
	}
	return success(ctx, map[string]any{"member": member})
}
func (s *IntegrationService) EnsureCredential(ctx transporthttp.Context) error {
	if err := s.authorize(ctx); err != nil {
		return integrationFailure(ctx, err)
	}
	var in struct {
		ExternalID string `json:"external_id"`
	}
	if err := bindJSON(ctx, &in); err != nil {
		return integrationFailure(ctx, err)
	}
	key, err := s.uc.EnsureCredential(ctx, in.ExternalID)
	if err != nil {
		return integrationFailure(ctx, err)
	}
	return success(ctx, key)
}
func (s *IntegrationService) EnsurePlatformCredential(ctx transporthttp.Context) error {
	if err := s.authorize(ctx); err != nil {
		return integrationFailure(ctx, err)
	}
	key, err := s.uc.EnsurePlatformCredential(ctx)
	if err != nil {
		return integrationFailure(ctx, err)
	}
	return success(ctx, key)
}

const oidcBindingCookie = "gateway_oidc_binding"

func (s *IntegrationService) OIDCConfig(ctx transporthttp.Context) error {
	ctx.Response().Header().Set("Cache-Control", "no-store")
	return success(ctx, map[string]any{"enabled": s.oidc.Enabled(), "login_url": "/api/v1/auth/oidc/login"})
}
func (s *IntegrationService) OIDCLogin(ctx transporthttp.Context) error {
	result, err := s.oidc.Begin(ctx)
	if err != nil {
		return fail(ctx, apierr.New(apierr.InternalError, "identity provider is unavailable"))
	}
	http.SetCookie(ctx.Response(), &http.Cookie{Name: oidcBindingCookie, Value: result.Binding, Path: "/api/v1/auth/oidc", HttpOnly: true, Secure: !s.config.AllowHTTP, SameSite: http.SameSiteLaxMode, MaxAge: 300})
	http.Redirect(ctx.Response(), ctx.Request(), result.URL, http.StatusFound)
	return nil
}
func (s *IntegrationService) OIDCCallback(ctx transporthttp.Context) error {
	cookie, err := ctx.Request().Cookie(oidcBindingCookie)
	if err != nil {
		return fail(ctx, apierr.New(apierr.InvalidToken, "OIDC browser transaction missing"))
	}
	http.SetCookie(ctx.Response(), &http.Cookie{Name: oidcBindingCookie, Path: "/api/v1/auth/oidc", HttpOnly: true, Secure: !s.config.AllowHTTP, SameSite: http.SameSiteLaxMode, MaxAge: -1})
	pair, err := s.oidc.Complete(ctx, ctx.Query().Get("state"), ctx.Query().Get("code"), cookie.Value, deviceMetadata(ctx))
	if err != nil {
		return fail(ctx, apierr.New(apierr.InvalidToken, "OIDC sign in failed"))
	}
	setRefreshCookie(ctx, pair)
	ctx.Response().Header().Set("Cache-Control", "no-store")
	http.Redirect(ctx.Response(), ctx.Request(), "/workspace/overview", http.StatusFound)
	return nil
}
