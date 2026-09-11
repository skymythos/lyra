package biz

import (
	"context"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"testing"
)

func TestAnalyticsScopeMemberDefaultsToSelf(t *testing.T) {
	uc := NewIdentityUsecase(routingIdentityRepo{RoleMember})
	got, err := uc.ResolveAnalyticsUserScope(context.Background(), 1, AnalyticsScopeInput{})
	if err != nil || got == nil || *got != 1 {
		t.Fatalf("scope=%v err=%v", got, err)
	}
}
func TestAnalyticsScopeMemberCannotReadInstance(t *testing.T) {
	uc := NewIdentityUsecase(routingIdentityRepo{RoleMember})
	_, err := uc.ResolveAnalyticsUserScope(context.Background(), 1, AnalyticsScopeInput{Scope: AnalyticsScopeInstance})
	if apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("error=%v", err)
	}
}
func TestAnalyticsScopeAdminCanSelectUser(t *testing.T) {
	uc := NewIdentityUsecase(routingIdentityRepo{RoleAdmin})
	id := int64(9)
	got, err := uc.ResolveAnalyticsUserScope(context.Background(), 1, AnalyticsScopeInput{Scope: AnalyticsScopeUser, UserID: &id})
	if err != nil || got == nil || *got != 9 {
		t.Fatalf("scope=%v err=%v", got, err)
	}
}
