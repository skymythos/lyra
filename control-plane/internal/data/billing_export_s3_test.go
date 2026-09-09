package data

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
)

func newBillingExportS3StorageForTest(l *live.Live, signer *billingExportCloudFrontSigner) *BillingExportS3Storage {
	return &BillingExportS3Storage{
		live:             l,
		cloudFrontSigner: signer,
		cloudFrontLoader: func(context.Context) (*billingExportCloudFrontSigner, error) {
			if signer == nil {
				return nil, fmt.Errorf("billing export CloudFront signer is unavailable")
			}
			return signer, nil
		},
	}
}

func TestBillingExportS3PutSendsSecurityAndMetadataHeaders(t *testing.T) {
	content := []byte("xlsx bytes")
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPut || request.URL.Path != "/exports/billing/ws_1/2026/bex_1.xlsx" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		if got := request.Header.Get("X-Amz-Server-Side-Encryption"); got != "AES256" {
			t.Errorf("SSE header = %q", got)
		}
		if got := request.Header.Get("X-Amz-Meta-Sha256"); got != "abc123" {
			t.Errorf("sha256 metadata = %q", got)
		}
		if got := request.Header.Get("X-Amz-Acl"); got != "" {
			t.Errorf("unexpected ACL header = %q", got)
		}
		if got := request.Header.Get("Content-Type"); got != xlsxContentType {
			t.Errorf("content type = %q", got)
		}
		body := new(bytes.Buffer)
		_, _ = body.ReadFrom(request.Body)
		if !bytes.Equal(body.Bytes(), content) {
			t.Errorf("body = %q", body.Bytes())
		}
		response.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg := conf.BillingExportS3{Enabled: true, Bucket: "exports", Region: "us-east-1", Prefix: "billing",
		EndpointURL: server.URL, PresignEndpointURL: server.URL, ForcePathStyle: true,
		PresignTTLMinutes: 1, CredentialMode: "static", Credentials: &conf.BillingExportS3Credential{AccessKeyID: "test", SecretAccessKey: "test"}}
	storage := newBillingExportS3StorageForTest(live.New(&live.Snapshot{Generation: 1, BillingExportS3: cfg}), nil)
	locator, _ := storage.CurrentLocator()
	if err := storage.Put(context.Background(), locator, "ws_1/2026/bex_1.xlsx", "账单.xlsx", content, "abc123"); err != nil {
		t.Fatal(err)
	}
}

func TestBillingExportS3StorageAllowsUnconfiguredService(t *testing.T) {
	calls := 0
	storage, loadErr := newBillingExportS3StorageAtStartup(live.New(nil), func(context.Context) (*billingExportCloudFrontSigner, error) {
		calls++
		return &billingExportCloudFrontSigner{}, nil
	})
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	if calls != 0 {
		t.Fatalf("startup signer loads = %d, want 0 when billing export is disabled", calls)
	}
	locator, err := storage.CurrentLocator()
	if err != nil || locator != nil {
		t.Fatalf("CurrentLocator() = %#v, %v", locator, err)
	}
}

func TestBillingExportS3StoragePreloadsOnlyExplicitCloudFrontMode(t *testing.T) {
	base := conf.BillingExportS3{Enabled: true}
	for _, test := range []struct {
		name      string
		mode      string
		wantLoads int
	}{
		{name: "legacy missing mode stays lazy", mode: "", wantLoads: 0},
		{name: "S3 presign skips CloudFront", mode: conf.BillingExportDownloadURLModeS3Presign, wantLoads: 0},
		{name: "explicit CloudFront fails closed at startup", mode: conf.BillingExportDownloadURLModeCloudFront, wantLoads: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := base
			cfg.DownloadURLMode = test.mode
			loads := 0
			_, err := newBillingExportS3StorageAtStartup(
				live.New(&live.Snapshot{BillingExportS3: cfg}),
				func(context.Context) (*billingExportCloudFrontSigner, error) {
					loads++
					return &billingExportCloudFrontSigner{}, nil
				},
			)
			if err != nil {
				t.Fatal(err)
			}
			if loads != test.wantLoads {
				t.Fatalf("signer loads = %d, want %d", loads, test.wantLoads)
			}
		})
	}
}

