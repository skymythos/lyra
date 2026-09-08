package biz

import (
	"context"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

const (
	AnalyticsScopeWorkspace = "workspace"
	AnalyticsScopeSelf      = "self"
	AnalyticsScopeMember    = "member"
)

// AnalyticsScopeInput is shared by member-aware analytics surfaces. An empty
// scope preserves the legacy role default during rolling Website deployments.
type AnalyticsScopeInput struct {
	Scope    string
	MemberID *int64
}

func (uc *WorkspaceUsecase) ResolveAnalyticsMemberScope(
	ctx context.Context,
	userID, workspaceID int64,
	requested AnalyticsScopeInput,
) (*int64, error) {
	access, err := uc.ResolveAccess(ctx, userID, workspaceID)
	if err != nil {
		return nil, err
	}
	privileged := access.Role == RoleOwner || access.Role == RoleAdmin || access.Role == RoleManager
	self := func() (*int64, error) {
		if access.MemberID <= 0 {
			return nil, apierr.New(apierr.PermissionDenied, "workspace membership is unavailable")
		}
		id := access.MemberID
		return &id, nil
	}
	member := func() (*int64, error) {
		if !privileged {
			return nil, apierr.New(apierr.PermissionDenied, "not allowed to view other members")
		}
		if requested.MemberID == nil || *requested.MemberID <= 0 {
			return nil, apierr.New(apierr.ValidationFailed, "member scope requires member_id")
		}
		if _, ok, lookupErr := uc.repo.MemberRoleByID(ctx, workspaceID, *requested.MemberID); lookupErr != nil {
			return nil, lookupErr
		} else if !ok {
			return nil, apierr.New(apierr.ValidationFailed, "member_id is not an active workspace member")
		}
		id := *requested.MemberID
		return &id, nil
	}

	switch requested.Scope {
	case "":
		if !privileged {
			return self()
		}
		if requested.MemberID != nil {
			return member()
		}
		return nil, nil
	case AnalyticsScopeWorkspace:
		if !privileged {
			return nil, apierr.New(apierr.PermissionDenied, "not allowed to view workspace analytics")
		}
		if requested.MemberID != nil {
			return nil, apierr.New(apierr.ValidationFailed, "workspace scope does not accept member_id")
		}
		return nil, nil
	case AnalyticsScopeSelf:
		if requested.MemberID != nil {
			return nil, apierr.New(apierr.ValidationFailed, "self scope does not accept member_id")
		}
		return self()
	case AnalyticsScopeMember:
		return member()
	default:
		return nil, apierr.New(apierr.ValidationFailed, "invalid analytics scope")
	}
}
