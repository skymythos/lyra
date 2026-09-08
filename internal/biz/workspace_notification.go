package biz

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

const (
	NotificationKindMemberRoleChanged  = "member_role_changed"
	MailKindWorkspaceMemberRoleChanged = "workspace.member_role_changed"
)

// MemberRoleChange identifies one requested role mutation. The repository
// resolves the locked row's actual previous role before creating a delivery.
type MemberRoleChange struct {
	SourceRef   string
	ActorUserID int64
	ActorName   string
	ActorEmail  string
}

type MemberRoleChangeRecipient struct {
	UserID         int64
	Email          string
	WorkspaceLabel string
}

type MemberRoleChangeDelivery struct {
	Notification *Notification
	Mail         MailIntent
}

// BuildMemberRoleChangeDelivery owns the user-facing role-change presentation;
// persistence remains in the data adapter so all writes share one transaction.
func BuildMemberRoleChangeDelivery(workspaceID int64, previousRole, newRole string, change MemberRoleChange, recipient MemberRoleChangeRecipient, now time.Time) (*MemberRoleChangeDelivery, error) {
	if change.ActorUserID <= 0 {
		return nil, fmt.Errorf("role change actor is required")
	}
	actorName := strings.TrimSpace(change.ActorName)
	actorEmail := strings.ToLower(strings.TrimSpace(change.ActorEmail))
	if actorName == "" {
		actorName = actorEmail
	}
	if actorName == "" {
		return nil, fmt.Errorf("role change actor identity is required")
	}
	diff, err := DiffWorkspaceRolePermissions(previousRole, newRole)
	if err != nil {
		return nil, err
	}
	grantedJSON, err := marshalWorkspacePermissions(diff.Granted)
	if err != nil {
		return nil, err
	}
	revokedJSON, err := marshalWorkspacePermissions(diff.Revoked)
	if err != nil {
		return nil, err
	}
	title, err := json.Marshal(map[string]string{"zh": "Workspace 角色已变更", "en": "Workspace role changed"})
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(map[string]string{
		"zh": memberRoleChangeBodyZH(recipient.WorkspaceLabel, previousRole, newRole, actorName, actorEmail, diff),
		"en": memberRoleChangeBodyEN(recipient.WorkspaceLabel, previousRole, newRole, actorName, actorEmail, diff),
	})
	if err != nil {
		return nil, err
	}
	cta, err := json.Marshal(map[string]any{
		"href":  "/console/company",
		"label": map[string]string{"zh": "查看 Workspace", "en": "View workspace"},
	})
	if err != nil {
		return nil, err
	}
	return &MemberRoleChangeDelivery{
		Notification: &Notification{
			UserID: recipient.UserID, WorkspaceID: workspaceID, SourceRef: change.SourceRef,
			Kind: NotificationKindMemberRoleChanged, Severity: "info", Title: title, Body: body, CTA: cta, CreatedAt: now,
		},
		Mail: MailIntent{
			Kind: MailKindWorkspaceMemberRoleChanged, To: recipient.Email, SourceRef: change.SourceRef,
			ExpiresAt: now.Add(7 * 24 * time.Hour),
			Vars: map[string]string{
				"target_email": recipient.Email, "workspace_label": recipient.WorkspaceLabel,
				"workspace_id":  idcodec.Encode(idcodec.PrefixWorkspace, workspaceID),
				"previous_role": previousRole, "new_role": newRole, "source_ref": change.SourceRef,
				"changed_by_name": actorName, "changed_by_email": actorEmail,
				"permission_policy_version": WorkspacePermissionPolicyVersion,
				"granted_permissions":       grantedJSON, "revoked_permissions": revokedJSON,
			},
		},
	}, nil
}

func marshalWorkspacePermissions(items []WorkspacePermission) (string, error) {
	if items == nil {
		items = []WorkspacePermission{}
	}
	payload, err := json.Marshal(items)
	return string(payload), err
}

func memberRoleChangeBodyZH(workspaceLabel, previousRole, newRole, actorName, actorEmail string, diff WorkspaceRolePermissionDiff) string {
	body := fmt.Sprintf("%s 将你在企业 Workspace「%s」中的角色从 %s 调整为 %s。", actorDisplayZH(actorName, actorEmail), workspaceLabel, previousRole, newRole)
	if len(diff.Granted) > 0 {
		body += "\n新增权限：\n- " + strings.Join(permissionLabels(diff.Granted, true), "\n- ")
	}
	if len(diff.Revoked) > 0 {
		body += "\n失去权限：\n- " + strings.Join(permissionLabels(diff.Revoked, true), "\n- ")
	}
	return body
}

func memberRoleChangeBodyEN(workspaceLabel, previousRole, newRole, actorName, actorEmail string, diff WorkspaceRolePermissionDiff) string {
	body := fmt.Sprintf("%s changed your role in enterprise workspace %q from %s to %s.", actorDisplayEN(actorName, actorEmail), workspaceLabel, previousRole, newRole)
	if len(diff.Granted) > 0 {
		body += "\nPermissions added:\n- " + strings.Join(permissionLabels(diff.Granted, false), "\n- ")
	}
	if len(diff.Revoked) > 0 {
		body += "\nPermissions removed:\n- " + strings.Join(permissionLabels(diff.Revoked, false), "\n- ")
	}
	return body
}

func actorDisplayZH(name, email string) string {
	if email == "" || strings.EqualFold(name, email) {
		return name
	}
	return name + "（" + email + "）"
}

func actorDisplayEN(name, email string) string {
	if email == "" || strings.EqualFold(name, email) {
		return name
	}
	return name + " <" + email + ">"
}

func permissionLabels(items []WorkspacePermission, chinese bool) []string {
	labels := make([]string, 0, len(items))
	for _, item := range items {
		if chinese {
			labels = append(labels, item.LabelZH)
		} else {
			labels = append(labels, item.LabelEN)
		}
	}
	return labels
}
