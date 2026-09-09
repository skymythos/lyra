package conf

import (
	"reflect"
	"strings"
	"testing"
)

const validBootstrapSecretJSON = `{
  "postgres-dsn": "postgres://platform:secret@postgres:5432/llm_platform?sslmode=verify-full&sslrootcert=/etc/ssl/certs/rds-global-bundle.pem",
  "analytics-dsn": "",
  "redis-addr": "redis:6379",
  "redis-password": "redis-secret",
  "platform-jwt-secret": "jwt-secret",
  "platform-internal-token": "internal-token",
  "platform-mfa-encrypt-key": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "turnstile-secret": "turnstile-secret",
  "gateway-token": "gateway-token",
  "config-encrypt-key": "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
  "provider-upstream-allowed-hosts": "api.example.com",
  "admin-jwt-secret": "must-not-be-applied"
}`

func TestDecodeBootstrapSecretAppliesPlatformFieldsAtomically(t *testing.T) {
	secret, err := DecodeBootstrapSecret([]byte(validBootstrapSecretJSON))
	if err != nil {
		t.Fatalf("DecodeBootstrapSecret error = %v", err)
	}
	bootstrap := &Bootstrap{
		Server: &Server{PublicHTTP: &HTTP{Addr: ":18888"}},
		Data: &Data{
			Database:        &Database{},
			Redis:           &Redis{DB: 9, TLS: true},
			GatewayInternal: &GatewayInternal{BaseURL: "http://ai-gateway:8080"},
		},
		Auth: &Auth{},
	}
	bootstrap.Normalize()

	if err := secret.Apply(bootstrap); err != nil {
		t.Fatalf("Apply error = %v", err)
	}

	if bootstrap.Auth.JWTSecret != "jwt-secret" ||
		bootstrap.Auth.InternalAPIToken != "internal-token" ||
		bootstrap.Auth.MFAEncryptKey == "" ||
		bootstrap.Auth.TurnstileSecret != "turnstile-secret" {
		t.Fatalf("Auth not applied: %+v", bootstrap.Auth)
	}
	if bootstrap.Data.Database.PrimaryDSN == "" ||
		bootstrap.Data.Database.AnalyticsDSN != "" {
		t.Fatalf("Database not applied: %+v", bootstrap.Data.Database)
	}
	if bootstrap.Data.Redis.Addr != "redis:6379" ||
		bootstrap.Data.Redis.Password != "redis-secret" ||
		bootstrap.Data.Redis.DB != 9 ||
		!bootstrap.Data.Redis.TLS {
		t.Fatalf("Redis overlay changed non-secret fields: %+v", bootstrap.Data.Redis)
	}
	if bootstrap.Data.GatewayInternal.CallbackToken != "gateway-token" ||
		bootstrap.Data.GatewayInternal.BaseURL != "http://ai-gateway:8080" {
		t.Fatalf("GatewayInternal overlay = %+v", bootstrap.Data.GatewayInternal)
	}
	if bootstrap.Data.ProviderUpstreamAllowedHosts != "api.example.com" {
		t.Fatalf("ProviderUpstreamAllowedHosts = %q", bootstrap.Data.ProviderUpstreamAllowedHosts)
	}
	if bootstrap.ConfigEncryptKey == "" {
		t.Fatal("ConfigEncryptKey is empty")
	}
	if bootstrap.Server.PublicHTTP.Addr != ":18888" {
		t.Fatalf("non-secret config changed: %+v", bootstrap.Server.PublicHTTP)
	}
}

func TestDecodeBootstrapSecretRejectsMissingRequiredFieldWithoutMutation(t *testing.T) {
	raw := strings.Replace(validBootstrapSecretJSON, `"gateway-token": "gateway-token",`, "", 1)
	secret, err := DecodeBootstrapSecret([]byte(raw))
	if err == nil || !strings.Contains(err.Error(), "gateway-token") {
		t.Fatalf("DecodeBootstrapSecret error = %v", err)
	}

	bootstrap := validBootstrap()
	before := *bootstrap
	if applyErr := secret.Apply(bootstrap); applyErr == nil {
		t.Fatal("Apply invalid secret error = nil")
	}
	if !reflect.DeepEqual(before, *bootstrap) {
		t.Fatalf("bootstrap mutated after rejected secret: before=%+v after=%+v", before, *bootstrap)
	}
}

func TestDecodeBootstrapSecretRejectsMalformedKeyWithoutLeakingValue(t *testing.T) {
	const sensitive = "do-not-log-this-secret"
	raw := strings.Replace(
		validBootstrapSecretJSON,
		`"config-encrypt-key": "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"`,
		`"config-encrypt-key": "`+sensitive+`"`,
		1,
	)
	_, err := DecodeBootstrapSecret([]byte(raw))
	if err == nil {
		t.Fatal("DecodeBootstrapSecret error = nil")
	}
	if strings.Contains(err.Error(), sensitive) {
		t.Fatalf("error leaked secret value: %v", err)
	}
	if !strings.Contains(err.Error(), "config-encrypt-key") {
		t.Fatalf("error missing field name: %v", err)
	}
}

func TestDecodeBootstrapSecretRejectsTrailingJSON(t *testing.T) {
	_, err := DecodeBootstrapSecret([]byte(validBootstrapSecretJSON + `{}`))
	if err == nil || !strings.Contains(err.Error(), "single JSON object") {
		t.Fatalf("DecodeBootstrapSecret trailing JSON error = %v", err)
	}
}

func TestDecodeBootstrapSecretPreservesCredentialWhitespace(t *testing.T) {
	raw := strings.Replace(
		validBootstrapSecretJSON,
		`"redis-password": "redis-secret"`,
		`"redis-password": " redis-secret "`,
		1,
	)
	secret, err := DecodeBootstrapSecret([]byte(raw))
	if err != nil {
		t.Fatalf("DecodeBootstrapSecret error = %v", err)
	}
	bootstrap := &Bootstrap{}
	if err := secret.Apply(bootstrap); err != nil {
		t.Fatalf("Apply error = %v", err)
	}
	if bootstrap.Data.Redis.Password != " redis-secret " {
		t.Fatalf("Redis.Password = %q", bootstrap.Data.Redis.Password)
	}
}
