package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

type AuditMutationRecorder interface {
	RecordHTTPMutation(ctx context.Context, actorUserID int64, action, outcome string, businessCode int, traceID, sourceIP, userAgent, targetType, targetID, targetName string, attributes map[string]any)
}

// AuditMutationFilter records authenticated Console management calls. It reads
// bounded request/response bodies only to extract a small safe field allowlist;
// bodies are never retained as audit attributes.
func AuditMutationFilter(recorder AuditMutationRecorder) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if recorder == nil || !isAuditMutation(r.Method, r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			action := auditAction(r.URL.Path)
			if action == "" || action == "audit.policy.update" {
				next.ServeHTTP(w, r)
				return
			}
			requestBody := auditRequestBody(r)
			capture := &auditResponseWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(capture, r)
			if capture.Header().Get("Idempotent-Replay") == "true" {
				return
			}

			actorUserID, err := idcodec.Decode(idcodec.PrefixUser, UserIDFromContext(r.Context()))
			if err != nil {
				return
			}
			businessCode := responseBusinessCode(capture.body.Bytes())
			targetType, targetID, targetName, attributes := responseAuditDetails(r.URL.Path, requestBody, capture.body.Bytes())
			if r.URL.Path == "/api/v1/member/update" {
				if attributes == nil {
					attributes = map[string]any{}
				}
				if value := capture.Header().Get("X-Audit-Before-Role"); value != "" {
					attributes["before_role"] = value
				}
				if value, ok := attributes["role"]; ok {
					attributes["after_role"] = value
				}
				if value := capture.Header().Get("X-Audit-Before-Access-Status"); value != "" {
					attributes["before_access_status"] = value
				}
				if value, ok := attributes["access_status"]; ok {
					attributes["after_access_status"] = value
				}
			}
			outcome := "succeeded"
			if capture.status == http.StatusForbidden || capture.status == http.StatusUnauthorized {
				outcome = "denied"
			} else if capture.status >= http.StatusBadRequest || businessCode != 0 {
				outcome = "failed"
			}
			recorder.RecordHTTPMutation(
				r.Context(), actorUserID, action, outcome, businessCode,
				TraceIDFromContext(r.Context()), ClientIPFromContext(r.Context()), r.UserAgent(),
				targetType, targetID, targetName, attributes,
			)
		})
	}
}

