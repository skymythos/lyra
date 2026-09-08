package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"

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
				c.Header("Content-Security-Policy", spaContentSecurityPolicy(content))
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

// spaContentSecurityPolicy permits the framework scripts shipped in the immutable build.
func spaContentSecurityPolicy(content []byte) string {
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
	return "default-src 'self'; script-src " + strings.Join(scripts, " ") + " https://js.stripe.com https://*.js.stripe.com https://checkout.stripe.com https://challenges.cloudflare.com; style-src 'self' 'unsafe-inline'; font-src 'self' data:; img-src 'self' data: blob: https://*.stripe.com https://*.link.com; connect-src 'self' https://challenges.cloudflare.com https://api.stripe.com https://checkout.stripe.com https://link.com https://*.link.com; frame-src https://challenges.cloudflare.com https://js.stripe.com https://*.js.stripe.com https://hooks.stripe.com https://checkout.stripe.com https://link.com https://*.link.com; worker-src 'self' blob:; frame-ancestors 'none'; base-uri 'self'; object-src 'none'"
}
