package biz

import "testing"

func TestWorkspaceKeySecretRequiresAdministrator(t *testing.T) {
	key := &APIKey{OwnerKind: "workspace"}
	for _, role := range []string{RoleMember, RoleManager, RoleAdmin} {
		allowed := canRevealAPIKeySecret(WorkspaceTypeEnterprise, &WorkspaceAccess{Role: role, MemberID: 1}, key)
		if allowed != (role == RoleAdmin) {
			t.Fatalf("workspace key reveal role=%s allowed=%v", role, allowed)
		}
	}
	if !canRevealAPIKeySecret(WorkspaceTypePersonal, &WorkspaceAccess{Role: RoleOwner, IsCreator: true}, key) {
		t.Fatal("workspace creator cannot reveal workspace key")
	}
}
