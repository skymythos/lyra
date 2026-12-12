package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strings"

	mw "github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"

	"github.com/gin-gonic/gin"
	"golang.org/x/net/html"
)

// HTTPServersOption adds optional domain routes or static assets after the core routes exist.
type HTTPServersOption func(*HTTPServers)

// WithRouteRegistrar registers optional routes on authenticated public and Gateway groups.
func WithRouteRegistrar(register func(public, gateway *gin.RouterGroup)) HTTPServersOption {
	return func(servers *HTTPServers) {
		if register != nil && servers.publicAPI != nil && servers.internalGateway != nil {
			register(servers.publicAPI, servers.internalGateway)
		}
	}
}

// WithLyraVersionRoute exposes immutable version snapshots to the internal
// platform token, independent of the Gateway callback credential.
func WithLyraVersionRoute(svc *service.LyraService, token string) HTTPServersOption {
	return func(servers *HTTPServers) {
		if svc == nil || servers == nil || servers.Internal == nil {
			return
		}
		admin := servers.Internal.Engine.Group("/inner/api/v1/admin", transporthttp.GinMiddleware(mw.InternalAPITokenFilter(token)))
		admin.POST("/lyra_modes/version/get", svc.Version)
	}
}

// WithSPA serves embedded static assets and falls back to index.html for browser navigation.
func WithSPA(files fs.FS) HTTPServersOption {
	return func(servers *HTTPServers) {
		if files == nil || servers == nil || servers.Public == nil {
			return
		}
		servers.Public.Engine.NoRoute(func(c *gin.Context) {
			requestPath := path.Clean("/" + strings.TrimPrefix(c.Request.URL.Path, "/"))
			if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
				c.Status(http.StatusNotFound)
				return
			}
			if requestPath == "/healthz" || requestPath == "/api" || requestPath == "/inner" || requestPath == "/v1" || requestPath == "/v1beta" || strings.HasPrefix(requestPath, "/api/") || strings.HasPrefix(requestPath, "/inner/") || strings.HasPrefix(requestPath, "/v1/") || strings.HasPrefix(requestPath, "/v1beta/") {
				c.Status(http.StatusNotFound)
				return
			}
			name := strings.TrimPrefix(requestPath, "/")
			if name == "" {
				name = "index.html"
			}
			content, err := fs.ReadFile(files, name)
			if err != nil {
				if path.Ext(name) != "" || !strings.Contains(c.GetHeader("Accept"), "text/html") {
					c.Status(http.StatusNotFound)
					return
				}
				name = "index.html"
				content, err = fs.ReadFile(files, name)
				if err != nil {
					c.Status(http.StatusNotFound)
					return
				}
			}
			contentType := mime.TypeByExtension(path.Ext(name))
			if contentType == "" {
				contentType = "application/octet-stream"
			}
			if name == "index.html" {
				c.Header("Cache-Control", "no-cache")
				c.Header("Content-Security-Policy", spaContentSecurityPolicy(content, servers.turnstileEnabled))
			} else {
				c.Header("Cache-Control", "public, max-age=31536000, immutable")
			}
			c.Header("Content-Type", contentType)
			c.Status(http.StatusOK)
			if c.Request.Method != http.MethodHead {
				_, _ = c.Writer.Write(content)
			}
		})
	}
}

// WithConsoleDevProxy forwards unmatched browser traffic to a local Vite dev
// server, giving operators hot module replacement on the platform's single
// public port during frontend development. Registered routes (including every
// /api surface) still take precedence because NoRoute only sees unmatched
// requests. The Vite dev server keeps its own listener on 127.0.0.1 and its
// /api proxy points back at this server, so the browser only ever talks to
// the public port. Applied after WithSPA, this option replaces its fallback.
func WithConsoleDevProxy(target string) HTTPServersOption {
	return func(servers *HTTPServers) {
		if servers == nil || servers.Public == nil || strings.TrimSpace(target) == "" {
			return
		}
		upstream, err := url.Parse(target)
		if err != nil || upstream.Host == "" {
			return
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		proxy := &httputil.ReverseProxy{
			Transport: transport,
			Rewrite: func(pr *httputil.ProxyRequest) {
				pr.SetURL(upstream)
				pr.Out.Host = upstream.Host
			},
		}
		servers.Public.Engine.NoRoute(func(c *gin.Context) {
			// API and internal surfaces are owned by this server; never proxy them.
			requestPath := path.Clean("/" + strings.TrimPrefix(c.Request.URL.Path, "/"))
			if strings.HasPrefix(requestPath, "/api/") || requestPath == "/api" ||
				strings.HasPrefix(requestPath, "/inner/") || requestPath == "/inner" ||
				strings.HasPrefix(requestPath, "/v1/") || requestPath == "/v1" ||
				strings.HasPrefix(requestPath, "/v1beta/") || requestPath == "/v1beta" ||
				requestPath == "/healthz" {
				c.Status(http.StatusNotFound)
				return
			}
			// Browser traffic is GET/HEAD plus the HMR WebSocket upgrade.
			isUpgrade := strings.EqualFold(c.Request.Header.Get("Upgrade"), "websocket")
			if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead && !isUpgrade {
				c.Status(http.StatusNotFound)
				return
			}
			// The platform security filter stamps a deny-all CSP on every
			// response, which would neuter the dev console's hydration and
			// HMR scripts; dev traffic gets its own permissive policy instead.
			c.Header("Content-Security-Policy", "default-src 'self'; script-src 'self' 'unsafe-inline' 'unsafe-eval'; style-src 'self' 'unsafe-inline'; font-src 'self' data:; img-src 'self' data: blob:; connect-src 'self' ws: wss:; frame-ancestors 'none'; base-uri 'self'; object-src 'none'")
			proxy.ServeHTTP(c.Writer, c.Request)
		})
	}
}

// spaContentSecurityPolicy permits the framework scripts shipped in the immutable build.
func spaContentSecurityPolicy(content []byte, turnstileEnabled bool) string {
	scripts := []string{"'self'"}
	tokenizer := html.NewTokenizer(bytes.NewReader(content))
	inline := false
	for {
		kind := tokenizer.Next()
		if kind == html.ErrorToken {
			break
		}
		token := tokenizer.Token()
		if kind == html.StartTagToken && token.Data == "script" {
			inline = true
			for _, attr := range token.Attr {
				if attr.Key == "src" {
					inline = false
				}
			}
		} else if kind == html.TextToken && inline {
			normalized := strings.ReplaceAll(strings.ReplaceAll(token.Data, "\r\n", "\n"), "\r", "\n")
			digest := sha256.Sum256([]byte(normalized))
			scripts = append(scripts, "'sha256-"+base64.StdEncoding.EncodeToString(digest[:])+"'")
		} else if kind == html.EndTagToken && token.Data == "script" {
			inline = false
		}
	}
	challenges := ""
	if turnstileEnabled {
		challenges = " https://challenges.cloudflare.com"
	}
	return "default-src 'self'; script-src " + strings.Join(scripts, " ") + challenges +
		"; style-src 'self' 'unsafe-inline'; font-src 'self' data:; img-src 'self' data: blob:; connect-src 'self'" + challenges +
		"; frame-src 'self'" + challenges + "; worker-src 'self' blob:; frame-ancestors 'none'; base-uri 'self'; object-src 'none'"
}
