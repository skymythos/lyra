package conf

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/outboundurl"
	"go.uber.org/zap/zapcore"
)

func (b *Bootstrap) validateFields(dir string) error {
	local := false
	switch b.Environment {
	case "", "pro", "prod", "production", "pre", "staging", "tst":
	case "local", "dev", "development", "test":
		local = true
	default:
		return errors.New("environment: unknown deployment environment")
	}
	if err := b.validateIntegration(local); err != nil {
		return err
	}

	for _, listener := range []struct {
		path string
		conf *HTTP
	}{
		{"server.public_http", b.Server.PublicHTTP},
		{"server.internal_http", b.Server.InternalHTTP},
	} {
		c := listener.conf
		switch c.Network {
		case "", "tcp", "tcp4", "tcp6":
		default:
			return fmt.Errorf("%s.network: expected tcp, tcp4, or tcp6", listener.path)
		}
		if err := validateHostPort(c.Addr, true); err != nil {
			return fmt.Errorf("%s.addr: %w", listener.path, err)
		}
		for _, rawCIDR := range strings.Split(c.TrustedProxyCIDRs, ",") {
			if cidr := strings.TrimSpace(rawCIDR); cidr != "" {
				if _, _, err := net.ParseCIDR(cidr); err != nil {
					return fmt.Errorf("%s.trusted_proxy_cidrs: invalid CIDR", listener.path)
				}
			}
		}
	}
	if b.Server.PublicHTTP.Addr == b.Server.InternalHTTP.Addr {
		return errors.New("server.internal_http.addr: must differ from the public listener")
	}
	if b.Server.InternalHTTP.CORSAllowedOrigins != "" {
		return errors.New("server.internal_http.cors_allowed_origins: only the public listener supports CORS")
	}
	origins, err := parseOrigins(b.Server.PublicHTTP.CORSAllowedOrigins)
	if err != nil {
		return fmt.Errorf("server.public_http.cors_allowed_origins: %w", err)
	}
	b.Server.PublicHTTP.CORSAllowedOrigins = strings.Join(origins, ",")

	if err := validateHostPort(b.Data.Redis.Addr, false); err != nil {
		return fmt.Errorf("data.redis.addr: %w", err)
	}
	if b.Data.Redis.DB < 0 {
		return errors.New("data.redis.db: must be nonnegative")
	}
	if b.Data.LyraContentCaptureTTLSeconds < 0 || b.Data.LyraContentCaptureTTLSeconds > 86400 {
		return errors.New("data.lyra_content_capture_ttl_seconds: expected 0 to 86400 seconds")
	}

	gateway := b.Data.GatewayInternal
	for _, duration := range []struct {
		path, value string
		allowZero   bool
	}{
		{"server.public_http.timeout", b.Server.PublicHTTP.Timeout, true},
		{"server.internal_http.timeout", b.Server.InternalHTTP.Timeout, true},
		{"data.gateway_internal.response_header_timeout", gateway.ResponseHeaderTimeout, false},
		{"data.gateway_internal.stream_first_event_timeout", gateway.StreamFirstEventTimeout, false},
		{"data.gateway_internal.stream_idle_timeout", gateway.StreamIdleTimeout, false},
		{"data.gateway_internal.max_stream_duration", gateway.MaxStreamDuration, false},
	} {
		if d, err := time.ParseDuration(duration.value); err != nil || d < 0 || (d == 0 && !duration.allowZero) {
			return fmt.Errorf("%s: invalid duration", duration.path)
		}
	}

	for _, endpoint := range []struct {
		path, value      string
		optional, origin bool
	}{
		{"data.gateway_internal.base_url", gateway.BaseURL, false, true},
		{"data.prometheus.base_url", b.Data.Prometheus.BaseURL, true, false},
		{"observability.otlp.traces_endpoint", b.Observability.OTLP.TracesEndpoint, true, false},
		{"console.site_url", b.Console.SiteURL, true, false},
		{"console.dev_proxy_url", b.Console.DevProxyURL, true, true},
	} {
		if endpoint.optional && endpoint.value == "" {
			continue
		}
		u, err := parseHTTPURL(endpoint.value)
		if err != nil || (endpoint.origin && u.Path != "" && u.Path != "/") {
			return fmt.Errorf("%s: invalid HTTP(S) URL", endpoint.path)
		}
		if endpoint.path == "console.dev_proxy_url" && (!local || !isLoopback(u.Hostname())) {
			return errors.New("console.dev_proxy_url: requires a local environment and a loopback host")
		}
	}
	gateway.BaseURL = strings.TrimSuffix(gateway.BaseURL, "/")
	b.Console.SiteURL = strings.TrimRight(b.Console.SiteURL, "/")
	if b.Console.TurnstileSiteKey != "" && (len(b.Console.TurnstileSiteKey) > 1024 || !validWidgetKey(b.Console.TurnstileSiteKey)) {
		return errors.New("console.turnstile_site_key: invalid public site key")
	}

	for _, upstream := range []struct {
		path, address, keyFile string
		check                  func(string) (*url.URL, error)
	}{
		{"data.llm_gateway", b.Data.LLMGateway.BaseURL, b.Data.LLMGateway.APIKeyFile, outboundurl.ValidateGatewayBaseURLSyntax},
		{"data.model_catalog", b.Data.ModelCatalog.BaseURL, b.Data.ModelCatalog.APIKeyFile, outboundurl.ValidateModelCatalogBaseURLSyntax},
	} {
		if upstream.address == "" && upstream.keyFile == "" {
			continue
		}
		if _, err := parseHTTPURL(upstream.address); err != nil {
			return fmt.Errorf("%s.base_url: invalid upstream URL", upstream.path)
		}
		if _, err := upstream.check(upstream.address); err != nil {
			return fmt.Errorf("%s.base_url: invalid upstream URL", upstream.path)
		}
		if upstream.keyFile == "" {
			return fmt.Errorf("%s.api_key_file: required with base_url", upstream.path)
		}
	}

	for _, entry := range []struct {
		path      string
		n, max    int
		allowZero bool
	}{
		{"auth.jwt_expire_minutes", b.Auth.JWTExpireMinutes, int((1<<63 - 1) / time.Minute), false},
		{"auth.refresh_expire_days", b.Auth.RefreshExpireDays, int((1<<63 - 1) / (24 * time.Hour)), false},
		{"data.prometheus.timeout_ms", b.Data.Prometheus.TimeoutMS, int((1<<63 - 1) / time.Millisecond), false},
		{"data.prometheus.trend_timeout_ms", b.Data.Prometheus.TrendTimeoutMS, int((1<<63 - 1) / time.Millisecond), false},
		{"data.model_catalog.timeout_ms", b.Data.ModelCatalog.TimeoutMS, int((1<<63 - 1) / time.Millisecond), true},
	} {
		if entry.n < 0 || (!entry.allowZero && entry.n == 0) || entry.n > entry.max {
			return fmt.Errorf("%s: duration out of range", entry.path)
		}
	}

	if _, err := zapcore.ParseLevel(b.Log.Level); err != nil {
		return errors.New("log.level: unknown log level")
	}
	if b.Log.Dir == "" && !b.Log.Stdout {
		return errors.New("log: stdout or a file directory is required")
	}
	if b.Log.Filename == "" || b.Log.Filename == "." || b.Log.Filename == ".." || filepath.Base(b.Log.Filename) != b.Log.Filename {
		return errors.New("log.filename: expected a file name")
	}
	if b.Log.MaxSizeMB < 1 || int64(b.Log.MaxSizeMB) > (1<<63-1)/(1<<20) || b.Log.MaxBackups < 0 || b.Log.MaxAgeDays < 0 {
		return errors.New("log: invalid rotation limits")
	}
	if b.Log.Dir != "" && !filepath.IsAbs(b.Log.Dir) {
		b.Log.Dir = filepath.Join(dir, b.Log.Dir)
	}
	return nil
}

