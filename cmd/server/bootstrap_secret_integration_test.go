//go:build integration

package main

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

func TestPlatformBootstrapSecretMiniStack(t *testing.T) {
	endpoint := os.Getenv("MINISTACK_ENDPOINT")
	if endpoint == "" {
		t.Fatal("MINISTACK_ENDPOINT is required; run make test-billing-export-ministack")
	}
	t.Setenv("AWS_ENDPOINT_URL_SECRETS_MANAGER", endpoint)
	t.Setenv("AWS_ACCESS_KEY_ID", "ministack-local")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ministack-local")
	t.Setenv("AWS_REGION", "ap-northeast-1")

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	awsConfig, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		t.Fatalf("load MiniStack AWS config: %v", err)
	}
	secretID := fmt.Sprintf("integration/platform-bootstrap/%d", time.Now().UnixNano())
	client := secretsmanager.NewFromConfig(awsConfig)
	if _, err := client.CreateSecret(ctx, &secretsmanager.CreateSecretInput{
		Name:         aws.String(secretID),
		SecretString: aws.String(validServerBootstrapSecretJSON),
	}); err != nil {
		t.Fatalf("create MiniStack bootstrap secret: %v", err)
	}

	secret, err := loadBootstrapSecretFromAWS(ctx, secretID)
	if err != nil {
		t.Fatalf("load bootstrap secret through AWS SDK: %v", err)
	}
	bootstrap := &conf.Bootstrap{}
	bootstrap.Normalize()
	if err := secret.Apply(bootstrap); err != nil {
		t.Fatalf("apply bootstrap secret: %v", err)
	}
	if _, err := conf.Validate(bootstrap, "pro"); err != nil {
		t.Fatalf("validate bootstrap overlay: %v", err)
	}
}
