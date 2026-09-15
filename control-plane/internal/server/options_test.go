package server

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	mw "github.com/apigo-labs/gateway-control-plane/internal/middleware"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

func TestSPAFallbackRespectsAPIBoundariesAndNavigation(t *testing.T) {
	server := &HTTPServers{Public: transporthttp.NewServer()}
	WithSPA(fstest.MapFS{
		"index.html":             {Data: []byte("<main>console</main>")},
		"assets/app-deadbeef.js": {Data: []byte("console.log('ok')")},
	})(server)

	tests := []struct {
		name, method, target, accept string
		status                       int
		body                         string
	}{
		{"navigation", http.MethodGet, "/workspace/providers", "text/html", http.StatusOK, "<main>console</main>"},
		{"unknown api", http.MethodGet, "/api/v1/missing", "text/html", http.StatusNotFound, ""},
		{"unknown gateway api", http.MethodGet, "/v1/missing", "text/html", http.StatusNotFound, ""},
		{"missing asset", http.MethodGet, "/assets/missing.js", "text/html", http.StatusNotFound, ""},
		{"non html navigation", http.MethodGet, "/workspace/providers", "application/json", http.StatusNotFound, ""},
		{"head navigation", http.MethodHead, "/workspace/providers", "text/html", http.StatusOK, ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(test.method, test.target, nil)
			request.Header.Set("Accept", test.accept)
			server.Public.ServeHTTP(recorder, request)
			if recorder.Code != test.status || (test.body != "" && recorder.Body.String() != test.body) || (test.method == http.MethodHead && recorder.Body.Len() != 0) {
				t.Fatalf("response = %d %q, want %d %q", recorder.Code, recorder.Body.String(), test.status, test.body)
			}
		})
	}
}

func TestSPACSPOverridesOnlyHTMLResponses(t *testing.T) {
	public := transporthttp.NewServer(transporthttp.Filter(mw.HTTPSecurityFilter(mw.DefaultMaxRequestBodyBytes)))
	public.Route("/api/v1").GET("/ping", func(ctx transporthttp.Context) error {
		return ctx.Result(http.StatusOK, map[string]string{"status": "ok"})
	})
	servers := &HTTPServers{Public: public}
	WithSPA(fstest.MapFS{"index.html": {Data: []byte("<main>console</main>")}})(servers)

	page := httptest.NewRecorder()
	pageRequest := httptest.NewRequest(http.MethodGet, "/workspace/providers", nil)
	pageRequest.Header.Set("Accept", "text/html")
	public.ServeHTTP(page, pageRequest)
	if got := page.Header().Get("Content-Security-Policy"); !strings.Contains(got, "default-src 'self'") || !strings.Contains(got, "frame-ancestors 'none'") {
		t.Fatalf("SPA CSP = %q", got)
	}

	api := httptest.NewRecorder()
	public.ServeHTTP(api, httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil))
	if got := api.Header().Get("Content-Security-Policy"); got != "default-src 'none'; frame-ancestors 'none'" {
		t.Fatalf("API CSP = %q", got)
	}
}

func TestSPAAssetsAllowSameOriginCrossoriginRequests(t *testing.T) {
	public := transporthttp.NewServer(transporthttp.Filter(
		mw.HTTPSecurityFilter(mw.DefaultMaxRequestBodyBytes),
		mw.CORSFilter(""),
	))
	servers := &HTTPServers{Public: public}
	WithSPA(fstest.MapFS{
		"assets/app-deadbeef.js":  {Data: []byte("export default true")},
		"assets/app-deadbeef.css": {Data: []byte("body{}")},
	})(servers)

	for _, asset := range []struct{ path, contentType string }{
		{"/assets/app-deadbeef.js", "text/javascript; charset=utf-8"},
		{"/assets/app-deadbeef.css", "text/css; charset=utf-8"},
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:56196"+asset.path, nil)
		request.Header.Set("Origin", "http://127.0.0.1:56196")
		public.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK || recorder.Header().Get("Content-Type") != asset.contentType {
			t.Fatalf("%s response = %d content-type %q", asset.path, recorder.Code, recorder.Header().Get("Content-Type"))
		}
	}

	blocked := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:56196/assets/app-deadbeef.js", nil)
	request.Header.Set("Origin", "https://attacker.example")
	public.ServeHTTP(blocked, request)
	if blocked.Code != http.StatusForbidden {
		t.Fatalf("cross-origin asset status = %d, want 403", blocked.Code)
	}
}

func TestSPAAllowsOnlyBuiltFrameworkInlineScripts(t *testing.T) {
	script := "window.__reactRouterContext = {};"
	digest := sha256.Sum256([]byte(script))
	expected := "'sha256-" + base64.StdEncoding.EncodeToString(digest[:]) + "'"
	public := transporthttp.NewServer()
	WithSPA(fstest.MapFS{"index.html": {Data: []byte("<html><body><script>" + script + "</script><script src='/assets/app.js'></script></body></html>")}})(&HTTPServers{Public: public})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/workspace/overview", nil)
	request.Header.Set("Accept", "text/html")
	public.ServeHTTP(recorder, request)
	csp := recorder.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, expected) {
		t.Fatalf("built hydration script hash missing: %s", csp)
	}
	for _, directive := range strings.Split(csp, ";") {
		if strings.HasPrefix(strings.TrimSpace(directive), "script-src ") && strings.Contains(directive, "unsafe-inline") {
			t.Fatal("unrestricted inline scripts allowed")
		}
	}
}

func TestConsoleDevProxyForwardsBrowserTrafficButKeepsAPISurfacesLocal(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("vite-dev:" + r.URL.Path))
	}))
	defer upstream.Close()

	public := transporthttp.NewServer()
	public.Route("/api/v1").GET("/ping", func(ctx transporthttp.Context) error {
		return ctx.Result(http.StatusOK, map[string]string{"status": "ok"})
	})
	servers := &HTTPServers{Public: public}
	WithConsoleDevProxy(upstream.URL)(servers)

	// Unmatched browser navigation is proxied to the Vite dev server.
	page := httptest.NewRecorder()
	pageRequest := httptest.NewRequest(http.MethodGet, "/workspace/supply", nil)
	public.ServeHTTP(page, pageRequest)
	if page.Code != http.StatusOK || page.Body.String() != "vite-dev:/workspace/supply" {
		t.Fatalf("proxied page = %d %q", page.Code, page.Body.String())
	}
	if got := page.Header().Get("Content-Security-Policy"); !strings.Contains(got, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("proxied CSP = %q", got)
	}

	// Registered API routes still resolve locally instead of looping back.
	api := httptest.NewRecorder()
	public.ServeHTTP(api, httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil))
	if api.Code != http.StatusOK || !strings.Contains(api.Body.String(), "ok") {
		t.Fatalf("api response = %d %q", api.Code, api.Body.String())
	}

	// Unmatched API paths must not leak to the dev server.
	missing := httptest.NewRecorder()
	public.ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/api/v1/nope", nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("unmatched api status = %d, want 404", missing.Code)
	}

	// Non-browser methods are rejected before they reach the proxy.
	post := httptest.NewRecorder()
	public.ServeHTTP(post, httptest.NewRequest(http.MethodPost, "/workspace/supply", nil))
	if post.Code != http.StatusNotFound {
		t.Fatalf("post status = %d, want 404", post.Code)
	}
}
