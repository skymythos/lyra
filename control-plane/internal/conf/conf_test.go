package conf

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const minimumConfig = `version: 1
auth:
  jwt_secret_file: jwt
  internal_api_token_file: internal
config_encrypt_key_file: key
data:
  database:
    primary_dsn_file: dsn
  gateway_internal:
    callback_token_file: callback
`

func configFixture(t *testing.T, data string) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"jwt": "synthetic-jwt\n", "internal": "synthetic-internal", "key": strings.Repeat("a", 64),
		"dsn":      "postgres://demo:synthetic@database:5432/lyra?sslmode=disable",
		"callback": "synthetic-callback", "integration": strings.Repeat("i", 32), "oidc": strings.Repeat("o", 32),
		"config.yaml": data,
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, "config.yaml")
}

func TestLoadFileLyraContentCapture(t *testing.T) {
	for _, tt := range []struct {
		value string
		want  int
	}{
		{"", 0}, {"0", 0}, {"1", 1}, {"86400", 86400},
		{"86401", -1}, {"-1", -1}, {"1.5", -1}, {"true", -1},
	} {
		source := minimumConfig
		if tt.value != "" {
			source = strings.Replace(source, "data:\n", "data:\n  lyra_content_capture_ttl_seconds: "+tt.value+"\n", 1)
		}
		actual, err := LoadFile(configFixture(t, source))
		if tt.want < 0 {
			if err == nil {
				t.Errorf("expected rejection for %q", tt.value)
			}
		} else if err != nil || actual.Data.LyraContentCaptureTTLSeconds != tt.want {
			t.Errorf("expected %d for %q, error %v", tt.want, tt.value, err)
		}
	}
}

func TestLoadFileRefreshExpiry(t *testing.T) {
	source := strings.Replace(minimumConfig, "auth:\n", "auth:\n  refresh_expire_days: 14\n", 1)
	actual, err := LoadFile(configFixture(t, source))
	if err != nil {
		t.Fatal(err)
	}
	if actual.Auth.RefreshExpireDays != 14 {
		t.Fatalf("refresh_expire_days = %d, want 14", actual.Auth.RefreshExpireDays)
	}
}

func TestLoadFileDefaultsAndSecrets(t *testing.T) {
	t.Setenv("PLATFORM_ENV", "production")
	t.Setenv("PLATFORM_SERVER_PUBLIC_HTTP_ADDR", "127.0.0.1:8888")
	t.Setenv("PLATFORM_BOOTSTRAP_SECRET_ID", "must-not-be-read")
	t.Setenv("PLATFORM_AUTH_JWT_SECRET", "must-ignore")
	t.Setenv("CONSOLE_DEV_PROXY", "http://127.0.0.1:9770")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "https://must-ignore.example")
	path := configFixture(t, minimumConfig)
	actual, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if actual.Server.PublicHTTP.Addr != "0.0.0.0:18888" || actual.Auth.JWTSecret != "synthetic-jwt" ||
		actual.Console.DevProxyURL != "" || actual.Observability.OTLP.TracesEndpoint != "" ||
		!actual.Data.SupplyDecisionProjectionEnabled {
		t.Fatal("file configuration or defaults did not take precedence")
	}
	if err := os.Remove(filepath.Join(filepath.Dir(path), "jwt")); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(path); err == nil || !strings.Contains(err.Error(), "auth.jwt_secret_file") {
		t.Fatalf("missing file checked despite environment override: %v", err)
	}
}

