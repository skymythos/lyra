package conf

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func clearIntegrationEnvironment(t *testing.T) {
	t.Helper()
	for _, name := range []string{"PLATFORM_INTEGRATION_INSTALLATION_ID", "PLATFORM_INTEGRATION_ISSUER", "PLATFORM_INTEGRATION_TOKEN", "PLATFORM_INTEGRATION_TOKEN_FILE", "PLATFORM_OIDC_ISSUER", "PLATFORM_OIDC_CLIENT_ID", "PLATFORM_OIDC_CLIENT_SECRET", "PLATFORM_OIDC_CLIENT_SECRET_FILE", "PLATFORM_OIDC_REDIRECT_URL", "PLATFORM_OIDC_ALLOW_HTTP"} {
		t.Setenv(name, "")
	}
}
func TestIntegrationConfigurationRequiresIndependentCredentialsAndSecureURLs(t *testing.T) {
	clearIntegrationEnvironment(t)
	if c, err := LoadIntegration(); err != nil || c.Token != "" {
		t.Fatalf("disabled configuration: %v", err)
	}
	t.Setenv("PLATFORM_INTEGRATION_INSTALLATION_ID", "installation")
	if _, err := LoadIntegration(); err == nil {
		t.Fatal("partial installation accepted")
	}
	t.Setenv("PLATFORM_INTEGRATION_ISSUER", "http://127.0.0.1:8080/oidc")
	t.Setenv("PLATFORM_INTEGRATION_TOKEN", strings.Repeat("t", 32))
	if _, err := LoadIntegration(); err == nil {
		t.Fatal("HTTP accepted in production configuration")
	}
	t.Setenv("PLATFORM_OIDC_ALLOW_HTTP", "true")
	if _, err := LoadIntegration(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PLATFORM_INTEGRATION_ISSUER", "http://identity.example.test/oidc")
	if _, err := LoadIntegration(); err == nil {
		t.Fatal("HTTP exception allowed a non-loopback issuer")
	}
}
func TestIntegrationSecretFilesRejectAmbiguousSources(t *testing.T) {
	clearIntegrationEnvironment(t)
	path := filepath.Join(t.TempDir(), "integration-token")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 32)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PLATFORM_INTEGRATION_INSTALLATION_ID", "installation")
	t.Setenv("PLATFORM_INTEGRATION_ISSUER", "https://identity.example.test/oidc")
	t.Setenv("PLATFORM_INTEGRATION_TOKEN_FILE", path)
	c, err := LoadIntegration()
	if err != nil || c.Token != strings.Repeat("x", 32) {
		t.Fatalf("secret file: %v", err)
	}
	t.Setenv("PLATFORM_INTEGRATION_TOKEN", strings.Repeat("y", 32))
	if _, err = LoadIntegration(); err == nil {
		t.Fatal("ambiguous token source accepted")
	}
}
