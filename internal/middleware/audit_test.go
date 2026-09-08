package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

func TestIsAuditMutationOnlyIncludesConsoleManagementActions(t *testing.T) {
	auditedRoutes := []string{
		"/api/v1/account/update",
		"/api/v1/account/locale/update",
		"/api/v1/workspace/update",
		"/api/v1/member/invite",
		"/api/v1/member/update",
		"/api/v1/member/remove",
		"/api/v1/member/resend_invite",
		"/api/v1/apikey/create",
		"/api/v1/apikey/update_limits",
		"/api/v1/apikey/set_status",
		"/api/v1/apikey/rotate",
		"/api/v1/apikey/delete",
		"/api/v1/routing/policy/create",
		"/api/v1/routing/policy/update",
		"/api/v1/routing/policy/set_status",
		"/api/v1/routing/policy/delete",
		"/api/v1/routing/policy/bind",
		"/api/v1/routing/policy/unbind",
		"/api/v1/audit/policy/update",
	}
	for _, path := range auditedRoutes {
		if !isAuditMutation(http.MethodPost, path) {
			t.Fatalf("Console management route POST %s should be audited", path)
		}
	}

	excludedRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/audit/list"},
		{http.MethodPost, "/api/v1/workspace/create"},
		{http.MethodPost, "/api/v1/billing/topup/checkout"},
		{http.MethodGet, "/api/v1/billing/topup/confirm"},
		{http.MethodPost, "/api/v1/payments/cancel"},
		{http.MethodPost, "/api/v1/usage/guards/update"},
		{http.MethodPost, "/api/v1/privacy/export/create"},
		{http.MethodPost, "/api/v1/notification/read_all"},
		{http.MethodPost, "/api/v1/member/my_invite/reject"},
	}
	for _, route := range excludedRoutes {
		if isAuditMutation(route.method, route.path) {
			t.Fatalf("non-management route %s %s should not be audited", route.method, route.path)
		}
	}

	chatRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/chat/model/list"},
		{http.MethodPost, "/api/v1/chat/message/send"},
	}
	for _, route := range chatRoutes {
		if isAuditMutation(route.method, route.path) {
			t.Fatalf("Chat route %s %s should not be audited", route.method, route.path)
		}
	}
}

func TestAuditWorkspaceIDDoesNotMisattributeLargeBody(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/member/invite", strings.NewReader("{}"))
	req.ContentLength = 1<<20 + 1
	req = req.WithContext(context.WithValue(req.Context(), CtxOrgID, "ws_123"))
	if got := auditWorkspaceID(req); got != 0 {
		t.Fatalf("large body workspace = %d, want 0", got)
	}
}

