package middleware

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/securetoken"
	"github.com/apigo-labs/gateway-control-plane/pkg/jwt"
)

type contextKey string

const (
	CtxUserID          contextKey = "user_id"
	CtxOrgID           contextKey = "org_id"
	CtxRole            contextKey = "role"
	CtxPlan            contextKey = "plan"
	CtxSessionID       contextKey = "session_id"
	CtxGatewayMetering contextKey = "gateway_metering_authenticated"
	CtxBrowserOriginOK contextKey = "browser_origin_allowed"
)

const (
	InternalAPIAuthHeader = "X-Platform-Authorization"
)

func UserIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(CtxUserID).(string)
	return v
}

// BrowserOriginAllowed reports whether CORSFilter matched the request Origin
// against the configured exact allowlist.
func BrowserOriginAllowed(ctx context.Context) bool {
	allowed, _ := ctx.Value(CtxBrowserOriginOK).(bool)
	return allowed
}

func SessionIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(CtxSessionID).(string)
	return v
}

func WithGatewayMeteringAuth(ctx context.Context) context.Context {
	return context.WithValue(ctx, CtxGatewayMetering, true)
}

func GatewayMeteringAuthenticatedFromContext(ctx context.Context) bool {
	v, _ := ctx.Value(CtxGatewayMetering).(bool)
	return v
}

func resolveBearerToken(r *http.Request) string {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if authHeader == "" {
		return ""
	}
	tokenStr := strings.TrimPrefix(authHeader, "Bearer ")
	if tokenStr == authHeader {
		return ""
	}
	return strings.TrimSpace(tokenStr)
}

func resolveInternalAPIToken(r *http.Request) string {
	token := strings.TrimSpace(r.Header.Get(InternalAPIAuthHeader))
	if token == "" {
		return ""
	}
	token = strings.TrimPrefix(token, "Bearer ")
	return strings.TrimSpace(token)
}

// AccessSessionValidator checks the server-side session and account state for
// a cryptographically valid access token.
type AccessSessionValidator interface {
	ValidateAccessSession(ctx context.Context, claims *jwt.Claims) error
}

// JWTAuthFilter returns a HTTP filter that validates JWT tokens.
// Public paths are skipped.
func JWTAuthFilter(jwtSecret string, validator AccessSessionValidator) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" {
				http.Error(w, `{"code":401,"message":"missing authorization header"}`, http.StatusUnauthorized)
				return
			}

			tokenStr := strings.TrimPrefix(authHeader, "Bearer ")
			if tokenStr == authHeader {
				http.Error(w, `{"code":401,"message":"invalid authorization format"}`, http.StatusUnauthorized)
				return
			}

			claims, err := jwt.ParseToken(jwtSecret, tokenStr)
			if err != nil || validator == nil || validator.ValidateAccessSession(r.Context(), claims) != nil {
				http.Error(w, `{"code":401,"message":"invalid or expired token"}`, http.StatusUnauthorized)
				return
			}

			ctx := r.Context()
			ctx = context.WithValue(ctx, CtxUserID, claims.UserID)
			ctx = context.WithValue(ctx, CtxOrgID, claims.OrgID)
			ctx = context.WithValue(ctx, CtxRole, claims.Role)
			ctx = context.WithValue(ctx, CtxPlan, claims.Plan)
			ctx = context.WithValue(ctx, CtxSessionID, claims.ID)

			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// OptionalJWTAuthFilter validates a JWT when one is present and injects the