func responseAuditDetails(path string, requestBody, responseBody []byte) (string, string, string, map[string]any) {
	request := map[string]any{}
	_ = json.Unmarshal(requestBody, &request)
	var envelope struct {
		Data map[string]any `json:"data"`
	}
	_ = json.Unmarshal(responseBody, &envelope)
	targetType := auditTargetType(path)
	targetID := ""
	switch targetType {
	case "member":
		targetID = firstAuditString(request, "user_id")
	case "api_key":
		targetID = firstAuditString(request, "key_id", "api_key_id")
	case "routing_policy":
		targetID = firstAuditString(request, "policy_id")
	case "project":
		targetID = firstAuditString(request, "project_id")
		if targetID == "" {
			if nested, ok := envelope.Data["project"].(map[string]any); ok {
				targetID = firstAuditString(nested, "id")
			}
		}
	case "platform_settings":
		targetID = "platform"
	}
	if targetID == "" {
		targetID = firstAuditString(envelope.Data, "id", "key_id", "user_id")
	}
	for _, key := range []string{"member", "key", "policy"} {
		if targetID != "" {
			break
		}
		if nested, ok := envelope.Data[key].(map[string]any); ok {
			if key == "member" {
				targetID = firstAuditString(nested, "user_id", "id")
			} else {
				targetID = firstAuditString(nested, "id", "user_id")
			}
		}
	}
	if targetType == "user" {
		targetID = firstAuditString(envelope.Data, "id")
	}
	targetName := ""
	if targetType == "member" || targetType == "api_key" || targetType == "routing_policy" || targetType == "platform_settings" || targetType == "user" || targetType == "project" {
		targetName = firstAuditString(envelope.Data, "name", "label", "email")
		if targetName == "" && targetType == "member" {
			targetName = firstAuditString(request, "email")
		}
		if targetName == "" && targetType == "routing_policy" {
			if nested, ok := envelope.Data["policy"].(map[string]any); ok {
				targetName = firstAuditString(nested, "name")
			}
			if targetName == "" {
				targetName = firstAuditString(request, "name")
			}
		}
		if targetName == "" && targetType == "project" {
			if nested, ok := envelope.Data["project"].(map[string]any); ok {
				targetName = firstAuditString(nested, "name")
			}
			if targetName == "" {
				targetName = firstAuditString(request, "name")
			}
		}
		if targetName == "" && targetType == "api_key" {
			if key, ok := envelope.Data["key"].(map[string]any); ok {
				targetName = firstAuditString(key, "name")
			}
			if targetName == "" && path == "/api/v1/apikey/create" {
				targetName = firstAuditString(request, "name")
			}
		}
	}
	attributes := map[string]any{}
	for _, key := range []string{"role", "access_status", "model_slug", "api_protocol", "type", "api_key_id", "api_key_ids", "api_key_scope", "priority", "policy_id", "fallback_mode", "allowed_models", "fallback_chains", "fallback_models", "project_id", "user_id"} {
		if value, ok := request[key]; ok {
			attributes[key] = value
		}
	}
	if path == "/api/v1/member/update" {
		for _, key := range []string{"email", "role", "access_status", "account_status"} {
			if value, ok := envelope.Data[key]; ok {
				attributes[key] = value
			}
		}
	}
	if path == "/api/v1/account/update" {
		attributes["changed_fields"] = presentAuditFields(request, "name", "account_contact", "billing_contact")
	}
	if path == "/api/v1/account/locale/update" {
		attributes["changed_fields"] = []string{"locale"}
		if value, ok := request["locale"]; ok {
			attributes["locale"] = value
		}
	}
	if path == "/api/v1/platform/settings" {
		attributes["changed_fields"] = presentAuditFields(request, "label", "api_key_default_limits", "settings")
		if value, ok := request["api_key_default_limits"]; ok {
			attributes["api_key_default_limits"] = value
		}
	}
	if strings.HasPrefix(path, "/api/v1/apikey/") {
		appendAPIKeyAuditAttributes(attributes, request, envelope.Data)
	}
	if len(attributes) == 0 {
		attributes = nil
	}
	return targetType, targetID, targetName, attributes
}

func appendAPIKeyAuditAttributes(attributes, request, response map[string]any) {
	key := response
	if nested, ok := response["key"].(map[string]any); ok {
		key = nested
	}
	copyStringAuditAttribute(attributes, "key_name", key, request, "name")
	copyStringAuditAttribute(attributes, "user_id", key, request, "user_id")
	copyStringAuditAttribute(attributes, "owner_name", key, nil, "owner_name")
	copyStringAuditAttribute(attributes, "use", key, request, "use")
}

func copyStringAuditAttribute(attributes map[string]any, attribute string, primary, fallback map[string]any, sourceKey string) {
	value := firstAuditString(primary, sourceKey)
	if value == "" && fallback != nil {
		value = firstAuditString(fallback, sourceKey)
	}
	if value != "" {
		attributes[attribute] = value
	}
}

func auditTargetType(path string) string {
	switch {
	case path == "/api/v1/account/update" || path == "/api/v1/account/locale/update":
		return "user"
	case path == "/api/v1/platform/settings":
		return "platform_settings"
	case strings.HasPrefix(path, "/api/v1/member/"):
		return "member"
	case strings.HasPrefix(path, "/api/v1/project/"):
		return "project"
	case strings.HasPrefix(path, "/api/v1/apikey/"):
		return "api_key"
	case path == "/api/v1/routing/policy/unbind":
		return "api_key"
	case strings.HasPrefix(path, "/api/v1/routing/policy/"):
		return "routing_policy"
	default:
		return ""
	}
}

func presentAuditFields(values map[string]any, keys ...string) []string {
	present := make([]string, 0, len(keys))
	for _, key := range keys {
		if _, ok := values[key]; ok {
			present = append(present, key)
		}
	}
	return present
}

