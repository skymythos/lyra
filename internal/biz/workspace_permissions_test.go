package biz

import "testing"

func TestWorkspaceRolePermissionDiff(t *testing.T) {
	tests := []struct {
		name        string
		from        string
		to          string
		wantGranted []string
		wantRevoked []string
	}{
		{
			name: "member to manager", from: RoleMember, to: RoleManager,
			wantGranted: []string{
				"workspace.settings.manage", "members.manage.standard", "apikey.manage.workspace",
				"usage.read.workspace", "routing_guards.manage", "billing.manage",
			},
		},
		{
			name: "manager to admin", from: RoleManager, to: RoleAdmin,
			wantGranted: []string{"members.manage.admin", "billing.topup", "audit.policy.manage"},
		},
		{
			name: "admin to manager", from: RoleAdmin, to: RoleManager,
			wantRevoked: []string{"members.manage.admin", "billing.topup", "audit.policy.manage"},
		},
		{
			name: "manager to member", from: RoleManager, to: RoleMember,
			wantRevoked: []string{
				"workspace.settings.manage", "members.manage.standard", "apikey.manage.workspace",
				"usage.read.workspace", "routing_guards.manage", "billing.manage",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			diff, err := DiffWorkspaceRolePermissions(tt.from, tt.to)
			if err != nil {
				t.Fatal(err)
			}
			if got := permissionIDs(diff.Granted); !sameStrings(got, tt.wantGranted) {
				t.Fatalf("granted = %v, want %v", got, tt.wantGranted)
			}
			if got := permissionIDs(diff.Revoked); !sameStrings(got, tt.wantRevoked) {
				t.Fatalf("revoked = %v, want %v", got, tt.wantRevoked)
			}
			assertPermissionPartition(t, tt.from, tt.to, diff)
		})
	}
}

func TestWorkspaceRolePermissionsRejectsUnknownRole(t *testing.T) {
	if _, err := WorkspaceRolePermissions("viewer"); err == nil {
		t.Fatal("expected unknown role to fail closed")
	}
}

func assertPermissionPartition(t *testing.T, from, to string, diff WorkspaceRolePermissionDiff) {
	t.Helper()
	before, _ := WorkspaceRolePermissions(from)
	after, _ := WorkspaceRolePermissions(to)
	if len(before) != len(diff.Revoked)+len(diff.Retained) {
		t.Fatalf("before partition mismatch: before=%d revoked=%d retained=%d", len(before), len(diff.Revoked), len(diff.Retained))
	}
	if len(after) != len(diff.Granted)+len(diff.Retained) {
		t.Fatalf("after partition mismatch: after=%d granted=%d retained=%d", len(after), len(diff.Granted), len(diff.Retained))
	}
}

func permissionIDs(items []WorkspacePermission) []string {
	result := make([]string, 0, len(items))
	for _, item := range items {
		result = append(result, item.ID)
	}
	return result
}

func sameStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}