// user/org/role/plan into the context, but does NOT reject requests without a
// (valid) token. Used on public endpoints that personalise their response for
// logged-in callers (e.g. platform-scoped model pricing) while still serving
// anonymous callers the default/official view.
func OptionalJWTAuthFilter(jwtSecret string, validator AccessSessionValidator) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tokenStr := resolveBearerToken(r)
			if tokenStr != "" {
				if claims, err := jwt.ParseToken(jwtSecret, tokenStr); err == nil && validator != nil && validator.ValidateAccessSession(r.Context(), claims) == nil {
					ctx := r.Context()
					ctx = context.WithValue(ctx, CtxUserID, claims.UserID)
					ctx = context.WithValue(ctx, CtxOrgID, claims.OrgID)
					ctx = context.WithValue(ctx, CtxRole, claims.Role)
					ctx = context.WithValue(ctx, CtxPlan, claims.Plan)
					ctx = context.WithValue(ctx, CtxSessionID, claims.ID)
					r = r.WithContext(ctx)
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func InternalAPITokenFilter(internalAPIToken string) func(http.Handler) http.Handler {
	expectedToken := strings.TrimSpace(internalAPIToken)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !securetoken.ConstantTimeEqual(resolveInternalAPIToken(r), expectedToken) {
				http.Error(w, `{"code":401,"message":"invalid internal api token"}`, http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// GatewayMeteringTokenFilterFunc is the live-config-aware variant: the getter
// is called on every request, so admin `/system_configs/reload` (which swaps
// the LLM Gateway token in the live snapshot) takes effect without a restart.
// An empty getter result rejects the request with 401.
func GatewayMeteringTokenFilterFunc(getter func() string) func(http.Handler) http.Handler {
	if getter == nil {
		getter = func() string { return "" }
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			expected := strings.TrimSpace(getter())
			if !securetoken.AuthorizationHeaderMatches(r.Header.Get("Authorization"), expected) {
				http.Error(w, `{"code":401,"message":"invalid gateway token"}`, http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r.WithContext(WithGatewayMeteringAuth(r.Context())))
		})
	}
}

// CORSFilter allows only explicitly configured browser origins. API clients
// without an Origin header are unaffected. Exact allowlist matches may carry
// the refresh cookie; every other browser Origin is rejected before handlers.
func CORSFilter(allowedOrigins string) func(http.Handler) http.Handler {
	return CORSFilterFunc(func() []string {
		return strings.Split(allowedOrigins, ",")
	})
}

// CORSFilterFunc reads the exact origin allowlist for every request. This
// makes an already-constructed server observe live configuration swaps.
func CORSFilterFunc(getter func() []string) func(http.Handler) http.Handler {
	if getter == nil {
		getter = func() []string { return nil }
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := strings.TrimSpace(r.Header.Get("Origin"))
			if origin != "" {
				allowed := make(map[string]struct{})
				for _, candidate := range getter() {
					if candidate = strings.TrimSpace(candidate); candidate != "" {
						allowed[candidate] = struct{}{}
					}
				}
				if !originAllowlisted(origin, allowed) && !sameRequestOrigin(origin, r) {
					http.Error(w, "origin is not allowed", http.StatusForbidden)
					return
				} else {
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Set("Access-Control-Allow-Credentials", "true")
					w.Header().Add("Vary", "Origin")
					r = r.WithContext(context.WithValue(r.Context(), CtxBrowserOriginOK, true))
				}
			}
			w.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,PATCH,DELETE,OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type,Authorization,If-None-Match,X-Device-ID,X-Auth-Transport,x-api-key,anthropic-version")
			w.Header().Set("Access-Control-Max-Age", "86400")

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func originAllowlisted(origin string, allowed map[string]struct{}) bool {
	for _, candidate := range loopbackOriginEquivalents(origin) {
		if _, ok := allowed[candidate]; ok {
			return true
		}
	}
	return false
}

// loopbackOriginEquivalents treats localhost, 127.0.0.1 and [::1] as the same
// host for an exact scheme and port. Vite is documented at 127.0.0.1:5173 while
// local allowlists commonly list localhost:5173; browsers send those as distinct Origins.
func loopbackOriginEquivalents(origin string) []string {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return []string{origin}
	}
	if !isLoopbackHostname(parsed.Hostname()) {
		return []string{origin}
	}
	port := parsed.Port()
	hosts := []string{"localhost", "127.0.0.1", "[::1]"}
	out := make([]string, 0, len(hosts))
	for _, host := range hosts {
		if port == "" {
			out = append(out, parsed.Scheme+"://"+host)
			continue
		}
		out = append(out, parsed.Scheme+"://"+host+":"+port)
	}
	return out
}

func isLoopbackHostname(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1":
		return true
	default:
		return false
	}
}

func sameRequestOrigin(origin string, r *http.Request) bool {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return strings.EqualFold(parsed.Scheme, scheme) && strings.EqualFold(parsed.Host, r.Host)
}
