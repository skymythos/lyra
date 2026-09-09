package data

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

type billingExportSecretsManagerStub struct {
	output   *secretsmanager.GetSecretValueOutput
	err      error
	secretID string
	calls    int
}

func (s *billingExportSecretsManagerStub) GetSecretValue(_ context.Context, input *secretsmanager.GetSecretValueInput, _ ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error) {
	s.calls++
	if input != nil && input.SecretId != nil {
		s.secretID = *input.SecretId
	}
	return s.output, s.err
}

func TestLoadBillingExportCloudFrontSignerCachesSecretAndSignsURL(t *testing.T) {
	privateKey := generateBillingExportRSAKey(t)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)})
	secret := string(pemBytes)
	client := &billingExportSecretsManagerStub{
		output: &secretsmanager.GetSecretValueOutput{SecretString: &secret},
	}
	signer, err := loadBillingExportCloudFrontSignerWithClient(context.Background(), client)
	if err != nil {
		t.Fatal(err)
	}
	if client.calls != 1 || client.secretID != billingExportCloudFrontSecretID {
		t.Fatalf("GetSecretValue calls = %d, secret = %q", client.calls, client.secretID)
	}

	now := time.Date(2026, 7, 31, 12, 0, 0, 0, time.UTC)
	signer.now = func() time.Time { return now }
	signedURL, expiresAt, err := signer.Sign("billing exports/ws_1/report.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	if client.calls != 1 {
		t.Fatalf("request-time secret reload calls = %d, want 1", client.calls)
	}
	if !expiresAt.Equal(now.Add(10 * time.Minute)) {
		t.Fatalf("expires_at = %s", expiresAt)
	}
	parsed, err := url.Parse(signedURL)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Scheme != "https" || parsed.Host != billingExportCloudFrontDomain || parsed.EscapedPath() != "/billing%20exports/ws_1/report.xlsx" {
		t.Fatalf("signed resource = %s", signedURL)
	}
	query := parsed.Query()
	if query.Get("Key-Pair-Id") != billingExportCloudFrontKeyPairID || query.Get("Expires") == "" || query.Get("Signature") == "" {
		t.Fatalf("signed query = %v", query)
	}
	if query.Get("Hash-Algorithm") != "SHA256" {
		t.Fatalf("Hash-Algorithm = %q", query.Get("Hash-Algorithm"))
	}
}

func TestLoadBillingExportCloudFrontSignerAcceptsPKCS8SecretBinary(t *testing.T) {
	privateKey := generateBillingExportRSAKey(t)
	der, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	client := &billingExportSecretsManagerStub{
		output: &secretsmanager.GetSecretValueOutput{
			SecretBinary: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}),
		},
	}
	if _, err := loadBillingExportCloudFrontSignerWithClient(context.Background(), client); err != nil {
		t.Fatal(err)
	}
}

func TestLoadBillingExportCloudFrontSignerFailsClosed(t *testing.T) {
	tests := []struct {
		name   string
		client *billingExportSecretsManagerStub
	}{
		{name: "secrets manager error", client: &billingExportSecretsManagerStub{err: errors.New("access denied")}},
		{name: "empty secret", client: &billingExportSecretsManagerStub{output: &secretsmanager.GetSecretValueOutput{}}},
		{name: "invalid pem", client: &billingExportSecretsManagerStub{output: &secretsmanager.GetSecretValueOutput{SecretBinary: []byte("not pem")}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := loadBillingExportCloudFrontSignerWithClient(context.Background(), tt.client); err == nil {
				t.Fatal("expected startup error")
			}
		})
	}
}

func TestLoadBillingExportCloudFrontSignerRejectsUnsupportedRSAKeySize(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	secret := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)}))
	client := &billingExportSecretsManagerStub{
		output: &secretsmanager.GetSecretValueOutput{SecretString: &secret},
	}
	if _, err := loadBillingExportCloudFrontSignerWithClient(context.Background(), client); err == nil {
		t.Fatal("expected unsupported RSA key size error")
	}
}

func generateBillingExportRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}