func TestBillingExportS3StoragePresignsS3AndHotReloadsCloudFrontMode(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodHead || request.URL.Path != "/exports/billing/ws_1/report.xlsx" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		response.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	privateKey := generateBillingExportRSAKey(t)
	secret := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)}))
	signer, err := loadBillingExportCloudFrontSignerWithClient(context.Background(), &billingExportSecretsManagerStub{
		output: &secretsmanager.GetSecretValueOutput{SecretString: &secret},
	})
	if err != nil {
		t.Fatal(err)
	}
	loadCalls := 0
	base := conf.BillingExportS3{
		Enabled: true, Bucket: "exports", Region: "us-east-1", Prefix: "billing",
		EndpointURL: server.URL, PresignEndpointURL: server.URL, ForcePathStyle: true,
		PresignTTLMinutes: 3, DownloadURLMode: conf.BillingExportDownloadURLModeS3Presign,
		CredentialMode: "static", Credentials: &conf.BillingExportS3Credential{AccessKeyID: "test", SecretAccessKey: "test"},
	}
	l := live.New(&live.Snapshot{Generation: 1, BillingExportS3: base})
	storage, err := newBillingExportS3StorageAtStartup(l, func(context.Context) (*billingExportCloudFrontSigner, error) {
		loadCalls++
		return signer, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	locator, _ := storage.CurrentLocator()
	s3URL, _, err := storage.PresignGet(context.Background(), locator, "ws_1/report.xlsx", "账单.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s3URL, server.URL+"/exports/billing/ws_1/report.xlsx?") ||
		!strings.Contains(s3URL, "X-Amz-Expires=180") {
		t.Fatalf("S3 presigned URL = %s", s3URL)
	}
	if loadCalls != 0 {
		t.Fatalf("CloudFront signer loads in s3_presign mode = %d", loadCalls)
	}

	cloudFront := base
	cloudFront.DownloadURLMode = conf.BillingExportDownloadURLModeCloudFront
	l.Swap(&live.Snapshot{BillingExportS3: cloudFront})
	cloudFrontURL, _, err := storage.PresignGet(context.Background(), locator, "ws_1/report.xlsx", "账单.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cloudFrontURL, "https://"+billingExportCloudFrontDomain+"/ws_1/report.xlsx?") {
		t.Fatalf("CloudFront URL = %s", cloudFrontURL)
	}
	if loadCalls != 1 {
		t.Fatalf("CloudFront signer loads after hot reload = %d, want 1", loadCalls)
	}
}

func TestBillingExportS3StorageLoadsCloudFrontSignerOnceForConcurrentDownloads(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		response.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	privateKey := generateBillingExportRSAKey(t)
	secret := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)}))
	signer, err := loadBillingExportCloudFrontSignerWithClient(context.Background(), &billingExportSecretsManagerStub{
		output: &secretsmanager.GetSecretValueOutput{SecretString: &secret},
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg := conf.BillingExportS3{
		Enabled: true, Bucket: "exports", Region: "us-east-1", Prefix: "billing",
		EndpointURL: server.URL, ForcePathStyle: true, DownloadURLMode: conf.BillingExportDownloadURLModeS3Presign,
		PresignTTLMinutes: 5, CredentialMode: "static",
		Credentials: &conf.BillingExportS3Credential{AccessKeyID: "test", SecretAccessKey: "test"},
	}
	l := live.New(&live.Snapshot{BillingExportS3: cfg})
	loadCalls := 0
	storage, err := newBillingExportS3StorageAtStartup(l, func(context.Context) (*billingExportCloudFrontSigner, error) {
		loadCalls++
		return signer, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg.DownloadURLMode = conf.BillingExportDownloadURLModeCloudFront
	l.Swap(&live.Snapshot{BillingExportS3: cfg})
	locator, _ := storage.CurrentLocator()

	const workers = 8
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := storage.PresignGet(context.Background(), locator, "ws_1/report.xlsx", "账单.xlsx")
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if loadCalls != 1 {
		t.Fatalf("CloudFront signer loads = %d, want 1", loadCalls)
	}
}

func TestBillingExportS3StorageChecksObjectThenSignsCloudFrontURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodHead || request.URL.Path != "/exports/billing/ws_1/report.xlsx" {
			t.Errorf("request = %s %s", request.Method, request.URL.Path)
		}
		response.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg := conf.BillingExportS3{Enabled: true, Bucket: "exports", Region: "us-east-1", Prefix: "billing",
		EndpointURL: server.URL, ForcePathStyle: true,
		PresignTTLMinutes: 1, DownloadURLMode: conf.BillingExportDownloadURLModeCloudFront,
		CredentialMode: "static", Credentials: &conf.BillingExportS3Credential{AccessKeyID: "test", SecretAccessKey: "test"}}
	privateKey := generateBillingExportRSAKey(t)
	secret := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(privateKey)}))
	signer, err := loadBillingExportCloudFrontSignerWithClient(context.Background(), &billingExportSecretsManagerStub{
		output: &secretsmanager.GetSecretValueOutput{SecretString: &secret},
	})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 7, 31, 12, 0, 0, 0, time.UTC)
	signer.now = func() time.Time { return now }
	storage := newBillingExportS3StorageForTest(live.New(&live.Snapshot{Generation: 1, BillingExportS3: cfg}), signer)
	locator, _ := storage.CurrentLocator()
	result, expiresAt, err := storage.PresignGet(context.Background(), locator, "ws_1/report.xlsx", "账单.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result, "https://"+billingExportCloudFrontDomain+"/ws_1/report.xlsx?") {
		t.Fatalf("signed URL = %s", result)
	}
	if !expiresAt.Equal(now.Add(billingExportCloudFrontURLTTL)) {
		t.Fatalf("expires_at = %s", expiresAt)
	}
}

func TestBillingExportContentDispositionIsUTF8AndHeaderSafe(t *testing.T) {
	value := contentDisposition("账单 2026-06.xlsx\r\nX-Evil: yes")
	if strings.ContainsAny(value, "\r\n") {
		t.Fatalf("header contains newline: %q", value)
	}
	if !strings.Contains(value, "filename*=UTF-8''") || !strings.Contains(value, "%E8%B4%A6%E5%8D%95") {
		t.Fatalf("content disposition = %q", value)
	}
}