func TestAuditWorkspaceIDRequiresExplicitRequestScope(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/apikey/delete", strings.NewReader(`{"key_id":"key_1"}`))
	req = req.WithContext(context.WithValue(req.Context(), CtxOrgID, idcodec.Encode(idcodec.PrefixWorkspace, 123)))
	if got := auditWorkspaceID(req); got != 0 {
		t.Fatalf("implicit JWT workspace = %d, want 0", got)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/billing/topup/confirm?workspace_id="+idcodec.Encode(idcodec.PrefixWorkspace, 123), nil)
	if got := auditWorkspaceID(req); got != 123 {
		t.Fatalf("explicit query workspace = %d, want 123", got)
	}
}

func TestAuditWorkspaceIDReadsChunkedManagementBody(t *testing.T) {
	encoded := idcodec.Encode(idcodec.PrefixWorkspace, 123)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/apikey/create", strings.NewReader(`{"workspace_id":"`+encoded+`","name":"test"}`))
	req.ContentLength = -1
	if got := auditWorkspaceID(req); got != 123 {
		t.Fatalf("chunked workspace = %d, want 123", got)
	}
}

func TestResponseAuditDetailsIncludesUpdatedMember(t *testing.T) {
	body := []byte(`{"code":0,"data":{"id":"mem_abc","name":"Alice","email":"alice@example.com","role":"manager","status":"active"}}`)
	targetType, targetID, targetName, attributes := responseAuditDetails("/api/v1/member/update", []byte(`{"member_id":"mem_abc","role":"manager"}`), body)
	if targetType != "member" || targetID != "mem_abc" || targetName != "Alice" {
		t.Fatalf("target = (%q, %q, %q)", targetType, targetID, targetName)
	}
	if attributes["role"] != "manager" || attributes["status"] != "active" {
		t.Fatalf("attributes = %#v", attributes)
	}
}

func TestResponseAuditDetailsUsesRequestTargetForDelete(t *testing.T) {
	targetType, targetID, _, _ := responseAuditDetails("/api/v1/apikey/delete", []byte(`{"key_id":"key_123"}`), []byte(`{"code":0,"data":{"ok":true}}`))
	if targetType != "api_key" || targetID != "key_123" {
		t.Fatalf("target = (%q, %q)", targetType, targetID)
	}
}

func TestResponseAuditDetailsCapturesCreatedAPIKeyOwnershipWithoutSecret(t *testing.T) {
	request := []byte(`{"workspace_id":"ws_123","name":"Production","member_id":"mem_owner","billing_type":"credit_balance","use":"gateway"}`)
	response := []byte(`{"code":0,"data":{"key":{"id":"key_123","name":"Production","member_id":"mem_owner","owner_name":"Alice","billing_type":"credit_balance","use":"gateway","request_prefix":"sk-apg-abc"},"full_secret":"sk-apg-must-not-leak"}}`)
	targetType, targetID, targetName, attributes := responseAuditDetails("/api/v1/apikey/create", request, response)
	if targetType != "api_key" || targetID != "key_123" || targetName != "Production" {
		t.Fatalf("target = (%q, %q, %q)", targetType, targetID, targetName)
	}
	for key, want := range map[string]any{
		"key_name":     "Production",
		"member_id":    "mem_owner",
		"owner_name":   "Alice",
		"billing_type": "credit_balance",
		"use":          "gateway",
	} {
		if got := attributes[key]; got != want {
			t.Fatalf("attributes[%q] = %#v, want %#v; all=%#v", key, got, want, attributes)
		}
	}
	if _, leaked := attributes["full_secret"]; leaked {
		t.Fatalf("full secret leaked in attributes: %#v", attributes)
	}
}

func TestResponseAuditDetailsCapturesProfileChangedFieldsWithoutContactValues(t *testing.T) {
	request := []byte(`{"workspace_id":"ws_123","name":"Alice","account_contact":"private@example.com"}`)
	response := []byte(`{"code":0,"data":{"id":"usr_abc","name":"Alice","account_contact":"private@example.com"}}`)
	targetType, targetID, targetName, attributes := responseAuditDetails("/api/v1/account/update", request, response)
	if targetType != "user" || targetID != "usr_abc" || targetName != "Alice" {
		t.Fatalf("target = (%q, %q, %q)", targetType, targetID, targetName)
	}
	fields, ok := attributes["changed_fields"].([]string)
	if !ok || len(fields) != 2 || fields[0] != "name" || fields[1] != "account_contact" {
		t.Fatalf("changed_fields = %#v", attributes["changed_fields"])
	}
	if _, leaked := attributes["account_contact"]; leaked {
		t.Fatalf("contact value leaked in attributes: %#v", attributes)
	}
}

func TestResponseAuditDetailsCapturesWorkspaceDefaultKeyLimits(t *testing.T) {
	request := []byte(`{"workspace_id":"ws_123","api_key_default_limits":{"day_limit_usd":10,"d7_limit_usd":50,"d30_limit_usd":100}}`)
	response := []byte(`{"code":0,"data":{"id":"ws_123","label":"Acme"}}`)
	targetType, targetID, targetName, attributes := responseAuditDetails("/api/v1/workspace/update", request, response)
	if targetType != "workspace" || targetID != "ws_123" || targetName != "Acme" {
		t.Fatalf("target = (%q, %q, %q)", targetType, targetID, targetName)
	}
	if _, ok := attributes["api_key_default_limits"].(map[string]any); !ok {
		t.Fatalf("api_key_default_limits = %#v", attributes["api_key_default_limits"])
	}
}

func TestResponseAuditDetailsCapturesRoutingPolicySummary(t *testing.T) {
	request := []byte(`{"workspace_id":"ws_123","name":"Primary","status":"active","allowed_models":["gpt-5.5"],"fallback_mode":"ordered"}`)
	response := []byte(`{"code":0,"data":{"id":"rpol_123","name":"Primary","status":"active"}}`)
	targetType, targetID, targetName, attributes := responseAuditDetails("/api/v1/routing/policy/create", request, response)
	if targetType != "routing_policy" || targetID != "rpol_123" || targetName != "Primary" {
		t.Fatalf("target = (%q, %q, %q)", targetType, targetID, targetName)
	}
	if attributes["fallback_mode"] != "ordered" {
		t.Fatalf("attributes = %#v", attributes)
	}
}

func TestResponseAuditDetailsUsesAPIKeyTargetForRoutingUnbind(t *testing.T) {
	targetType, targetID, _, attributes := responseAuditDetails(
		"/api/v1/routing/policy/unbind",
		[]byte(`{"workspace_id":"ws_123","api_key_id":"key_123"}`),
		[]byte(`{"code":0,"data":{"ok":true}}`),
	)
	if targetType != "api_key" || targetID != "key_123" || attributes["api_key_id"] != "key_123" {
		t.Fatalf("target = (%q, %q), attributes = %#v", targetType, targetID, attributes)
	}
}

func TestRemoteIPTrustsLoopbackProxyOnly(t *testing.T) {
	trusted := parseTrustedProxyCIDRs("127.0.0.1/32,::1/128")
	proxied := httptest.NewRequest(http.MethodPost, "/api/v1/member/invite", nil)
	proxied.RemoteAddr = "127.0.0.1:43210"
	proxied.Header.Set("X-Real-IP", "203.0.113.8")
	if got := remoteIP(proxied, trusted); got != "203.0.113.8" {
		t.Fatalf("proxied IP = %q", got)
	}

	direct := httptest.NewRequest(http.MethodPost, "/api/v1/member/invite", nil)
	direct.RemoteAddr = "198.51.100.9:43210"
	direct.Header.Set("X-Real-IP", "203.0.113.8")
	if got := remoteIP(direct, trusted); got != "198.51.100.9" {
		t.Fatalf("direct IP = %q", got)
	}
}
