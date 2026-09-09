package middleware

import (
	"net/http"
)

const DefaultMaxRequestBodyBytes int64 = 1 << 20 // 1 MiB

const ChatMaxRequestBodyBytes int64 = 20 << 20 // Base64 envelope for 12 MiB decoded attachments.

// HTTPSecurityFilter applies transport-independent response hardening and a
// hard request-body ceiling before any JSON decoder or webhook handler runs.
func HTTPSecurityFilter(maxBodyBytes int64) func(http.Handler) http.Handler {
	return HTTPSecurityFilterWithPathLimits(maxBodyBytes, nil)
}

// HTTPSecurityFilterWithPathLimits keeps the default ceiling for every route
// except exact paths with an explicitly reviewed larger envelope.
func HTTPSecurityFilterWithPathLimits(maxBodyBytes int64, pathLimits map[string]int64) func(http.Handler) http.Handler {
	if maxBodyBytes <= 0 {
		maxBodyBytes = DefaultMaxRequestBodyBytes
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
			w.Header().Set("Cache-Control", "no-store")
			if r.Body != nil {
				limit := maxBodyBytes
				if pathLimit := pathLimits[r.URL.Path]; pathLimit > 0 {
					limit = pathLimit
				}
				r.Body = http.MaxBytesReader(w, r.Body, limit)
			}
			next.ServeHTTP(w, r)
		})
	}
}
