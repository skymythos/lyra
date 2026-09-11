package middleware

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

type platformContextKey string

const (
	CtxPlatformUserID platformContextKey = "platform_user_id"
	CtxPlatformRole   platformContextKey = "platform_role"
)

type PlatformScopeResolver interface {
	Resolve(context.Context, int64) (*biz.UserIdentity, error)
}

// PlatformScopeFilter attaches the persisted user identity. Request fields
// cannot select or override the process-wide platform scope.
func PlatformScopeFilter(resolver PlatformScopeResolver) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userID, err := idcodec.Decode(idcodec.PrefixUser, UserIDFromContext(r.Context()))
			if err != nil || resolver == nil {
				writePlatformScopeError(w, apierr.New(apierr.Unauthenticated, "not authenticated"))
				return
			}
			identity, err := resolver.Resolve(r.Context(), userID)
			if err != nil {
				writePlatformScopeError(w, err)
				return
			}
			ctx := context.WithValue(r.Context(), CtxPlatformUserID, identity.UserID)
			ctx = context.WithValue(ctx, CtxPlatformRole, identity.Role)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func writePlatformScopeError(w http.ResponseWriter, err error) {
	appErr := apierr.From(err)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(appErr.HTTPStatus)
	response := map[string]any{"code": int(appErr.Code), "message": appErr.Message, "data": nil}
	if len(appErr.Details) > 0 {
		response["details"] = appErr.Details
	}
	_ = json.NewEncoder(w).Encode(response)
}

func PlatformUserIDFromContext(ctx context.Context) int64 {
	value, _ := ctx.Value(CtxPlatformUserID).(int64)
	return value
}

func PlatformRoleFromContext(ctx context.Context) string {
	value, _ := ctx.Value(CtxPlatformRole).(string)
	return value
}
