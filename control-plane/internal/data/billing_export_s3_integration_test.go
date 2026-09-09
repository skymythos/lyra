//go:build integration

package data

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

func TestBillingExportCloudFrontSignerMiniStack(t *testing.T) {
	endpoint := strings.TrimSpace(os.Getenv("MINISTACK_ENDPOINT"))
	if endpoint == "" {
		t.Fatal("MINISTACK_ENDPOINT is required; run make test-billing-export-ministack")
	}
	t.Setenv("AWS_ENDPOINT_URL_SECRETS_MANAGER", endpoint)
	t.Setenv("AWS_ACCESS_KEY_ID", "ministack-local")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "ministack-local")
	t.Setenv("AWS_REGION", billingExportCloudFrontSecretRegion)

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	awsConfig, err := config.LoadDefaultConfig(ctx, config.WithRegion(billingExportCloudFrontSecretRegion))
	if err != nil {
		t.Fatalf("load MiniStack AWS config: %v", err)
	}
	privateKey := generateBillingExportRSAKey(t)
	secret := string(pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(privateKey),
	}))
	client := secretsmanager.NewFromConfig(awsConfig)
	if _, err := client.CreateSecret(ctx, &secretsmanager.CreateSecretInput{
		Name:         aws.String(billingExportCloudFrontSecretID),
		SecretString: aws.String(secret),
	}); err != nil {
		t.Fatalf("seed MiniStack signing secret: %v", err)
	}

	signer, err := loadBillingExportCloudFrontSigner(ctx)
	if err != nil {
		t.Fatalf("load signer through AWS SDK: %v", err)
	}
	signedURL, _, err := signer.Sign("billing-exports/ws_1/report.xlsx")
	if err != nil {
		t.Fatalf("sign CloudFront URL: %v", err)
	}
	parsed, err := url.Parse(signedURL)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Query().Get("Key-Pair-Id") != billingExportCloudFrontKeyPairID ||
		parsed.Query().Get("Signature") == "" {
		t.Fatalf("signed query = %v", parsed.Query())
	}
}

