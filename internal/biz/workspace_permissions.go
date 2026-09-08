package biz

import "fmt"

const WorkspacePermissionPolicyVersion = "workspace-rbac.v1"

// WorkspacePermission is a stable, presentation-ready snapshot of one
// user-visible operation boundary. IDs are the contract; labels are copied
// into notifications so historical deliveries do not change when copy does.
type WorkspacePermission struct {
	ID      string `json:"id"`
	LabelZH string `json:"label_zh"`
	LabelEN string `json:"label_en"`
}

type WorkspaceRolePermissionDiff struct {
	Granted  []WorkspacePermission
	Revoked  []WorkspacePermission
	Retained []WorkspacePermission
}

var workspaceBasePermissions = []WorkspacePermission{
	{ID: "workspace.access", LabelZH: "访问 Workspace 并使用对话与模型服务", LabelEN: "Access the workspace and use chat and model services"},
	{ID: "apikey.manage.self", LabelZH: "查看并管理分配给自己的 API Key", LabelEN: "View and manage API keys assigned to you"},
	{ID: "usage.read.self", LabelZH: "查看自己的用量、请求日志和审计记录", LabelEN: "View your own usage, request logs, and audit history"},
	{ID: "privacy.export.self", LabelZH: "导出自己的账号与请求数据", LabelEN: "Export your own account and request data"},
}

var workspaceManagerPermissions = []WorkspacePermission{
	{ID: "workspace.settings.manage", LabelZH: "管理 Workspace 设置和 API Key 默认限流模板", LabelEN: "Manage workspace settings and the default API-key limit template"},
	{ID: "members.manage.standard", LabelZH: "邀请和管理 Manager、Member 成员", LabelEN: "Invite and manage Manager and Member accounts"},
	{ID: "apikey.manage.workspace", LabelZH: "创建、分配和管理团队 API Key", LabelEN: "Create, assign, and manage team API keys"},
	{ID: "usage.read.workspace", LabelZH: "查看全 Workspace 的用量、请求日志和审计记录", LabelEN: "View workspace-wide usage, request logs, and audit history"},
	{ID: "routing_guards.manage", LabelZH: "管理路由策略和用量保护策略", LabelEN: "Manage routing policies and usage guards"},
	{ID: "billing.manage", LabelZH: "查看账务并管理账单设置与导出", LabelEN: "View billing and manage billing settings and exports"},
}

var workspaceAdminPermissions = []WorkspacePermission{
	{ID: "members.manage.admin", LabelZH: "授予、撤销 Admin 角色并管理 Admin 成员", LabelEN: "Grant or revoke Admin roles and manage Admin accounts"},
	{ID: "billing.topup", LabelZH: "为 Workspace 充值并管理充值支付", LabelEN: "Add funds to the workspace and manage top-up payments"},
	{ID: "audit.policy.manage", LabelZH: "修改审计日志保留策略", LabelEN: "Change the audit retention policy"},
}

// WorkspaceRolePermissions returns capabilities in stable presentation order.
// Enterprise role changes only accept admin, manager, and member.
func WorkspaceRolePermissions(role string) ([]WorkspacePermission, error) {
	permissions := append([]WorkspacePermission(nil), workspaceBasePermissions...)
	switch role {
	case RoleMember:
		return permissions, nil
	case RoleManager:
		return append(permissions, workspaceManagerPermissions...), nil
	case RoleAdmin:
		permissions = append(permissions, workspaceManagerPermissions...)
		return append(permissions, workspaceAdminPermissions...), nil
	default:
		return nil, fmt.Errorf("unsupported enterprise workspace role %q", role)
	}
}

func DiffWorkspaceRolePermissions(previousRole, newRole string) (WorkspaceRolePermissionDiff, error) {
	before, err := WorkspaceRolePermissions(previousRole)
	if err != nil {
		return WorkspaceRolePermissionDiff{}, err
	}
	after, err := WorkspaceRolePermissions(newRole)
	if err != nil {
		return WorkspaceRolePermissionDiff{}, err
	}
	beforeIDs := make(map[string]struct{}, len(before))
	afterIDs := make(map[string]struct{}, len(after))
	for _, permission := range before {
		beforeIDs[permission.ID] = struct{}{}
	}
	for _, permission := range after {
		afterIDs[permission.ID] = struct{}{}
	}
	diff := WorkspaceRolePermissionDiff{}
	for _, permission := range after {
		if _, existed := beforeIDs[permission.ID]; existed {
			diff.Retained = append(diff.Retained, permission)
		} else {
			diff.Granted = append(diff.Granted, permission)
		}
	}
	for _, permission := range before {
		if _, retained := afterIDs[permission.ID]; !retained {
			diff.Revoked = append(diff.Revoked, permission)
		}
	}
	return diff, nil
}
