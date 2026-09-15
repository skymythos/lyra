package data

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestGatewayAPIKeyStatusUsesStoredProjectKeyStatus(t *testing.T) {
	ak := APIKey{Status: biz.APIKeyActive, ScopeType: biz.APIKeyScopeProject}
	got := gatewayAPIKeyStatus(ak, true, biz.ProjectDisabled, false, false)
	if got != biz.APIKeyActive {
		t.Fatalf("project key status=%q, want stored active even when the project row is disabled", got)
	}
}

func TestGatewayAPIKeyStatusFailsClosedForMissingProject(t *testing.T) {
	ak := APIKey{Status: biz.APIKeyActive, ScopeType: biz.APIKeyScopeProject}
	got := gatewayAPIKeyStatus(ak, false, "", false, false)
	if got != biz.APIKeyDisabled {
		t.Fatalf("missing project status=%q, want disabled", got)
	}
}

func TestGatewayAPIKeyStatusStillGatesUserKeys(t *testing.T) {
	ak := APIKey{Status: biz.APIKeyActive, ScopeType: biz.APIKeyScopeUser}
	got := gatewayAPIKeyStatus(ak, false, "", true, false)
	if got != biz.APIKeyDisabled {
		t.Fatalf("inactive user key status=%q, want disabled", got)
	}
}