func (b *Bootstrap) loadSecrets(dir string) error {
	for _, secret := range []struct {
		path, reference string
		output          *string
		required        bool
	}{
		{"auth.jwt_secret_file", b.Auth.JWTSecretFile, &b.Auth.JWTSecret, true},
		{"auth.internal_api_token_file", b.Auth.InternalAPITokenFile, &b.Auth.InternalAPIToken, true},
		{"config_encrypt_key_file", b.ConfigEncryptKeyFile, &b.ConfigEncryptKey, true},
		{"data.database.primary_dsn_file", b.Data.Database.PrimaryDSNFile, &b.Data.Database.PrimaryDSN, true},
		{"data.database.analytics_dsn_file", b.Data.Database.AnalyticsDSNFile, &b.Data.Database.AnalyticsDSN, false},
		{"data.redis.password_file", b.Data.Redis.PasswordFile, &b.Data.Redis.Password, false},
		{"data.gateway_internal.callback_token_file", b.Data.GatewayInternal.CallbackTokenFile, &b.Data.GatewayInternal.CallbackToken, true},
		{"data.llm_gateway.api_key_file", b.Data.LLMGateway.APIKeyFile, &b.Data.LLMGateway.APIKey, false},
		{"data.model_catalog.api_key_file", b.Data.ModelCatalog.APIKeyFile, &b.Data.ModelCatalog.APIKey, false},
		{"integration.token_file", b.Integration.TokenFile, &b.Integration.Token, false},
		{"oidc.client_secret_file", b.OIDC.ClientSecretFile, &b.Integration.ClientSecret, false},
	} {
		if !secret.required && secret.reference == "" {
			continue
		}
		if secret.reference == "" {
			return fmt.Errorf("%s: required", secret.path)
		}
		value, err := readSecret(dir, secret.reference)
		if err != nil {
			return fmt.Errorf("%s: %w", secret.path, err)
		}
		*secret.output = value
	}
	if _, err := hex.DecodeString(b.ConfigEncryptKey); len(b.ConfigEncryptKey) != 64 || err != nil {
		return errors.New("config_encrypt_key_file: expected a 64-character hexadecimal key")
	}
	if b.Auth.JWTSecret == "your-jwt-secret-key-change-in-production" {
		return errors.New("auth.jwt_secret_file: built-in placeholder is unsupported")
	}
	if b.Integration.Token != "" && len(b.Integration.Token) < 32 {
		return errors.New("integration.token_file: credential must be at least 32 bytes")
	}
	if b.Integration.ClientSecret != "" && len(b.Integration.ClientSecret) < 32 {
		return errors.New("oidc.client_secret_file: credential must be at least 32 bytes")
	}
	db := b.Data.Database
	primary, err := postgresDSN(db.PrimaryDSN)
	if err != nil {
		return fmt.Errorf("data.database.primary_dsn_file: %w", err)
	}
	db.PrimaryDSN = primary
	if db.AnalyticsDSN != "" {
		analytics, err := postgresDSN(db.AnalyticsDSN)
		if err != nil {
			return fmt.Errorf("data.database.analytics_dsn_file: %w", err)
		}
		db.AnalyticsDSN = analytics
	}
	return nil
}

