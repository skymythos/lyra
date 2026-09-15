package middleware

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
)

func TestCORSFilterAllowsOnlyConfiguredOrigins(t *testing.T) {
	h := CORSFilter("https://console.example.com")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	allowed := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/login", nil)
	allowed.Header.Set("Origin", "https://console.example.com")
	allowedRes := httptest.NewRecorder()
	h.ServeHTTP(allowedRes, allowed)
	if allowedRes.Code != http.StatusNoContent || allowedRes.Header().Get("Access-Control-Allow-Origin") != "https://console.example.com" {
		t.Fatalf("configured origin not allowed: code=%d origin=%q", allowedRes.Code, allowedRes.Header().Get("Access-Control-Allow-Origin"))
	}
	if got := allowedRes.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Fatalf("credentialed CORS = %q, want true", got)
	}
	if got := allowedRes.Header().Get("Access-Control-Allow-Headers"); !strings.Contains(got, "If-None-Match") {
		t.Fatalf("conditional cache revalidation header is not allowed: %q", got)
	}
	if got := allowedRes.Header().Get("Access-Control-Allow-Headers"); !strings.Contains(got, "X-Device-ID") {
		t.Fatalf("device identity header is not allowed: %q", got)
	}
	if got := allowedRes.Header().Get("Access-Control-Allow-Headers"); !strings.Contains(got, "X-Auth-Transport") {
		t.Fatalf("browser auth transport header is not allowed: %q", got)
	}

	denied := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/login", nil)
	denied.Header.Set("Origin", "https://evil.example")
	deniedRes := httptest.NewRecorder()
	h.ServeHTTP(deniedRes, denied)
	if deniedRes.Code != http.StatusForbidden {
		t.Fatalf("unexpected origin code = %d, want %d", deniedRes.Code, http.StatusForbidden)
	}

	deniedPost := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", strings.NewReader(`{}`))
	deniedPost.Header.Set("Origin", "https://evil.example")
	deniedPostRes := httptest.NewRecorder()
	h.ServeHTTP(deniedPostRes, deniedPost)
	if deniedPostRes.Code != http.StatusForbidden {
		t.Fatalf("unexpected cross-site POST code = %d, want %d", deniedPostRes.Code, http.StatusForbidden)
	}

	apiClient := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", strings.NewReader(`{}`))
	apiClientRes := httptest.NewRecorder()
	h.ServeHTTP(apiClientRes, apiClient)
	if apiClientRes.Code != http.StatusOK {
		t.Fatalf("API client without Origin code = %d, want %d", apiClientRes.Code, http.StatusOK)
	}
}

func TestCORSFilterAllowsLoopbackHostAliases(t *testing.T) {
	h := CORSFilter("http://localhost:5173")(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{}`))
	req.Header.Set("Origin", "http://127.0.0.1:5173")
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if res.Code != http.StatusOK || res.Header().Get("Access-Control-Allow-Origin") != "http://127.0.0.1:5173" {
		t.Fatalf("loopback alias rejected: code=%d origin=%q body=%q", res.Code, res.Header().Get("Access-Control-Allow-Origin"), res.Body.String())
	}

	v6 := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/login", nil)
	v6.Header.Set("Origin", "http://[::1]:5173")
	v6Res := httptest.NewRecorder()
	h.ServeHTTP(v6Res, v6)
	if v6Res.Code != http.StatusNoContent {
		t.Fatalf("IPv6 loopback alias rejected: code=%d body=%q", v6Res.Code, v6Res.Body.String())
	}

	otherPort := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{}`))
	otherPort.Header.Set("Origin", "http://127.0.0.1:3000")
	otherPortRes := httptest.NewRecorder()
	h.ServeHTTP(otherPortRes, otherPort)
	if otherPortRes.Code != http.StatusForbidden {
		t.Fatalf("different loopback port code = %d, want %d", otherPortRes.Code, http.StatusForbidden)
	}
}

func TestCORSFilterFuncReadsLiveAllowlistOnEveryRequest(t *testing.T) {
	l := live.New(&live.Snapshot{WebSecurity: conf.WebSecurity{
		AllowedOrigins: []string{"https://old.example"},
	}})
	h := CORSFilterFunc(func() []string {
		return l.Snapshot().WebSecurity.AllowedOrigins
	})(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	preflight := func(origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodOptions, "/api/v1/auth/register/send_code", nil)
		req.Header.Set("Origin", origin)
		res := httptest.NewRecorder()
		h.ServeHTTP(res, req)
		return res
	}

	if got := preflight("https://new.example").Code; got != http.StatusForbidden {
		t.Fatalf("new origin before swap = %d, want %d", got, http.StatusForbidden)
	}
	l.Swap(&live.Snapshot{WebSecurity: conf.WebSecurity{
		AllowedOrigins: []string{"https://new.example"},
	}})
	res := preflight("https://new.example")
	if res.Code != http.StatusNoContent {
		t.Fatalf("new origin after swap = %d, want %d", res.Code, http.StatusNoContent)
	}
	if got := res.Header().Get("Access-Control-Allow-Origin"); got != "https://new.example" {
		t.Fatalf("Access-Control-Allow-Origin = %q", got)
	}
	if got := preflight("https://old.example").Code; got != http.StatusForbidden {
		t.Fatalf("old origin after swap = %d, want %d", got, http.StatusForbidden)
	}
}

func TestHTTPSecurityFilterLimitsBodyAndSetsHeaders(t *testing.T) {
	h := HTTPSecurityFilter(4)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("12345"))
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	if res.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("code = %d, want %d", res.Code, http.StatusRequestEntityTooLarge)
	}
	if got := res.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("X-Content-Type-Options = %q", got)
	}
}

func TestHTTPSecurityFilterWithPathLimitsKeepsDefaultAndAllowsExactChatPath(t *testing.T) {
	handler := HTTPSecurityFilterWithPathLimits(4, map[string]int64{"/api/v1/chat/message/send": 8})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	for _, tt := range []struct {
		path string
		want int
	}{{"/api/v1/account/update", http.StatusRequestEntityTooLarge}, {"/api/v1/chat/message/send", http.StatusOK}} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader("12345678")))
		if recorder.Code != tt.want {
			t.Fatalf("%s status = %d, want %d", tt.path, recorder.Code, tt.want)
		}
	}
}
