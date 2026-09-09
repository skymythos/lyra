package data

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

const xlsxContentType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

type billingExportS3Clients struct {
	bucket          string
	prefix          string
	downloadURLMode string
	ttl             time.Duration
	client          *s3.Client
	presigner       *s3.PresignClient
}

type BillingExportS3Storage struct {
	live *live.Live

	cloudFrontMu     sync.Mutex
	cloudFrontSigner *billingExportCloudFrontSigner
	cloudFrontLoader func(context.Context) (*billingExportCloudFrontSigner, error)

	mu  sync.Mutex
	key string
	set *billingExportS3Clients
}

var _ biz.BillingExportStorage = (*BillingExportS3Storage)(nil)

func NewBillingExportS3Storage(l *live.Live) (*BillingExportS3Storage, error) {
	return newBillingExportS3StorageAtStartup(l, loadBillingExportCloudFrontSigner)
}

func newBillingExportS3StorageAtStartup(l *live.Live, loader func(context.Context) (*billingExportCloudFrontSigner, error)) (*BillingExportS3Storage, error) {
	if loader == nil {
		return nil, fmt.Errorf("billing export CloudFront signer loader is nil")
	}
	storage := &BillingExportS3Storage{live: l, cloudFrontLoader: loader}
	if l != nil {
		snapshot := l.Snapshot()
		if snapshot != nil && snapshot.BillingExportS3.Enabled &&
			strings.TrimSpace(snapshot.BillingExportS3.DownloadURLMode) == conf.BillingExportDownloadURLModeCloudFront {
			if _, err := storage.loadCloudFrontSigner(context.Background()); err != nil {
				return nil, err
			}
		}
	}
	return storage, nil
}

func (s *BillingExportS3Storage) loadCloudFrontSigner(ctx context.Context) (*billingExportCloudFrontSigner, error) {
	if s == nil {
		return nil, fmt.Errorf("billing export CloudFront signer is unavailable")
	}
	s.cloudFrontMu.Lock()
	defer s.cloudFrontMu.Unlock()
	if s.cloudFrontSigner != nil {
		return s.cloudFrontSigner, nil
	}
	if s.cloudFrontLoader == nil {
		return nil, fmt.Errorf("billing export CloudFront signer loader is unavailable")
	}
	loadCtx, cancel := context.WithTimeout(ctx, billingExportCloudFrontLoadTimeout)
	defer cancel()
	signer, err := s.cloudFrontLoader(loadCtx)
	if err != nil {
		return nil, err
	}
	if signer == nil {
		return nil, fmt.Errorf("billing export CloudFront signer loader returned nil")
	}
	s.cloudFrontSigner = signer
	return signer, nil
}

func (s *BillingExportS3Storage) CurrentLocator() (*biz.BillingExportStorageLocator, error) {
	if s == nil || s.live == nil || s.live.Snapshot() == nil {
		return nil, nil
	}
	cfg := s.live.Snapshot().BillingExportS3
	if !cfg.Enabled {
		return nil, nil
	}
	return &biz.BillingExportStorageLocator{
		Bucket: strings.TrimSpace(cfg.Bucket), Region: strings.TrimSpace(cfg.Region),
		Prefix:             strings.Trim(strings.TrimSpace(cfg.Prefix), "/"),
		EndpointURL:        strings.TrimRight(strings.TrimSpace(cfg.EndpointURL), "/"),
		PresignEndpointURL: strings.TrimRight(strings.TrimSpace(cfg.PresignEndpointURL), "/"),
		ForcePathStyle:     cfg.ForcePathStyle,
	}, nil
}

func (s *BillingExportS3Storage) clients(ctx context.Context, locator *biz.BillingExportStorageLocator) (*billingExportS3Clients, error) {
	if s == nil || s.live == nil || locator == nil {
		return nil, fmt.Errorf("billing export S3 is not configured")
	}
	snapshot := s.live.Snapshot()
	if snapshot == nil {
		return nil, fmt.Errorf("billing export S3 is not configured")
	}
	encoded, _ := json.Marshal(locator)
	cacheKey := fmt.Sprintf("%d:%s", snapshot.Generation, encoded)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.key == cacheKey && s.set != nil {
		return s.set, nil
	}
	built, err := buildBillingExportS3Clients(ctx, snapshot.BillingExportS3, locator)
	if err != nil {
		return nil, err
	}
	s.key, s.set = cacheKey, built
	return built, nil
}

