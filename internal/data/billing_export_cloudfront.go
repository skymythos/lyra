package data

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	cloudfrontsign "github.com/aws/aws-sdk-go-v2/feature/cloudfront/sign"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

const (
	billingExportCloudFrontDomain       = "d4zhthpdfoxtd.cloudfront.net"
	billingExportCloudFrontKeyPairID    = "KKVCLS1TXFQEW"
	billingExportCloudFrontSecretID     = "cloudfront/billing-signing-private-key"
	billingExportCloudFrontSecretRegion = "ap-northeast-1"
	billingExportCloudFrontURLTTL       = 10 * time.Minute
	billingExportCloudFrontLoadTimeout  = 10 * time.Second
)

type billingExportSecretsManager interface {
	GetSecretValue(context.Context, *secretsmanager.GetSecretValueInput, ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error)
}

type billingExportCloudFrontSigner struct {
	signer *cloudfrontsign.URLSigner
	now    func() time.Time
}

func loadBillingExportCloudFrontSigner(ctx context.Context) (*billingExportCloudFrontSigner, error) {
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(billingExportCloudFrontSecretRegion))
	if err != nil {
		return nil, fmt.Errorf("load AWS config for billing export CloudFront signing: %w", err)
	}
	return loadBillingExportCloudFrontSignerWithClient(ctx, secretsmanager.NewFromConfig(awsCfg))
}

func loadBillingExportCloudFrontSignerWithClient(ctx context.Context, client billingExportSecretsManager) (*billingExportCloudFrontSigner, error) {
	if client == nil {
		return nil, fmt.Errorf("billing export CloudFront Secrets Manager client is nil")
	}
	output, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{
		SecretId: aws.String(billingExportCloudFrontSecretID),
	})
	if err != nil {
		return nil, fmt.Errorf("load billing export CloudFront private key: %w", err)
	}
	if output == nil {
		return nil, fmt.Errorf("billing export CloudFront private key response is empty")
	}
	secret := output.SecretBinary
	if len(secret) == 0 && output.SecretString != nil {
		secret = []byte(*output.SecretString)
	}
	if len(bytes.TrimSpace(secret)) == 0 {
		return nil, fmt.Errorf("billing export CloudFront private key is empty")
	}
	privateKey, err := loadBillingExportCloudFrontPrivateKey(secret)
	if err != nil {
		return nil, fmt.Errorf("parse billing export CloudFront private key: %w", err)
	}
	urlSigner := cloudfrontsign.NewURLSigner(billingExportCloudFrontKeyPairID, privateKey)
	urlSigner.HashAlg = cloudfrontsign.HashSHA256
	return &billingExportCloudFrontSigner{
		signer: urlSigner,
		now:    time.Now,
	}, nil
}

func loadBillingExportCloudFrontPrivateKey(pemBytes []byte) (crypto.Signer, error) {
	privateKey, err := cloudfrontsign.LoadPEMPrivKey(bytes.NewReader(pemBytes))
	if err == nil {
		return validateBillingExportCloudFrontPrivateKey(privateKey)
	}
	pkcs8Key, pkcs8Err := cloudfrontsign.LoadPEMPrivKeyPKCS8AsSigner(bytes.NewReader(pemBytes))
	if pkcs8Err == nil {
		return validateBillingExportCloudFrontPrivateKey(pkcs8Key)
	}
	return nil, fmt.Errorf("unsupported PEM private key (PKCS#1: %v; PKCS#8: %v)", err, pkcs8Err)
}

func validateBillingExportCloudFrontPrivateKey(signer crypto.Signer) (crypto.Signer, error) {
	switch publicKey := signer.Public().(type) {
	case *rsa.PublicKey:
		if publicKey.N.BitLen() != 2048 {
			return nil, fmt.Errorf("CloudFront RSA private key must be 2048 bits")
		}
	case *ecdsa.PublicKey:
		if publicKey.Curve != elliptic.P256() {
			return nil, fmt.Errorf("CloudFront ECDSA private key must use P-256")
		}
	default:
		return nil, fmt.Errorf("private key type %T is not supported by CloudFront", publicKey)
	}
	return signer, nil
}

func (s *billingExportCloudFrontSigner) Sign(objectKey string) (string, time.Time, error) {
	if s == nil || s.signer == nil {
		return "", time.Time{}, fmt.Errorf("billing export CloudFront signer is unavailable")
	}
	key := strings.TrimPrefix(objectKey, "/")
	if key == "" {
		return "", time.Time{}, fmt.Errorf("billing export CloudFront object key is empty")
	}
	resource := (&url.URL{
		Scheme: "https",
		Host:   billingExportCloudFrontDomain,
		Path:   "/" + key,
	}).String()
	now := time.Now
	if s.now != nil {
		now = s.now
	}
	expiresAt := now().UTC().Add(billingExportCloudFrontURLTTL)
	signedURL, err := s.signer.Sign(resource, expiresAt)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("sign billing export CloudFront URL: %w", err)
	}
	return signedURL, expiresAt, nil
}
