package biz

import (
	"context"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

const (
	RoleAdmin       = "admin"
	RoleMember      = "member"
	AccessActive    = "active"
	AccessSuspended = "suspended"
)

type UserIdentity struct {
	UserID int64
	Role   string
}

func (i *UserIdentity) IsAdmin() bool { return i != nil && i.Role == RoleAdmin }

type UserScope struct {
	ActorUserID int64
	Role        string
	AllUsers    bool
}

type UserIdentityRepo interface {
	ResolveUserIdentity(context.Context, int64) (*UserIdentity, error)
}

type IdentityUsecase struct{ repo UserIdentityRepo }

func NewIdentityUsecase(repo UserIdentityRepo) *IdentityUsecase { return &IdentityUsecase{repo: repo} }

func (uc *IdentityUsecase) Resolve(ctx context.Context, userID int64) (*UserIdentity, error) {
	if userID <= 0 || uc == nil || uc.repo == nil {
		return nil, apierr.New(apierr.Unauthenticated, "not authenticated")
	}
	identity, err := uc.repo.ResolveUserIdentity(ctx, userID)
	if err != nil {
		return nil, err
	}
	if identity == nil {
		return nil, apierr.New(apierr.PermissionDenied, "account access is unavailable")
	}
	if identity.Role != RoleAdmin && identity.Role != RoleMember {
		return nil, apierr.New(apierr.PermissionDenied, "unsupported account role")
	}
	return identity, nil
}

func (uc *IdentityUsecase) RequireAdmin(ctx context.Context, userID int64) (*UserIdentity, error) {
	identity, err := uc.Resolve(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !identity.IsAdmin() {
		return nil, apierr.New(apierr.PermissionDenied, "requires platform administrator")
	}
	return identity, nil
}

func (uc *IdentityUsecase) ResolveUserScope(ctx context.Context, userID int64) (*UserScope, error) {
	identity, err := uc.Resolve(ctx, userID)
	if err != nil {
		return nil, err
	}
	return &UserScope{ActorUserID: identity.UserID, Role: identity.Role, AllUsers: identity.IsAdmin()}, nil
}
