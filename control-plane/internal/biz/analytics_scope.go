package biz

import (
	"context"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

const (
	AnalyticsScopeInstance = "instance"
	AnalyticsScopeSelf     = "self"
	AnalyticsScopeUser     = "user"
)

// AnalyticsScopeInput selects either the whole instance or one user.
type AnalyticsScopeInput struct {
	Scope  string
	UserID *int64
}

// ResolveAnalyticsUserScope resolves a requested analytics scope. Members can
// only inspect themselves; administrators can inspect the instance or one user.
func (uc *IdentityUsecase) ResolveAnalyticsUserScope(ctx context.Context, actorUserID int64, requested AnalyticsScopeInput) (*int64, error) {
	identity, err := uc.Resolve(ctx, actorUserID)
	if err != nil {
		return nil, err
	}
	self := func() *int64 {
		id := identity.UserID
		return &id
	}
	switch requested.Scope {
	case "":
		if !identity.IsAdmin() {
			return self(), nil
		}
		return requested.UserID, nil
	case AnalyticsScopeInstance:
		if !identity.IsAdmin() {
			return nil, apierr.New(apierr.PermissionDenied, "not allowed to view instance analytics")
		}
		if requested.UserID != nil {
			return nil, apierr.New(apierr.ValidationFailed, "instance scope does not accept user_id")
		}
		return nil, nil
	case AnalyticsScopeSelf:
		if requested.UserID != nil {
			return nil, apierr.New(apierr.ValidationFailed, "self scope does not accept user_id")
		}
		return self(), nil
	case AnalyticsScopeUser:
		if !identity.IsAdmin() {
			return nil, apierr.New(apierr.PermissionDenied, "not allowed to view other users")
		}
		if requested.UserID == nil || *requested.UserID <= 0 {
			return nil, apierr.New(apierr.ValidationFailed, "user scope requires user_id")
		}
		return requested.UserID, nil
	default:
		return nil, apierr.New(apierr.ValidationFailed, "invalid analytics scope")
	}
}