func buildBillingExportS3Clients(ctx context.Context, cfg conf.BillingExportS3, locator *biz.BillingExportStorageLocator) (*billingExportS3Clients, error) {
	if strings.TrimSpace(locator.Bucket) == "" || strings.TrimSpace(locator.Region) == "" {
		return nil, fmt.Errorf("billing export S3 requires bucket and region")
	}
	loadOptions := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(locator.Region)}
	if strings.TrimSpace(cfg.CredentialMode) == "static" {
		if cfg.Credentials == nil {
			return nil, fmt.Errorf("billing export S3 static credentials are missing")
		}
		loadOptions = append(loadOptions, awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			cfg.Credentials.AccessKeyID, cfg.Credentials.SecretAccessKey, cfg.Credentials.SessionToken,
		)))
	}
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, loadOptions...)
	if err != nil {
		return nil, fmt.Errorf("load AWS config for billing exports: %w", err)
	}
	newClient := func(endpoint string) *s3.Client {
		return s3.NewFromConfig(awsCfg, func(options *s3.Options) {
			options.UsePathStyle = locator.ForcePathStyle
			if endpoint != "" {
				options.BaseEndpoint = aws.String(endpoint)
			}
		})
	}
	operationClient := newClient(locator.EndpointURL)
	presignClient := operationClient
	if locator.PresignEndpointURL != "" && locator.PresignEndpointURL != locator.EndpointURL {
		presignClient = newClient(locator.PresignEndpointURL)
	}
	return &billingExportS3Clients{
		bucket: locator.Bucket, prefix: strings.Trim(locator.Prefix, "/"),
		downloadURLMode: cfg.EffectiveDownloadURLMode(),
		ttl:             time.Duration(cfg.PresignTTLMinutes) * time.Minute,
		client:          operationClient,
		presigner:       s3.NewPresignClient(presignClient),
	}, nil
}

func (s *BillingExportS3Storage) Available(ctx context.Context, locator *biz.BillingExportStorageLocator) error {
	clients, err := s.clients(ctx, locator)
	if err != nil {
		return err
	}
	_, err = clients.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(clients.bucket)})
	return err
}

func billingExportS3Key(prefix, objectKey string) string {
	return strings.TrimPrefix(path.Join(prefix, strings.TrimPrefix(objectKey, "/")), "/")
}

func billingExportCloudFrontKey(prefix, storageKey string) (string, error) {
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	storageKey = strings.TrimPrefix(storageKey, "/")
	cloudFrontKey, ok := strings.CutPrefix(storageKey, prefix+"/")
	if !ok || cloudFrontKey == "" {
		return "", fmt.Errorf("billing export object is outside the CloudFront origin prefix")
	}
	return cloudFrontKey, nil
}

func (s *BillingExportS3Storage) Put(ctx context.Context, locator *biz.BillingExportStorageLocator, objectKey, fileName string, content []byte, sha string) error {
	clients, err := s.clients(ctx, locator)
	if err != nil {
		return err
	}
	disposition := contentDisposition(fileName)
	_, err = clients.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(clients.bucket), Key: aws.String(billingExportS3Key(clients.prefix, objectKey)), Body: bytes.NewReader(content),
		ServerSideEncryption: types.ServerSideEncryptionAes256,
		ContentType:          aws.String(xlsxContentType), ContentDisposition: aws.String(disposition),
		Metadata: map[string]string{"sha256": sha},
	})
	return err
}

func (s *BillingExportS3Storage) PresignGet(ctx context.Context, locator *biz.BillingExportStorageLocator, objectKey, fileName string) (string, time.Time, error) {
	clients, err := s.clients(ctx, locator)
	if err != nil {
		return "", time.Time{}, err
	}
	key := billingExportS3Key(clients.prefix, objectKey)
	if _, err := clients.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(clients.bucket), Key: aws.String(key)}); err != nil {
		return "", time.Time{}, err
	}
	if clients.downloadURLMode == conf.BillingExportDownloadURLModeS3Presign {
		disposition := contentDisposition(fileName)
		result, err := clients.presigner.PresignGetObject(ctx, &s3.GetObjectInput{
			Bucket: aws.String(clients.bucket), Key: aws.String(key),
			ResponseContentType: aws.String(xlsxContentType), ResponseContentDisposition: aws.String(disposition),
		}, s3.WithPresignExpires(clients.ttl))
		if err != nil {
			return "", time.Time{}, err
		}
		return result.URL, time.Now().UTC().Add(clients.ttl), nil
	}
	signer, err := s.loadCloudFrontSigner(ctx)
	if err != nil {
		return "", time.Time{}, err
	}
	cloudFrontKey, err := billingExportCloudFrontKey(clients.prefix, key)
	if err != nil {
		return "", time.Time{}, err
	}
	return signer.Sign(cloudFrontKey)
}

func contentDisposition(fileName string) string {
	clean := strings.NewReplacer("\r", "", "\n", "", `"`, "").Replace(path.Base(fileName))
	return fmt.Sprintf("attachment; filename=\"billing-export.xlsx\"; filename*=UTF-8''%s", url.PathEscape(clean))
}

func (s *BillingExportS3Storage) Delete(ctx context.Context, locator *biz.BillingExportStorageLocator, objectKey string) error {
	clients, err := s.clients(ctx, locator)
	if err != nil {
		return err
	}
	_, err = clients.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(clients.bucket), Key: aws.String(billingExportS3Key(clients.prefix, objectKey))})
	return err
}