func firstAuditString(values map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := values[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func auditAction(path string) string {
	path = strings.Trim(strings.TrimPrefix(path, "/api/v1/"), "/")
	if path == "" || strings.HasPrefix(path, "audit/list") || strings.HasPrefix(path, "audit/policy/get") {
		return ""
	}
	// The settings endpoint reuses the same path for reads and writes; give the
	// mutation an explicit verb so the action name stays unambiguous.
	if path == "platform/settings" {
		return "platform.settings.update"
	}
	return strings.ReplaceAll(path, "/", ".")
}

func isAuditMutation(method, path string) bool {
	if method != http.MethodPost {
		return false
	}
	switch path {
	case "/api/v1/account/update",
		"/api/v1/account/locale/update",
		"/api/v1/platform/settings",
		"/api/v1/member/create",
		"/api/v1/member/update",
		"/api/v1/member/remove",
		"/api/v1/apikey/create",
		"/api/v1/apikey/reassign",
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
		"/api/v1/project/create",
		"/api/v1/project/update",
		"/api/v1/project/set_status",
		"/api/v1/project/member/bind",
		"/api/v1/project/member/unbind",
		"/api/v1/project/apikey/create",
		"/api/v1/audit/policy/update":
		return true
	default:
		return false
	}
}

func auditRequestBody(r *http.Request) []byte {
	const maxAuditRequestBody = 2 << 20
	if r.Body == nil || r.ContentLength == 0 || r.ContentLength > maxAuditRequestBody {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxAuditRequestBody+1))
	if err != nil {
		return nil
	}
	if len(body) > maxAuditRequestBody {
		r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), r.Body))
		return nil
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body
}

func responseBusinessCode(body []byte) int {
	var envelope struct {
		Code int `json:"code"`
	}
	_ = json.Unmarshal(body, &envelope)
	return envelope.Code
}

type trustedProxySet []*net.IPNet

func parseTrustedProxyCIDRs(raw string) trustedProxySet {
	parts := strings.Split(raw, ",")
	trusted := make(trustedProxySet, 0, len(parts))
	for _, part := range parts {
		_, network, err := net.ParseCIDR(strings.TrimSpace(part))
		if err == nil {
			trusted = append(trusted, network)
		}
	}
	return trusted
}

func (s trustedProxySet) contains(ip net.IP) bool {
	for _, network := range s {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func remoteIP(r *http.Request, trusted trustedProxySet) string {
	peer := strings.TrimSpace(r.RemoteAddr)
	host, _, err := net.SplitHostPort(peer)
	if err == nil {
		peer = host
	}
	peerIP := net.ParseIP(peer)
	if peerIP == nil || !trusted.contains(peerIP) {
		return peer
	}

	// The direct peer is trusted. Strip trusted proxy hops from right to left;
	// the first non-trusted valid address is the canonical client. This matches
	// ALB -> Website Nginx -> Platform, including an attacker-supplied XFF prefix.
	forwarded := strings.Split(r.Header.Get("X-Forwarded-For"), ",")
	for i := len(forwarded) - 1; i >= 0; i-- {
		candidate := net.ParseIP(strings.TrimSpace(forwarded[i]))
		if candidate == nil || trusted.contains(candidate) {
			continue
		}
		return candidate.String()
	}
	if realIP := net.ParseIP(strings.TrimSpace(r.Header.Get("X-Real-IP"))); realIP != nil && !trusted.contains(realIP) {
		return realIP.String()
	}
	return peer
}

type auditResponseWriter struct {
	http.ResponseWriter
	status int
	body   limitedBuffer
}

func (w *auditResponseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *auditResponseWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (w *auditResponseWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *auditResponseWriter) Write(data []byte) (int, error) {
	_, _ = w.body.Write(data)
	return w.ResponseWriter.Write(data)
}

type limitedBuffer struct{ bytes.Buffer }

func (b *limitedBuffer) Write(data []byte) (int, error) {
	const max = 8192
	remaining := max - b.Len()
	if remaining > 0 {
		if len(data) > remaining {
			_, _ = b.Buffer.Write(data[:remaining])
		} else {
			_, _ = b.Buffer.Write(data)
		}
	}
	return len(data), nil
}