func TestBillingExportS3StorageMiniStack(t *testing.T) {
	endpoint := strings.TrimSpace(os.Getenv("MINISTACK_ENDPOINT"))
	if endpoint == "" {
		t.Fatal("MINISTACK_ENDPOINT is required; run make test-billing-export-ministack")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	awsConfig, err := config.LoadDefaultConfig(ctx,
		config.WithRegion("us-east-1"),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
	)
	if err != nil {
		t.Fatalf("load test AWS config: %v", err)
	}
	client := s3.NewFromConfig(awsConfig, func(options *s3.Options) {
		options.BaseEndpoint = aws.String(endpoint)
		options.UsePathStyle = true
	})
	bucket := strings.TrimSpace(os.Getenv("MINISTACK_BUCKET"))
	if bucket == "" {
		bucket = "billing-export-integration"
	}
	if _, err := client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)}); err != nil {
		t.Fatalf("create MiniStack bucket: %v", err)
	}

	storage := newBillingExportS3StorageForTest(live.New(&live.Snapshot{Generation: 1, BillingExportS3: conf.BillingExportS3{
		Enabled: true, Bucket: bucket, Region: "us-east-1", Prefix: "billing-exports",
		EndpointURL: endpoint, PresignEndpointURL: endpoint, ForcePathStyle: true,
		PresignTTLMinutes: 5, DownloadURLMode: conf.BillingExportDownloadURLModeS3Presign, CredentialMode: "static",
		Credentials: &conf.BillingExportS3Credential{AccessKeyID: "test", SecretAccessKey: "test"},
	}}), nil)
	locator, err := storage.CurrentLocator()
	if err != nil {
		t.Fatal(err)
	}
	if err := storage.Available(ctx, locator); err != nil {
		t.Fatalf("head MiniStack bucket: %v", err)
	}

	content := renderIntegrationWorkbook(t)
	digest := sha256.Sum256(content)
	sha := hex.EncodeToString(digest[:])
	const objectKey = "ws_42/2026/bex_123.xlsx"
	const fileName = "账单-2026-06.xlsx"
	if err := storage.Put(ctx, locator, objectKey, fileName, content, sha); err != nil {
		t.Fatalf("upload billing export: %v", err)
	}

	fullKey := "billing-exports/" + objectKey
	head, err := client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(fullKey),
	})
	if err != nil {
		t.Fatalf("head uploaded billing export: %v", err)
	}
	if got := aws.ToInt64(head.ContentLength); got != int64(len(content)) {
		t.Fatalf("content length = %d, want %d", got, len(content))
	}
	if got := aws.ToString(head.ContentType); got != xlsxContentType {
		t.Fatalf("content type = %q", got)
	}
	if got := aws.ToString(head.ContentDisposition); !strings.Contains(got, "filename*=UTF-8''%E8%B4%A6%E5%8D%95-2026-06.xlsx") {
		t.Fatalf("content disposition = %q", got)
	}
	if got := head.Metadata["sha256"]; got != sha {
		t.Fatalf("sha256 metadata = %q, want %q", got, sha)
	}
	assertBillingExportObjectIsNotPublic(t, ctx, client, bucket, fullKey)
	presignedURL, _, err := storage.PresignGet(ctx, locator, objectKey, fileName)
	if err != nil {
		t.Fatalf("presign MiniStack billing export: %v", err)
	}
	response, err := http.Get(presignedURL)
	if err != nil {
		t.Fatalf("download MiniStack billing export: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("download status = %d", response.StatusCode)
	}
	downloaded, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read MiniStack billing export: %v", err)
	}
	if !bytes.Equal(downloaded, content) {
		t.Fatalf("downloaded workbook length = %d, want %d", len(downloaded), len(content))
	}

	if err := storage.Delete(ctx, locator, objectKey); err != nil {
		t.Fatalf("delete billing export: %v", err)
	}
	if _, err := client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(fullKey),
	}); err == nil {
		t.Fatal("deleted billing export still exists")
	} else {
		var responseError *smithyhttp.ResponseError
		if !errors.As(err, &responseError) || responseError.HTTPStatusCode() != http.StatusNotFound {
			t.Fatalf("head deleted billing export = %v, want HTTP 404", err)
		}
	}
}

func renderIntegrationWorkbook(t *testing.T) []byte {
	t.Helper()
	asOf := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
	content, err := NewBillingExportXLSXRenderer().Render(
		&biz.BillingExportJob{
			ID:         123,
			Period:     "2026-06",
			Timezone:   "Asia/Shanghai",
			RangeStart: time.Date(2026, 5, 31, 16, 0, 0, 0, time.UTC),
			RangeEnd:   time.Date(2026, 6, 30, 16, 0, 0, 0, time.UTC),
			DataAsOf:   &asOf,
		},
		[]biz.BillingExportSummary{{
			Vendor: "anthropic", Family: "claude", Model: "claude-opus-4-8",
			RequestCount: 2, OriginalAmountUSD: "1.250000000000000000", ActualAmountUSD: "0.937500000000000000",
		}},
		[]biz.BillingExportDetail{{
			Vendor: "anthropic", Family: "claude", Model: "claude-opus-4-8", ItemID: "input", Unit: "tokens",
			UnitPriceUSD: "15", Quantity: "83333", RequestCount: 2,
			OriginalAmountUSD: "1.250000000000000000", ActualAmountUSD: "0.937500000000000000",
		}},
		nil,
	)
	if err != nil {
		t.Fatalf("render billing export workbook: %v", err)
	}
	return content
}

func assertBillingExportObjectIsNotPublic(t *testing.T, ctx context.Context, client *s3.Client, bucket, key string) {
	t.Helper()
	acl, err := client.GetObjectAcl(ctx, &s3.GetObjectAclInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil {
		t.Fatalf("get billing export ACL: %v", err)
	}
	for _, grant := range acl.Grants {
		uri := aws.ToString(grant.Grantee.URI)
		if strings.Contains(uri, "AllUsers") || strings.Contains(uri, "AuthenticatedUsers") {
			t.Fatalf("billing export has public ACL grant: %s", uri)
		}
	}
}
