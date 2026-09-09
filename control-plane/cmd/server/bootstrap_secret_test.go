package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

type stubBootstrapSecretsManager struct {
	output *secretsmanager.GetSecretValueOutput
	err    error
	input  *secretsmanager.GetSecretValueInput
}

func (s *stubBootstrapSecretsManager) GetSecretValue(
	_ context.Context,
	input *secretsmanager.GetSecretValueInput,
	_ ...func(*secretsmanager.Options),
) (*secretsmanager.GetSecretValueOutput, error) {
	s.input = input
	return s.output, s.err
}

func TestLoadBootstrapSecretWithClient(t *testing.T) {
	client := &stubBootstrapSecretsManager{output: &secretsmanager.GetSecretValueOutput{
		SecretString: aws.String(validServerBootstrapSecretJSON),
	}}

	secret, err := loadBootstrapSecretWithClient(context.Background(), "platform/bootstrap", client)
	if err != nil {
		t.Fatalf("loadBootstrapSecretWithClient error = %v", err)
	}
	if client.input == nil || aws.ToString(client.input.SecretId) != "platform/bootstrap" {
		t.Fatalf("GetSecretValue input = %+v", client.input)
	}
	bootstrap := &conf.Bootstrap{}
	if err := secret.Apply(bootstrap); err != nil {
		t.Fatalf("Apply error = %v", err)
	}
	if bootstrap.Auth.JWTSecret != "jwt-secret" ||
		bootstrap.Data.Database.PrimaryDSN == "" ||
		bootstrap.ConfigEncryptKey == "" {
		t.Fatalf("bootstrap overlay = %+v", bootstrap)
	}
}

func TestLoadBootstrapSecretWithClientRejectsEmptyPayload(t *testing.T) {
	_, err := loadBootstrapSecretWithClient(
		context.Background(),
		"platform/bootstrap",
		&stubBootstrapSecretsManager{output: &secretsmanager.GetSecretValueOutput{}},
	)
	if err == nil || !strings.Contains(err.Error(), "empty payload") {
		t.Fatalf("error = %v", err)
	}
}

func TestLoadBootstrapSecretWithClientDoesNotLeakAPIError(t *testing.T) {
	const sensitive = "secret-value-from-provider"
	_, err := loadBootstrapSecretWithClient(
		context.Background(),
		"platform/bootstrap",
		&stubBootstrapSecretsManager{err: errors.New(sensitive)},
	)
	if err == nil {
		t.Fatal("error = nil")
	}
	if strings.Contains(err.Error(), sensitive) {
		t.Fatalf("error leaked provider detail: %v", err)
	}
}

func TestApplyPlatformBootstrapSecretAllowsEnvironmentInProduction(t *testing.T) {
	t.Setenv(platformBootstrapSecretIDEnv, "")
	err := applyPlatformBootstrapSecret(context.Background(), &conf.Bootstrap{}, "pro")
	if err != nil {
		t.Fatalf("error = %v", err)
	}
}

func TestApplyPlatformBootstrapSecretSkipsUnsetIDInDev(t *testing.T) {
	t.Setenv(platformBootstrapSecretIDEnv, "")
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	if err := applyPlatformBootstrapSecret(context.Background(), &conf.Bootstrap{}, "dev"); err != nil {
		t.Fatalf("dev bootstrap error = %v", err)
	}
}

func TestApplyPlatformBootstrapSecretAllowsMountedConfigurationInKubernetes(t *testing.T) {
	t.Setenv(platformBootstrapSecretIDEnv, "")
	t.Setenv("KUBERNETES_SERVICE_HOST", "10.96.0.1")
	err := applyPlatformBootstrapSecret(context.Background(), &conf.Bootstrap{}, "dev")
	if err != nil {
		t.Fatalf("error = %v", err)
	}
}

const validServerBootstrapSecretJSON = `{
  "postgres-dsn": "postgres://platform:secret@postgres:5432/llm_platform",
  "analytics-dsn": "",
  "redis-addr": "redis:6379",
  "redis-password": "",
  "platform-jwt-secret": "jwt-secret",
  "platform-internal-token": "internal-token",
  "platform-mfa-encrypt-key": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "turnstile-secret": "turnstile-secret",
  "gateway-token": "gateway-token",
  "config-encrypt-key": "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789",
  "provider-upstream-allowed-hosts": ""
}`
