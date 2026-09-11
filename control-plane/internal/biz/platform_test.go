package biz

import (
	"context"
	"testing"
)

func TestIdentityUsecaseRejectsUnknownAndUnsupportedRoles(t *testing.T) {
	for name, repo := range map[string]identityRepoStub{
		"unknown":     {},
		"unsupported": {7: {UserID: 7, Role: "owner"}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := NewIdentityUsecase(repo).Resolve(context.Background(), 7); err == nil {
				t.Fatal("invalid identity was accepted")
			}
		})
	}
}

func TestIdentityUsecaseReturnsAdminScope(t *testing.T) {
	uc := NewIdentityUsecase(identityRepoStub{7: {UserID: 7, Role: RoleAdmin}})
	scope, err := uc.ResolveUserScope(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	if !scope.AllUsers || scope.ActorUserID != 7 || scope.Role != RoleAdmin {
		t.Fatalf("scope = %#v", scope)
	}
}
