package biz

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBuildMemberRoleChangeDeliveryCarriesBothChannelContracts(t *testing.T) {
	now := time.Date(2026, 7, 20, 8, 0, 0, 0, time.UTC)
	delivery, err := BuildMemberRoleChangeDelivery(9, RoleManager, RoleMember, MemberRoleChange{
		SourceRef: "member_role_change:123", ActorUserID: 11, ActorName: "Alex", ActorEmail: "alex@example.com",
	}, MemberRoleChangeRecipient{
		UserID: 7, Email: "member@example.com", WorkspaceLabel: "Acme",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if delivery.Notification.Kind != NotificationKindMemberRoleChanged || delivery.Notification.UserID != 7 || delivery.Notification.SourceRef != "member_role_change:123" {
		t.Fatalf("notification = %+v", delivery.Notification)
	}
	var cta struct {
		Href string `json:"href"`
	}
	if err := json.Unmarshal(delivery.Notification.CTA, &cta); err != nil || cta.Href != "/console/company" {
		t.Fatalf("notification cta = %s, %v", delivery.Notification.CTA, err)
	}
	if delivery.Mail.Kind != MailKindWorkspaceMemberRoleChanged || delivery.Mail.To != "member@example.com" || delivery.Mail.SourceRef != "member_role_change:123" {
		t.Fatalf("mail = %+v", delivery.Mail)
	}
	wantVars := map[string]string{
		"target_email": "member@example.com", "workspace_label": "Acme",
		"previous_role": RoleManager, "new_role": RoleMember, "source_ref": "member_role_change:123",
		"changed_by_name": "Alex", "changed_by_email": "alex@example.com",
		"permission_policy_version": WorkspacePermissionPolicyVersion,
	}
	for key, want := range wantVars {
		if got := delivery.Mail.Vars[key]; got != want {
			t.Fatalf("mail var %s = %q, want %q", key, got, want)
		}
	}
	if delivery.Mail.Vars["granted_permissions"] != "[]" {
		t.Fatalf("granted permissions = %s", delivery.Mail.Vars["granted_permissions"])
	}
	var revoked []WorkspacePermission
	if err := json.Unmarshal([]byte(delivery.Mail.Vars["revoked_permissions"]), &revoked); err != nil {
		t.Fatal(err)
	}
	if got := permissionIDs(revoked); !sameStrings(got, []string{
		"workspace.settings.manage", "members.manage.standard", "apikey.manage.workspace",
		"usage.read.workspace", "routing_guards.manage", "billing.manage",
	}) {
		t.Fatalf("revoked permissions = %v", got)
	}
	var body map[string]string
	if err := json.Unmarshal(delivery.Notification.Body, &body); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Alex", "alex@example.com", "失去权限", "Manage workspace settings"} {
		if !containsEither(body, want) {
			t.Fatalf("notification body missing %q: %+v", want, body)
		}
	}
}

func TestBuildMemberRoleChangeDeliveryFallsBackToActorEmail(t *testing.T) {
	delivery, err := BuildMemberRoleChangeDelivery(9, RoleMember, RoleManager, MemberRoleChange{
		SourceRef: "member_role_change:124", ActorUserID: 11, ActorEmail: "alex@example.com",
	}, MemberRoleChangeRecipient{UserID: 7, Email: "member@example.com", WorkspaceLabel: "Acme"}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if got := delivery.Mail.Vars["changed_by_name"]; got != "alex@example.com" {
		t.Fatalf("changed_by_name = %q", got)
	}
	var body map[string]string
	if err := json.Unmarshal(delivery.Notification.Body, &body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(body["en"], "alex@example.com changed your role") {
		t.Fatalf("notification body = %+v", body)
	}
}

func containsEither(body map[string]string, want string) bool {
	return strings.Contains(body["zh"], want) || strings.Contains(body["en"], want)
}