func readSecret(dir, path string) (string, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("cannot read a regular secret file")
	}
	if info.Mode().Perm()&0o027 != 0 {
		return "", errors.New("secret file must not be world-accessible or group-writable")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", errors.New("cannot read secret file")
	}
	defer file.Close()
	const maxSecretSize = 1 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxSecretSize+1))
	value := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if err != nil || len(data) > maxSecretSize || !utf8.Valid(data) || strings.ContainsAny(value, "\r\n\x00") || strings.TrimSpace(value) == "" {
		return "", errors.New("secret file must contain one nonempty UTF-8 line")
	}
	return value, nil
}

func validateHostPort(addr string, allowEmptyHost bool) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || (!allowEmptyHost && host == "") || (host != "" && !validHost(host)) || !validPort(port) {
		return errors.New("expected a hostname or IP address and a port in 1–65535")
	}
	return nil
}

func validPort(value string) bool {
	port, err := strconv.ParseUint(value, 10, 16)
	return err == nil && port > 0
}

func validHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	host = strings.TrimSuffix(host, ".")
	if len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func validWidgetKey(key string) bool {
	for _, c := range key {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func isLoopback(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func parseHTTPURL(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !validHost(u.Hostname()) ||
		u.User != nil || u.ForceQuery || u.RawQuery != "" || strings.Contains(value, "#") ||
		strings.HasSuffix(u.Host, ":") || (u.Port() != "" && !validPort(u.Port())) {
		return nil, errors.New("expected an absolute HTTP(S) URL without credentials, query, or fragment")
	}
	return u, nil
}

func parseOrigins(value string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return []string{}, nil
	}
	items := strings.Split(value, ",")
	if len(items) > 100 {
		return nil, errors.New("at most 100 origins are allowed")
	}
	origins := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, origin := range items {
		u, err := parseHTTPURL(strings.TrimSpace(origin))
		if err != nil || u.Path != "" {
			return nil, errors.New("expected exact HTTP(S) origins")
		}
		host := strings.ToLower(u.Hostname())
		if addr, err := netip.ParseAddr(host); err == nil {
			if addr.Is4In6() {
				return nil, errors.New("IPv4-mapped IPv6 origins are unsupported")
			}
			host = addr.String()
		} else if strings.Trim(host, "0123456789.") == "" {
			return nil, errors.New("legacy numeric IP origins are unsupported")
		}
		port, _ := strconv.Atoi(u.Port())
		switch {
		case port != 0 && !(u.Scheme == "http" && port == 80 || u.Scheme == "https" && port == 443):
			host = net.JoinHostPort(host, strconv.Itoa(port))
		case strings.Contains(host, ":"):
			host = "[" + host + "]"
		}
		normalized := u.Scheme + "://" + host
		if seen[normalized] {
			return nil, errors.New("duplicate allowed origin")
		}
		seen[normalized] = true
		origins = append(origins, normalized)
	}
	return origins, nil
}
