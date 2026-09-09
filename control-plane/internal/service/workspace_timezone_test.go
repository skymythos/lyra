package service

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestWorkspaceViewIncludesDefaultTimezone(t *testing.T) {
	view := toWorkspaceView(&biz.Workspace{
		ID: 22, Type: biz.WorkspaceTypeEnterprise, Role: biz.RoleManager,
		Label: "Acme", Timezone: "America/New_York",
	})
	if view.Timezone != "America/New_York" {
		t.Fatalf("timezone = %q", view.Timezone)
	}
}
