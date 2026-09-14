package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIsAuditMutationOnlyIncludesConsoleManagementActions(t *testing.T) {
	auditedRoutes := []string{
		"/api/v1/account/update",
		"/api/v1/account/locale/update",
		"/api/v1/platform/settings",
		"/api/v1/member/create",
		"/api/v1/member/update",
		"/api/v1/member/remove",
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

func TestMemberCreateAuditNeverRetainsPassword(t *testing.T) {
	request := []byte(`{"name":"Employee","email":"employee@example.test","password":"initial-pass-1","locale":"en-US"}`)
	response := []byte(`{"code":0,"data":{"member":{"user_id":"usr_abc","name":"Employee","email":"employee@example.test"}}}`)
	targetType, targetID, targetName, attributes := responseAuditDetails("/api/v1/member/create", request, response)
	if targetType != "member" || targetID != "usr_abc" || targetName != "employee@example.test" {
		t.Fatalf("audit target type=%q id=%q name=%q", targetType, targetID, targetName)
	}
	if attributes != nil {
		if _, present := attributes["password"]; present {
			t.Fatal("member creation audit retained the password")
		}
	}
}

func TestResponseAuditDetailsIncludesUpdatedMember(t *testing.T) {
	body := []byte(`{"code":0,"data":{"user_id":"usr_abc","name":"Alice","email":"alice@example.com","role":"member","access_status":"active","account_status":"active"}}`)
	targetType, targetID, targetName, attributes := responseAuditDetails("/api/v1/member/update", []byte(`{"user_id":"usr_abc","role":"member"}`), body)
	if targetType != "member" || targetID != "usr_abc" || targetName != "Alice" {
		t.Fatalf("target = (%q, %q, %q)", targetType, targetID, targetName)
	}
	if attributes["role"] != "member" || attributes["access_status"] != "active" {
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
	request := []byte(`{"name":"Production","user_id":"usr_owner","use":"gateway"}`)
	response := []byte(`{"code":0,"data":{"key":{"id":"key_123","name":"Production","user_id":"usr_owner","owner_name":"Alice","use":"gateway","request_prefix":"sk-apg-abc"},"full_secret":"sk-apg-must-not-leak"}}`)
	targetType, targetID, targetName, attributes := responseAuditDetails("/api/v1/apikey/create", request, response)
	if targetType != "api_key" || targetID != "key_123" || targetName != "Production" {
		t.Fatalf("target = (%q, %q, %q)", targetType, targetID, targetName)
	}
	for key, want := range map[string]any{
		"key_name":   "Production",
		"user_id":    "usr_owner",
		"owner_name": "Alice",
		"use":        "gateway",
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
	request := []byte(`{"name":"Alice","account_contact":"private@example.com"}`)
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

func TestResponseAuditDetailsCapturesPlatformDefaultKeyLimits(t *testing.T) {
	request := []byte(`{"api_key_default_limits":{"day_limit_usd":10,"d7_limit_usd":50,"d30_limit_usd":100}}`)
	response := []byte(`{"code":0,"data":{"id":"ws_123","label":"Acme"}}`)
	targetType, targetID, targetName, attributes := responseAuditDetails("/api/v1/platform/settings", request, response)
	if targetType != "platform_settings" || targetID != "platform" || targetName != "Acme" {
		t.Fatalf("target = (%q, %q, %q)", targetType, targetID, targetName)
	}
	if _, ok := attributes["api_key_default_limits"].(map[string]any); !ok {
		t.Fatalf("api_key_default_limits = %#v", attributes["api_key_default_limits"])
	}
}

func TestResponseAuditDetailsCapturesRoutingPolicySummary(t *testing.T) {
	request := []byte(`{"name":"Primary","status":"active","allowed_models":["gpt-5.5"],"fallback_mode":"ordered"}`)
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
		[]byte(`{"api_key_id":"key_123"}`),
		[]byte(`{"code":0,"data":{"ok":true}}`),
	)
	if targetType != "api_key" || targetID != "key_123" || attributes["api_key_id"] != "key_123" {
		t.Fatalf("target = (%q, %q), attributes = %#v", targetType, targetID, attributes)
	}
}

func TestResponseAuditDetailsUsesProjectTargetForProjectCreate(t *testing.T) {
	request := []byte(`{"name":"Apollo","description":"demo"}`)
	response := []byte(`{"code":0,"data":{"project":{"id":"p_123","name":"Apollo"},"key":{"id":"key_123","name":"default"},"full_secret":"sk-secret"}}`)
	targetType, targetID, targetName, _ := responseAuditDetails("/api/v1/project/create", request, response)
	if targetType != "project" || targetID != "p_123" || targetName != "Apollo" {
		t.Fatalf("target = (%q, %q, %q)", targetType, targetID, targetName)
	}
}

func TestRemoteIPTrustsLoopbackProxyOnly(t *testing.T) {
	trusted := parseTrustedProxyCIDRs("127.0.0.1/32,::1/128")
	proxied := httptest.NewRequest(http.MethodPost, "/api/v1/member/create", nil)
	proxied.RemoteAddr = "127.0.0.1:43210"
	proxied.Header.Set("X-Real-IP", "203.0.113.8")
	if got := remoteIP(proxied, trusted); got != "203.0.113.8" {
		t.Fatalf("proxied IP = %q", got)
	}

	direct := httptest.NewRequest(http.MethodPost, "/api/v1/member/create", nil)
	direct.RemoteAddr = "198.51.100.9:43210"
	direct.Header.Set("X-Real-IP", "203.0.113.8")
	if got := remoteIP(direct, trusted); got != "198.51.100.9" {
		t.Fatalf("direct IP = %q", got)
	}
}
