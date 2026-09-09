package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/server"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

func TestSelectedDotEnvEnvDefaultsToDev(t *testing.T) {
	_ = os.Unsetenv("PLATFORM_ENV")

	got := selectedDotEnvEnv()
	if got != "dev" {
		t.Fatalf("selectedDotEnvEnv() = %q", got)
	}
}

func TestExecuteFormatsFlagFailureAsJSON(t *testing.T) {
	originalStdout := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() error = %v", err)
	}
	os.Stdout = writer
	t.Cleanup(func() {
		os.Stdout = originalStdout
		_ = reader.Close()
		_ = writer.Close()
	})

	if code := execute([]string{"--unknown-platform-flag"}); code != 1 {
		t.Fatalf("execute() code = %d, want 1", code)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("writer.Close() error = %v", err)
	}
	os.Stdout = originalStdout
	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("io.ReadAll(stdout) error = %v", err)
	}
	lines := bytes.Split(bytes.TrimSpace(output), []byte("\n"))
	if len(lines) < 2 {
		t.Fatalf("startup output lines = %d, want flag and terminal JSON logs; output=%q", len(lines), output)
	}
	for _, line := range lines {
		var entry map[string]any
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatalf("startup output contains non-JSON line %q: %v", line, err)
		}
	}
}

func TestBuildLiveConfigFailsClosedWhenSystemConfigsCannotBeRead(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	originalOpen := openSystemConfigDB
	openSystemConfigDB = func(string, string) (*sql.DB, error) {
		return db, nil
	}
	t.Cleanup(func() { openSystemConfigDB = originalOpen })

	mock.ExpectPing()
	mock.ExpectQuery(`SELECT config_key, value, updated_at, version FROM system_configs`).
		WillReturnError(errors.New("system config store unavailable"))

	bootstrap := &conf.Bootstrap{Data: &conf.Data{Database: &conf.Database{
		PrimaryDSN: "postgres://configured",
	}}}
	_, err = buildLiveConfig(context.Background(), bootstrap,
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		log.DefaultLogger)
	if err == nil {
		t.Fatal("buildLiveConfig() error = nil, want startup failure instead of public fail-open")
	}
	if expectationErr := mock.ExpectationsWereMet(); expectationErr != nil {
		t.Fatal(expectationErr)
	}
}