func TestLoadFileRejectsInvalidInput(t *testing.T) {
	cases := []struct{ name, data, message string }{
		{"duplicate", minimumConfig + "version: 1\n", "version"},
		{"unknown", minimumConfig + "unknown_leaked_value: confidential\n", "unknown field"},
		{"inline secret", strings.Replace(minimumConfig, "jwt_secret_file: jwt", "jwt_secret: confidential", 1), "unknown field"},
		{"quoted integer", strings.Replace(minimumConfig, "version: 1", "version: \"1\"", 1), "expected int"},
		{"version", strings.Replace(minimumConfig, "version: 1", "version: 2", 1), "version: expected 1"},
		{"placeholder", strings.Replace(minimumConfig, "jwt_secret_file: jwt", "jwt_secret_file: '${confidential}'", 1), "environment placeholders"},
		{"null", strings.Replace(minimumConfig, "jwt_secret_file: jwt", "jwt_secret_file: null", 1), "expected string"},
		{"multiple", minimumConfig + "---\nversion: 1\n", "single YAML document"},
		{"auth required", strings.Replace(minimumConfig, "  jwt_secret_file: jwt\n", "", 1), "auth.jwt_secret_file: required"},
		{"bad timeout", minimumConfig + "server: {public_http: {timeout: soon}}\n", "invalid duration"},
		{"bad port", minimumConfig + "server: {public_http: {addr: '127.0.0.1:70000'}}\n", "server.public_http.addr"},
		{"bad proxy CIDR", minimumConfig + "server: {public_http: {trusted_proxy_cidrs: confidential}}\n", "trusted_proxy_cidrs"},
		{"bad environment", minimumConfig + "environment: confidential\n", "environment"},
		{"no environment", minimumConfig + "oidc: {allow_http: true}\n", "requires a local environment"},
		{"empty secret", strings.Replace(minimumConfig, "jwt_secret_file: jwt", "jwt_secret_file: ''", 1), "required"},
		{"invalid upstream", minimumConfig + "observability: {otlp: {traces_endpoint: 'http://user:confidential@localhost:4381'}}\n", "invalid HTTP(S) URL"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := configFixture(t, tc.data)
			if _, err := LoadFile(path); err == nil || !strings.Contains(err.Error(), tc.message) || strings.Contains(err.Error(), "confidential") {
				t.Fatalf("expected a safe error matching %q, got %v", tc.message, err)
			}
		})
	}
}

func TestLoadFileRequiresRestrictedNonEmptySecrets(t *testing.T) {
	path := configFixture(t, minimumConfig)
	jwt := filepath.Join(filepath.Dir(path), "jwt")
	if err := os.Chmod(jwt, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(path); err == nil || !strings.Contains(err.Error(), "world-accessible") {
		t.Fatalf("world-readable secret accepted: %v", err)
	}
	if err := os.Chmod(jwt, 0o440); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(jwt, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jwt, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(path); err == nil || !strings.Contains(err.Error(), "nonempty UTF-8 line") {
		t.Fatalf("empty secret accepted: %v", err)
	}
}

func TestLoadFileAllowsExplicitlyDisabledOptionsAndLocalOIDC(t *testing.T) {
	path := configFixture(t, strings.Replace(minimumConfig, "data:\n", "data:\n  supply_decision_projection_enabled: false\n", 1)+`
environment: development
server:
  public_http:
    cors_allowed_origins: ""
console:
  site_url: https://console.example/
  turnstile_site_key: synthetic-public-key
  dev_proxy_url: http://127.0.0.1:5173
integration:
  installation_id: demo
  issuer: http://localhost:9000/oidc
  token_file: integration
oidc:
  issuer: http://localhost:9000/oidc
  client_id: lyra
  client_secret_file: oidc
  redirect_url: http://localhost:18888/api/v1/auth/oidc/callback
  allow_http: true
`)
	actual, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if actual.Data.SupplyDecisionProjectionEnabled || actual.Server.PublicHTTP.CORSAllowedOrigins != "" ||
		actual.Console.SiteURL != "https://console.example" || actual.Integration.ClientSecret != strings.Repeat("o", 32) {
		t.Fatal("explicitly configured values were not preserved")
	}
}

func TestNormalizeIsNilSafe(t *testing.T) {
	var b *Bootstrap
	b.Normalize()
}
