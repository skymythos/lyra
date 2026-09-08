package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/smithy-go"
)

const (
	platformBootstrapSecretIDEnv = "PLATFORM_BOOTSTRAP_SECRET_ID"
	platformBootstrapTimeout     = 10 * time.Second
)

type platformBootstrapSecretsManager interface {
	GetSecretValue(
		context.Context,
		*secretsmanager.GetSecretValueInput,
		...func(*secretsmanager.Options),
	) (*secretsmanager.GetSecretValueOutput, error)
}

var loadPlatformBootstrapSecret = loadBootstrapSecretFromAWS

func applyPlatformBootstrapSecret(ctx context.Context, bootstrap *conf.Bootstrap, env string) error {
	secretID := strings.TrimSpace(os.Getenv(platformBootstrapSecretIDEnv))
	if secretID == "" {
		// Environment and mounted configuration work on every deployment platform.
		return nil
	}

	loadCtx, cancel := context.WithTimeout(ctx, platformBootstrapTimeout)
	defer cancel()
	secret, err := loadPlatformBootstrapSecret(loadCtx, secretID)
	if err != nil {
		return err
	}
	if err := secret.Apply(bootstrap); err != nil {
		return fmt.Errorf("apply platform bootstrap secret: %w", err)
	}
	return nil
}

func isLocalBootstrapEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "", "dev", "development", "local", "test":
		return true
	default:
		return false
	}
}

func loadBootstrapSecretFromAWS(ctx context.Context, secretID string) (conf.BootstrapSecret, error) {
	awsConfig, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return conf.BootstrapSecret{}, fmt.Errorf("load AWS configuration for platform bootstrap secret")
	}
	return loadBootstrapSecretWithClient(ctx, secretID, secretsmanager.NewFromConfig(awsConfig))
}

func loadBootstrapSecretWithClient(
	ctx context.Context,
	secretID string,
	client platformBootstrapSecretsManager,
) (conf.BootstrapSecret, error) {
	if client == nil {
		return conf.BootstrapSecret{}, fmt.Errorf("platform bootstrap Secrets Manager client is nil")
	}
	output, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{
		SecretId: aws.String(secretID),
	})
	if err != nil {
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) {
			return conf.BootstrapSecret{}, fmt.Errorf(
				"get platform bootstrap secret %q: AWS error %s",
				secretID,
				apiErr.ErrorCode(),
			)
		}
		return conf.BootstrapSecret{}, fmt.Errorf("get platform bootstrap secret %q failed", secretID)
	}
	if output == nil {
		return conf.BootstrapSecret{}, fmt.Errorf("get platform bootstrap secret %q: empty payload", secretID)
	}

	raw := output.SecretBinary
	if len(raw) == 0 && output.SecretString != nil {
		raw = []byte(aws.ToString(output.SecretString))
	}
	if len(raw) == 0 {
		return conf.BootstrapSecret{}, fmt.Errorf("get platform bootstrap secret %q: empty payload", secretID)
	}
	secret, err := conf.DecodeBootstrapSecret(raw)
	if err != nil {
		return conf.BootstrapSecret{}, fmt.Errorf("decode platform bootstrap secret %q: %w", secretID, err)
	}
	return secret, nil
}