func TestBuildLiveConfigLoadsSharedRabbitMQBeforeComposition(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	originalOpen := openSystemConfigDB
	openSystemConfigDB = func(string, string) (*sql.DB, error) {
		return db, nil
	}
	t.Cleanup(func() { openSystemConfigDB = originalOpen })

	crypt := configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	username, err := crypt.Encrypt("consumer")
	if err != nil {
		t.Fatal(err)
	}
	password, err := crypt.Encrypt("consumer-secret")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{
		"endpoint_url": "amqps://broker.example.com:5671",
		"vhost":        "control-plane",
		"accounts": map[string]any{"consumer": map[string]any{
			"username": username,
			"password": password,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	mock.ExpectPing()
	mock.ExpectQuery(`SELECT config_key, value, updated_at, version FROM system_configs`).
		WillReturnRows(sqlmock.NewRows([]string{"config_key", "value", "updated_at", "version"}).
			AddRow(biz.SystemConfigKeyRabbitMQ, raw, time.Now(), 1))

	bootstrap := &conf.Bootstrap{
		ConfigEncryptKey: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Data: &conf.Data{
			Database:                 &conf.Database{PrimaryDSN: "postgres://configured"},
			BillingFinalizedRabbitMQ: &conf.BillingFinalizedRabbitMQ{},
		},
	}
	if _, err := buildLiveConfig(context.Background(), bootstrap, crypt, log.DefaultLogger); err != nil {
		t.Fatal(err)
	}
	if !bootstrap.Data.BillingFinalizedRabbitMQ.Enabled {
		t.Fatal("system_configs.rabbitmq did not enable the startup consumer")
	}
	if expectationErr := mock.ExpectationsWereMet(); expectationErr != nil {
		t.Fatal(expectationErr)
	}
}

func TestSelectedDotEnvEnvMapsProductionToPro(t *testing.T) {
	t.Setenv("PLATFORM_ENV", "production")

	got := selectedDotEnvEnv()
	if got != "pro" {
		t.Fatalf("selectedDotEnvEnv() = %q", got)
	}
}

func TestLoadDotEnvFilesUsesSelectedEnvFile(t *testing.T) {
	const key = "PLATFORM_TEST_SELECTED_ENV_FILE"
	tempDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tempDir, ".env-dev"), []byte(key+"=dev\n"), 0o644); err != nil {
		t.Fatalf("WriteFile .env-dev error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(tempDir, ".env-pro"), []byte(key+"=pro\n"), 0o644); err != nil {
		t.Fatalf("WriteFile .env-pro error = %v", err)
	}

	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd error = %v", err)
	}
	t.Cleanup(func() {
		if chdirErr := os.Chdir(cwd); chdirErr != nil {
			t.Fatalf("Chdir cleanup error = %v", chdirErr)
		}
	})
	if err := os.Chdir(tempDir); err != nil {
		t.Fatalf("Chdir error = %v", err)
	}
	_ = os.Unsetenv(key)
	t.Setenv("PLATFORM_ENV", "pro")

	loadDotEnvFiles("")

	if got := os.Getenv(key); got != "pro" {
		t.Fatalf("loaded env value = %q", got)
	}
}

func TestExpandEnvPlaceholderUsesDefaultWhenUnset(t *testing.T) {
	got, err := expandEnvPlaceholder("PLATFORM_TEST_VALUE:fallback")
	if err != nil {
		t.Fatalf("expandEnvPlaceholder error = %v", err)
	}
	if got != "fallback" {
		t.Fatalf("expandEnvPlaceholder = %q", got)
	}
}

func TestExpandEnvPlaceholderUsesEnvWhenSet(t *testing.T) {
	t.Setenv("PLATFORM_TEST_VALUE", "from-env")

	got, err := expandEnvPlaceholder("PLATFORM_TEST_VALUE:fallback")
	if err != nil {
		t.Fatalf("expandEnvPlaceholder error = %v", err)
	}
	if got != "from-env" {
		t.Fatalf("expandEnvPlaceholder = %q", got)
	}
}

func TestLoadBootstrapConfigRendersEnvOverrides(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.yaml")
	content := []byte(`
server:
  public_http:
    addr: ${PLATFORM_SERVER_PUBLIC_HTTP_ADDR:0.0.0.0:8080}
  stripe_webhook_http:
    addr: ${PLATFORM_SERVER_STRIPE_WEBHOOK_HTTP_ADDR:127.0.0.1:18890}
auth:
  jwt_secret: ${PLATFORM_AUTH_JWT_SECRET:default-jwt}
  oauth:
    frontend_base_url: ${PLATFORM_AUTH_OAUTH_FRONTEND_BASE_URL:}
    google:
      base_url: ${PLATFORM_AUTH_OAUTH_GOOGLE_BASE_URL:https://accounts.google.com}
config_encrypt_key: ${PLATFORM_CONFIG_ENCRYPT_KEY:}
data:
  gateway_internal:
    base_url: ${PLATFORM_DATA_GATEWAY_INTERNAL_BASE_URL:http://127.0.0.1:18080}
    callback_token: ${PLATFORM_DATA_GATEWAY_CALLBACK_TOKEN:default-callback-token}
  database:
    primary_dsn: ${PLATFORM_DATA_DATABASE_PRIMARY_DSN:postgres://platform:platform@127.0.0.1:5432/llm_platform?sslmode=disable}
    analytics_dsn: ${PLATFORM_DATA_DATABASE_ANALYTICS_DSN:}
  redis:
    db: ${PLATFORM_DATA_REDIS_DB:0}
`)
	if err := os.WriteFile(configPath, content, 0o644); err != nil {
		t.Fatalf("WriteFile config error = %v", err)
	}

	t.Setenv("PLATFORM_SERVER_PUBLIC_HTTP_ADDR", "127.0.0.1:28080")
	t.Setenv("PLATFORM_SERVER_STRIPE_WEBHOOK_HTTP_ADDR", "127.0.0.1:28890")
	t.Setenv("PLATFORM_AUTH_OAUTH_FRONTEND_BASE_URL", "http://127.0.0.1:5173")
	t.Setenv("PLATFORM_AUTH_JWT_SECRET", "jwt-from-env")
	t.Setenv("PLATFORM_CONFIG_ENCRYPT_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("PLATFORM_DATA_DATABASE_PRIMARY_DSN", "postgres://platform:secret@10.0.0.1:5432/llm_platform?sslmode=disable")
	t.Setenv("PLATFORM_DATA_REDIS_DB", "9")
	t.Setenv("PLATFORM_DATA_GATEWAY_INTERNAL_BASE_URL", "http://gateway.internal:8080")
	t.Setenv("PLATFORM_DATA_GATEWAY_CALLBACK_TOKEN", "callback-token-from-secret")

	bc, err := loadBootstrapConfig(configPath)
	if err != nil {
		t.Fatalf("loadBootstrapConfig error = %v", err)
	}

	if bc.Server.PublicHTTP.Addr != "127.0.0.1:28080" {
		t.Fatalf("PublicHTTP.Addr = %q", bc.Server.PublicHTTP.Addr)
	}
	if bc.Server.StripeWebhookHTTP.Addr != "127.0.0.1:28890" {
		t.Fatalf("StripeWebhookHTTP.Addr = %q", bc.Server.StripeWebhookHTTP.Addr)
	}
	if bc.Auth.OAuth.FrontendBaseURL != "http://127.0.0.1:5173" {
		t.Fatalf("FrontendBaseURL = %q", bc.Auth.OAuth.FrontendBaseURL)
	}
	if bc.Auth.JWTSecret != "jwt-from-env" {
		t.Fatalf("JWTSecret = %q", bc.Auth.JWTSecret)
	}
	if bc.ConfigEncryptKey != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" {
		t.Fatalf("ConfigEncryptKey = %q", bc.ConfigEncryptKey)
	}
	if bc.Auth.OAuth.Google.BaseURL != "https://accounts.google.com" {
		t.Fatalf("Google.BaseURL = %q", bc.Auth.OAuth.Google.BaseURL)
	}
	if bc.Data.Database.PrimaryDSN != "postgres://platform:secret@10.0.0.1:5432/llm_platform?sslmode=disable" {
		t.Fatalf("Database.PrimaryDSN = %q", bc.Data.Database.PrimaryDSN)
	}
	if bc.Data.Redis.DB != 9 {
		t.Fatalf("Redis.DB = %d", bc.Data.Redis.DB)
	}
	if bc.Data.GatewayInternal.BaseURL != "http://gateway.internal:8080" || bc.Data.GatewayInternal.CallbackToken != "callback-token-from-secret" {
		t.Fatalf("GatewayInternal = %+v", bc.Data.GatewayInternal)
	}
}

func TestNormalizeAllocatesNilSubstructsWithoutSettingValues(t *testing.T) {
	bc := conf.Bootstrap{}
	bc.Normalize()

	// Nil-guard: every sub-struct downstream code dereferences must be non-nil.
	if bc.Server == nil || bc.Server.PublicHTTP == nil || bc.Server.InternalHTTP == nil || bc.Server.StripeWebhookHTTP == nil {
		t.Fatalf("Server sub-structs not allocated: %+v", bc.Server)
	}
	if bc.Data == nil || bc.Data.Database == nil || bc.Data.Redis == nil || bc.Data.LLMGateway == nil || bc.Data.GatewayInternal == nil {
		t.Fatalf("Data sub-structs not allocated: %+v", bc.Data)
	}
	if bc.Auth == nil || bc.Auth.OAuth == nil {
		t.Fatalf("Auth sub-structs not allocated: %+v", bc.Auth)
	}
	if bc.Stripe == nil || bc.Log == nil || bc.Mail == nil {
		t.Fatalf("top-level sub-structs not allocated: stripe=%v log=%v mail=%v", bc.Stripe, bc.Log, bc.Mail)
	}

	// Single source of truth: Normalize must NOT fabricate any default value.
	if bc.Server.InternalHTTP.Addr != "" {
		t.Fatalf("Normalize set InternalHTTP.Addr = %q, want empty (yaml owns defaults)", bc.Server.InternalHTTP.Addr)
	}
	if bc.Server.StripeWebhookHTTP.Addr != "" {
		t.Fatalf("Normalize set StripeWebhookHTTP.Addr = %q, want empty (yaml owns defaults)", bc.Server.StripeWebhookHTTP.Addr)
	}
	if bc.Log.Dir != "" || bc.Log.Level != "" || bc.Log.MaxSizeMB != 0 {
		t.Fatalf("Normalize set Log defaults: %+v", bc.Log)
	}
	if bc.Stripe.CheckoutSessionExpireMinutes != 0 || bc.Stripe.BaseURL != "" {
		t.Fatalf("Normalize set Stripe defaults: %+v", bc.Stripe)
	}
}

func TestAppHTTPServersIncludesStripeWebhookAndSkipsNil(t *testing.T) {
	public := transporthttp.NewServer()
	internal := transporthttp.NewServer()
	webhook := transporthttp.NewServer()
	got := appHTTPServers(&server.HTTPServers{
		Public:        public,
		Internal:      internal,
		StripeWebhook: webhook,
	})
	if len(got) != 3 {
		t.Fatalf("appHTTPServers() len = %d, want 3", len(got))
	}
	if got[0] != public || got[1] != internal || got[2] != webhook {
		t.Fatalf("appHTTPServers() order = %#v", got)
	}

	got = appHTTPServers(&server.HTTPServers{
		Public:   public,
		Internal: internal,
	})
	if len(got) != 2 {
		t.Fatalf("appHTTPServers() without dedicated webhook len = %d, want 2", len(got))
	}
	if got[0] != public || got[1] != internal {
		t.Fatalf("appHTTPServers() fallback order = %#v", got)
	}
}
