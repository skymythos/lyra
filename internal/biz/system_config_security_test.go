package biz

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
)

type systemConfigSecurityRepo struct {
	rows      []SystemConfig
	upsertKey string
	upserted  json.RawMessage
}

type systemConfigCacheStub struct {
	hydrateAllCalls int
	err             error
}

func (s *systemConfigCacheStub) HydrateAll(context.Context) (int, error) {
	s.hydrateAllCalls++
	return 3, s.err
}

type systemConfigCatalogStub struct {
	refreshCalls int
	err          error
}

type roundTripSystemConfigRepo struct {
	row *SystemConfig
}

func (s *systemConfigCatalogStub) Refresh(context.Context) error {
	s.refreshCalls++
	return s.err
}

var _ SystemConfigRepo = (*systemConfigSecurityRepo)(nil)
var _ SystemConfigRepo = (*roundTripSystemConfigRepo)(nil)
var _ APIKeyConfigHydrator = (*systemConfigCacheStub)(nil)
var _ CatalogSyncer = (*systemConfigCatalogStub)(nil)

func (r *systemConfigSecurityRepo) Get(context.Context, string) (*SystemConfig, error) {
	return nil, nil
}
func (r *systemConfigSecurityRepo) List(context.Context) ([]SystemConfig, error) { return r.rows, nil }

func (r *systemConfigSecurityRepo) Upsert(_ context.Context, key string, value json.RawMessage, _ *int64) error {
	r.upsertKey = key
	r.upserted = append(json.RawMessage(nil), value...)
	return nil
}

func (r *roundTripSystemConfigRepo) Get(_ context.Context, key string) (*SystemConfig, error) {
	if r.row == nil || r.row.Key != key {
		return nil, nil
	}
	return r.row, nil
}

func (r *roundTripSystemConfigRepo) List(context.Context) ([]SystemConfig, error) {
	if r.row == nil {
		return nil, nil
	}
	return []SystemConfig{*r.row}, nil
}

func (r *roundTripSystemConfigRepo) Upsert(_ context.Context, key string, value json.RawMessage, _ *int64) error {
	r.row = &SystemConfig{Key: key, Value: append(json.RawMessage(nil), value...)}
	return nil
}

func TestStripeSystemConfigProtectsFullAndThinWebhookSecrets(t *testing.T) {
	repo := &roundTripSystemConfigRepo{}
	uc := NewSystemConfigUsecase(
		repo,
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		live.New(nil),
		nil,
		nil,
		log.NewStdLogger(io.Discard),
	)
	raw := json.RawMessage(`{"base_url":"https://api.stripe.com","secret_key":"sk_test_123","publishable_key":"pk_test_123","webhook_secret":"whsec_full","thin_webhook_secret":"whsec_thin"}`)

	if err := uc.Set(context.Background(), SystemConfigKeyStripe, raw, nil); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	stored := string(repo.row.Value)
	if strings.Contains(stored, "sk_test_123") || strings.Contains(stored, "whsec_full") || strings.Contains(stored, "whsec_thin") {
		t.Fatalf("stored Stripe config contains plaintext secret: %s", stored)
	}

	masked, err := uc.GetMasked(context.Background(), SystemConfigKeyStripe)
	if err != nil {
		t.Fatalf("GetMasked() error = %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal(masked.Value, &got); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"secret_key", "webhook_secret", "thin_webhook_secret"} {
		if got[field] != configcrypt.MaskedValue {
			t.Fatalf("%s = %#v, want masked", field, got[field])
		}
	}

	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	stripe := uc.live.Snapshot().Stripe
	if stripe.WebhookSecret != "whsec_full" || stripe.ThinWebhookSecret != "whsec_thin" {
		t.Fatalf("reloaded webhook secrets do not match configured values")
	}

	update := json.RawMessage(`{"base_url":"https://api.stripe.com","secret_key":"***","publishable_key":"pk_test_123","webhook_secret":"","thin_webhook_secret":"whsec_thin_rotated"}`)
	if err := uc.Set(context.Background(), SystemConfigKeyStripe, update, nil); err != nil {
		t.Fatalf("Set() rotation error = %v", err)
	}
	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err != nil {
		t.Fatalf("Reload() rotation error = %v", err)
	}
	stripe = uc.live.Snapshot().Stripe
	if stripe.SecretKey != "sk_test_123" || stripe.WebhookSecret != "whsec_full" || stripe.ThinWebhookSecret != "whsec_thin_rotated" {
		t.Fatalf("independent Stripe secret rotation failed")
	}
}

func TestOAuthSystemConfigReloadsSeparateGoogleTokenURL(t *testing.T) {
	repo := &roundTripSystemConfigRepo{}
	uc := NewSystemConfigUsecase(
		repo,
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		live.New(nil),
		nil,
		nil,
		log.NewStdLogger(io.Discard),
	)
	raw := json.RawMessage(`{
		"frontend_base_url":"https://app.example.com",
		"state_ttl_minutes":10,
		"google":{
			"base_url":"https://accounts.google.com",
			"token_url":"https://oauth2.googleapis.com/token",
			"api_base_url":"https://www.googleapis.com",
			"client_id":"google-client",
			"client_secret":"google-secret",
			"redirect_url":"https://app.example.com/oauth/callback"
		}
	}`)

	if err := uc.Set(context.Background(), SystemConfigKeyOAuth, raw, nil); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if strings.Contains(string(repo.row.Value), "google-secret") {
		t.Fatal("stored OAuth config contains plaintext client secret")
	}
	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	google := uc.live.Snapshot().OAuth.Google
	if google == nil || google.TokenURL != "https://oauth2.googleapis.com/token" {
		t.Fatalf("reloaded Google OAuth config = %+v", google)
	}
	if google.ClientSecret != "google-secret" {
		t.Fatal("reloaded Google client secret does not match configured value")
	}
}

func TestSystemConfigReloadKeepsHealthySnapshotOnInvalidStripe(t *testing.T) {
	l := live.New(&live.Snapshot{Generation: 7, Stripe: conf.Stripe{SecretKey: "healthy", WebhookSecret: "whsec_healthy"}})
	repo := &systemConfigSecurityRepo{rows: []SystemConfig{{
		Key:   SystemConfigKeyStripe,
		Value: json.RawMessage(`{"base_url":"https://api.stripe.com","secret_key":"","webhook_secret":""}`),
	}}}
	uc := NewSystemConfigUsecase(repo, configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"), l, nil, nil, log.DefaultLogger)
	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err == nil {
		t.Fatal("Reload() expected validation error")
	}
	if got := l.Snapshot(); got.Generation != 7 || got.Stripe.SecretKey != "healthy" {
		t.Fatalf("healthy snapshot was replaced: %+v", got)
	}
}

func TestSystemConfigReloadDoesNotAdvanceGenerationWhenSnapshotIsUnchanged(t *testing.T) {
	l := live.New(&live.Snapshot{Generation: 7})
	uc := NewSystemConfigUsecase(&systemConfigSecurityRepo{}, configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"), l, nil, nil, log.DefaultLogger)
	generation, err := uc.Reload(context.Background(), &conf.Bootstrap{})
	if err != nil {
		t.Fatal(err)
	}
	if generation != 7 || l.Snapshot().Generation != 7 {
		t.Fatalf("unchanged reload advanced generation to %d", generation)
	}
}

func TestLoginAllowlistSystemConfigNormalizesAndReloadsEmails(t *testing.T) {
	repo := &systemConfigSecurityRepo{}
	l := live.New(nil)
	uc := NewSystemConfigUsecase(repo,
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		l, nil, nil, log.DefaultLogger)
	raw := json.RawMessage(`{"emails":[" Allowed@Example.com ","second@example.com","allowed@example.com"]}`)
	if err := uc.Set(context.Background(), SystemConfigKeyLoginAllowlist, raw, nil); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if got := string(repo.upserted); got != `{"emails":["allowed@example.com","second@example.com"]}` {
		t.Fatalf("stored login allowlist = %s", got)
	}
	repo.rows = []SystemConfig{{Key: repo.upsertKey, Value: repo.upserted}}
	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	got := l.Snapshot().LoginAllowlist.Emails
	if len(got) != 2 || got[0] != "allowed@example.com" || got[1] != "second@example.com" {
		t.Fatalf("reloaded emails = %#v", got)
	}
}

func TestLoginAllowlistSystemConfigRejectsMalformedValues(t *testing.T) {
	uc := NewSystemConfigUsecase(&systemConfigSecurityRepo{},
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		live.New(nil), nil, nil, log.DefaultLogger)
	cases := []json.RawMessage{
		json.RawMessage(`{}`),
		json.RawMessage(`{"emails":"user@example.com"}`),
		json.RawMessage(`{"emails":[1]}`),
		json.RawMessage(`{"emails":["not-an-email"]}`),
		json.RawMessage(`{"emails":[],"enabled":true}`),
	}
	for _, value := range cases {
		if err := uc.Set(context.Background(), SystemConfigKeyLoginAllowlist, value, nil); err == nil {
			t.Fatalf("Set() accepted malformed login allowlist: %s", value)
		}
	}
	if err := uc.Set(context.Background(), SystemConfigKeyLoginAllowlist, json.RawMessage(`{"emails":[]}`), nil); err != nil {
		t.Fatalf("empty allowlist must be valid and mean public access: %v", err)
	}
}

func TestLoginAllowlistDBOverlayRejectsMalformedValues(t *testing.T) {
	crypt := configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	cases := []json.RawMessage{
		json.RawMessage(`{}`),
		json.RawMessage(`{"enabled":true}`),
		json.RawMessage(`{"emails":[],"enabled":true}`),
		json.RawMessage(`{"emails":"user@example.com"}`),
	}
	for _, value := range cases {
		snap := &live.Snapshot{}
		err := ApplyDBOverlay(snap, []SystemConfig{{
			Key:   SystemConfigKeyLoginAllowlist,
			Value: value,
		}}, crypt)
		if err == nil {
			t.Fatalf("ApplyDBOverlay() accepted malformed login allowlist: %s", value)
		}
	}

	snap := &live.Snapshot{}
	if err := ApplyDBOverlay(snap, []SystemConfig{{
		Key:   SystemConfigKeyLoginAllowlist,
		Value: json.RawMessage(`{"emails":[]}`),
	}}, crypt); err != nil {
		t.Fatalf("explicit empty allowlist must remain valid: %v", err)
	}
}

func TestAuthRateLimitsSystemConfigValidatesAndReloads(t *testing.T) {
	repo := &systemConfigSecurityRepo{}
	l := live.New(nil)
	uc := NewSystemConfigUsecase(repo,
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		l, nil, nil, log.DefaultLogger)
	raw := json.RawMessage(`{"register_code":{"enabled":false,"email_limit":12,"ip_limit":34,"window_seconds":7200,"expires_in_seconds":1800}}`)
	if err := uc.Set(context.Background(), SystemConfigKeyAuthRateLimits, raw, nil); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	repo.rows = []SystemConfig{{Key: repo.upsertKey, Value: repo.upserted, Version: 9}}
	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	got := l.Snapshot().AuthRateLimits.RegisterCode
	if got.Enabled || got.EmailLimit != 12 || got.IPLimit != 34 || got.WindowSeconds != 7200 || got.ExpiresInSeconds != 1800 {
		t.Fatalf("reloaded auth rate limits = %#v", got)
	}
	if gotVersion := l.Snapshot().AuthRateLimitsVersion; gotVersion != 9 {
		t.Fatalf("reloaded auth rate limit version = %d, want 9", gotVersion)
	}
}

func TestAuthRateLimitsLegacyConfigDefaultsRegisterCodeTTL(t *testing.T) {
	snap := &live.Snapshot{}
	err := ApplyDBOverlay(snap, []SystemConfig{{
		Key:   SystemConfigKeyAuthRateLimits,
		Value: json.RawMessage(`{"register_code":{"enabled":true,"email_limit":5,"ip_limit":15,"window_seconds":3600}}`),
	}}, configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("legacy auth_rate_limits rejected: %v", err)
	}
	if got := snap.AuthRateLimits.RegisterCode.ExpiresInSeconds; got != 1800 {
		t.Fatalf("legacy register code TTL = %d, want 1800", got)
	}
}

func TestAuthRateLimitsSystemConfigRejectsMalformedValues(t *testing.T) {
	uc := NewSystemConfigUsecase(&systemConfigSecurityRepo{},
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		live.New(nil), nil, nil, log.DefaultLogger)
	cases := []json.RawMessage{
		json.RawMessage(`{}`),
		json.RawMessage(`{"register_code":{}}`),
		json.RawMessage(`{"register_code":{"enabled":"true","email_limit":5,"ip_limit":15,"window_seconds":3600}}`),
		json.RawMessage(`{"register_code":{"enabled":true,"email_limit":0,"ip_limit":15,"window_seconds":3600}}`),
		json.RawMessage(`{"register_code":{"enabled":true,"email_limit":5.5,"ip_limit":15,"window_seconds":3600}}`),
		json.RawMessage(`{"register_code":{"enabled":true,"email_limit":5,"ip_limit":15,"window_seconds":86401}}`),
		json.RawMessage(`{"register_code":{"enabled":true,"email_limit":5,"ip_limit":15,"window_seconds":3600,"expires_in_seconds":299}}`),
		json.RawMessage(`{"register_code":{"enabled":true,"email_limit":5,"ip_limit":15,"window_seconds":3600,"expires_in_seconds":3601}}`),
		json.RawMessage(`{"register_code":{"enabled":true,"email_limit":5,"ip_limit":15,"window_seconds":3600,"extra":1}}`),
		json.RawMessage(`{"register_code":{"enabled":true,"email_limit":5,"ip_limit":15,"window_seconds":3600},"extra":true}`),
	}
	for _, value := range cases {
		if err := uc.Set(context.Background(), SystemConfigKeyAuthRateLimits, value, nil); err == nil {
			t.Fatalf("Set() accepted malformed auth rate limits: %s", value)
		}
	}
}

func TestWebSecuritySystemConfigValidatesNormalizesAndReloads(t *testing.T) {
	repo := &systemConfigSecurityRepo{}
	l := live.New(nil)
	uc := NewSystemConfigUsecase(repo,
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		l, nil, nil, log.DefaultLogger)
	raw := json.RawMessage(`{"allowed_origins":[" https://App.Example.com:000443 ","http://LOCALHOST:00080","http://localhost:05173","https://[0:0:0:0:0:0:0:1]:443"]}`)
	if err := uc.Set(context.Background(), SystemConfigKeyWebSecurity, raw, nil); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	repo.rows = []SystemConfig{{Key: repo.upsertKey, Value: repo.upserted, Version: 7}}
	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	want := []string{"https://app.example.com", "http://localhost", "http://localhost:5173", "https://[::1]"}
	got := l.Snapshot().WebSecurity.AllowedOrigins
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("allowed origins = %#v, want %#v", got, want)
	}
}

func TestWebSecuritySystemConfigRejectsUnsafeOrigins(t *testing.T) {
	uc := NewSystemConfigUsecase(&systemConfigSecurityRepo{},
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		live.New(nil), nil, nil, log.DefaultLogger)
	cases := []json.RawMessage{
		json.RawMessage(`{}`),
		json.RawMessage(`{"allowed_origins":[]}`),
		json.RawMessage(`{"allowed_origins":"https://app.example.com"}`),
		json.RawMessage(`{"allowed_origins":["*"]}`),
		json.RawMessage(`{"allowed_origins":["null"]}`),
		json.RawMessage(`{"allowed_origins":["ftp://app.example.com"]}`),
		json.RawMessage(`{"allowed_origins":["https://user@app.example.com"]}`),
		json.RawMessage(`{"allowed_origins":["https://app.example.com/path"]}`),
		json.RawMessage(`{"allowed_origins":["https://app.example.com?q=1"]}`),
		json.RawMessage(`{"allowed_origins":["https://app.example.com#fragment"]}`),
		json.RawMessage(`{"allowed_origins":["https://éxample.com"]}`),
		json.RawMessage(`{"allowed_origins":["https://%65xample.com"]}`),
		json.RawMessage(`{"allowed_origins":["http://127.1"]}`),
		json.RawMessage(`{"allowed_origins":["http://2130706433"]}`),
		json.RawMessage(`{"allowed_origins":["http://[::ffff:192.0.2.1]"]}`),
		json.RawMessage(`{"allowed_origins":["https://app.example.com","https://app.example.com"]}`),
		json.RawMessage(`{"allowed_origins":["https://app.example.com"],"extra":true}`),
	}
	for _, value := range cases {
		if err := uc.Set(context.Background(), SystemConfigKeyWebSecurity, value, nil); err == nil {
			t.Fatalf("Set() accepted unsafe web security config: %s", value)
		}
	}
}

func TestSystemConfigSetRejectsPrivateModelCatalog(t *testing.T) {
	uc := NewSystemConfigUsecase(&systemConfigSecurityRepo{}, configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"), live.New(nil), nil, nil, log.DefaultLogger)
	err := uc.Set(context.Background(), SystemConfigKeyModelCatalog,
		json.RawMessage(`{"base_url":"https://127.0.0.1:8443","api_key":"secret"}`), nil)
	if err == nil {
		t.Fatal("Set() expected private URL validation error")
	}
}

func TestModelCatalogSystemConfigAcceptsHTTPIPv4Literal(t *testing.T) {
	repo := &systemConfigSecurityRepo{}
	uc := NewSystemConfigUsecase(
		repo,
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		live.New(nil),
		nil,
		nil,
		log.NewStdLogger(io.Discard),
	)
	if err := uc.Set(context.Background(), SystemConfigKeyModelCatalog,
		json.RawMessage(`{"base_url":"http://35.74.1.245:80","api_key":"catalog-secret"}`), nil); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	repo.rows = []SystemConfig{{Key: repo.upsertKey, Value: repo.upserted}}
	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	if got := uc.live.Snapshot().ModelCatalog.BaseURL; got != "http://35.74.1.245:80" {
		t.Fatalf("reloaded base_url = %q", got)
	}
}

func TestModelCatalogConfigPreservesEncryptedKeyWhenURLChanges(t *testing.T) {
	repo := &roundTripSystemConfigRepo{}
	uc := NewSystemConfigUsecase(
		repo,
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		live.New(nil),
		nil,
		nil,
		log.NewStdLogger(io.Discard),
	)
	if err := uc.Set(context.Background(), SystemConfigKeyModelCatalog,
		json.RawMessage(`{"base_url":"https://1.1.1.1/v1","api_key":"catalog-secret"}`), nil); err != nil {
		t.Fatalf("initial Set() error = %v", err)
	}
	if err := uc.Set(context.Background(), SystemConfigKeyModelCatalog,
		json.RawMessage(`{"base_url":"http://35.74.1.245:80","api_key":"***"}`), nil); err != nil {
		t.Fatalf("URL change Set() error = %v", err)
	}
	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	got := uc.live.Snapshot().ModelCatalog
	if got.BaseURL != "http://35.74.1.245:80" || got.APIKey != "catalog-secret" {
		t.Fatalf("reloaded model catalog = %#v, want changed URL with preserved key", got)
	}
}

func TestModelCatalogConfigRejectsRetiredAllowedHostsField(t *testing.T) {
	err := validateSystemConfigMap(
		SystemConfigKeyModelCatalog,
		map[string]any{
			"base_url":      "https://1.1.1.1",
			"api_key":       "secret",
			"allowed_hosts": "1.1.1.1",
		},
	)
	if err == nil {
		t.Fatal("validateSystemConfigMap() accepted retired allowed_hosts")
	}
}

func TestModelCatalogConfigRejectsNonBooleanTextOutputAssumption(t *testing.T) {
	err := validateSystemConfigMap(
		SystemConfigKeyModelCatalog,
		map[string]any{
			"base_url":                        "https://1.1.1.1",
			"api_key":                         "secret",
			"assume_text_output_when_missing": "true",
		},
	)
	if err == nil {
		t.Fatal("validateSystemConfigMap() error = nil, want non-boolean rejection")
	}
}

func TestLLMGatewaySystemConfigEncryptsExternalAPIKeyAndReloadsIt(t *testing.T) {
	repo := &systemConfigSecurityRepo{}
	crypt := configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	l := live.New(nil)
	uc := NewSystemConfigUsecase(repo, crypt, l, nil, nil, log.DefaultLogger)
	raw := json.RawMessage(`{"base_url":"https://1.1.1.1","api_key":"upstream-secret","environment":"dev"}`)
	if err := uc.Set(context.Background(), SystemConfigKeyLLMGateway, raw, nil); err != nil {
		t.Fatal(err)
	}
	if containsJSONSecret(repo.upserted, "upstream-secret") || strings.Contains(string(repo.upserted), "gateway_token") {
		t.Fatalf("llm_gateway stored the wrong credential shape: %s", repo.upserted)
	}
	repo.rows = []SystemConfig{{Key: repo.upsertKey, Value: repo.upserted}}
	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err != nil {
		t.Fatal(err)
	}
	got := l.Snapshot().LLMGateway
	if got.BaseURL != "https://1.1.1.1" || got.APIKey != "upstream-secret" || got.Environment != "dev" {
		t.Fatalf("reloaded llm_gateway = %+v", got)
	}
}

func TestLLMGatewaySystemConfigAcceptsHTTPHostname(t *testing.T) {
	repo := &systemConfigSecurityRepo{}
	l := live.New(nil)
	uc := NewSystemConfigUsecase(
		repo,
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		l,
		nil,
		nil,
		log.NewStdLogger(io.Discard),
	)
	raw := json.RawMessage(`{"base_url":"http://llm-gateway.apigo-oversea-test.svc.cluster.local:8080","api_key":"upstream-secret","environment":"dev"}`)
	if err := uc.Set(context.Background(), SystemConfigKeyLLMGateway, raw, nil); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	repo.rows = []SystemConfig{{Key: repo.upsertKey, Value: repo.upserted}}
	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	if got := l.Snapshot().LLMGateway.BaseURL; got != "http://llm-gateway.apigo-oversea-test.svc.cluster.local:8080" {
		t.Fatalf("reloaded base_url = %q", got)
	}
}

func TestLLMGatewaySystemConfigRejectsLegacyCallbackTokenField(t *testing.T) {
	uc := NewSystemConfigUsecase(&systemConfigSecurityRepo{}, configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"), live.New(nil), nil, nil, log.DefaultLogger)
	err := uc.Set(context.Background(), SystemConfigKeyLLMGateway,
		json.RawMessage(`{"base_url":"https://1.1.1.1","api_key":"upstream-secret","gateway_token":"must-not-be-stored"}`), nil)
	if err == nil {
		t.Fatal("Set() accepted legacy gateway_token in operator configuration")
	}
}

func TestGatewayInternalSystemConfigReloadsOnlyBaseURL(t *testing.T) {
	repo := &systemConfigSecurityRepo{}
	l := live.New(&live.Snapshot{GatewayInternalBaseURL: "http://gateway.bootstrap.svc.cluster.local:8080"})
	uc := NewSystemConfigUsecase(
		repo,
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		l,
		nil,
		nil,
		log.NewStdLogger(io.Discard),
	)
	raw := json.RawMessage(`{"base_url":"http://gateway.runtime.svc.cluster.local:8080"}`)
	if err := uc.Set(context.Background(), SystemConfigKeyGatewayInternal, raw, nil); err != nil {
		t.Fatalf("Set() error = %v", err)
	}
	if strings.Contains(string(repo.upserted), "callback_token") {
		t.Fatalf("gateway_internal stored deployment-owned callback token: %s", repo.upserted)
	}
	repo.rows = []SystemConfig{{Key: repo.upsertKey, Value: repo.upserted}}
	bootstrap := &conf.Bootstrap{Data: &conf.Data{GatewayInternal: &conf.GatewayInternal{
		BaseURL:       "http://gateway.bootstrap.svc.cluster.local:8080",
		CallbackToken: "deployment-secret",
	}}}
	if _, err := uc.Reload(context.Background(), bootstrap); err != nil {
		t.Fatalf("Reload() error = %v", err)
	}
	if got := l.Snapshot().GatewayInternalBaseURL; got != "http://gateway.runtime.svc.cluster.local:8080" {
		t.Fatalf("GatewayInternalBaseURL = %q", got)
	}
	if bootstrap.Data.GatewayInternal.CallbackToken != "deployment-secret" {
		t.Fatal("reload changed deployment-owned callback token")
	}
}

func TestGatewayInternalSystemConfigRejectsNonOriginURL(t *testing.T) {
	uc := NewSystemConfigUsecase(&systemConfigSecurityRepo{}, configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"), live.New(nil), nil, nil, log.DefaultLogger)
	for _, value := range []string{
		`{"base_url":"http://gateway.svc.cluster.local:8080/v1"}`,
		`{"base_url":"http://user:pass@gateway.svc.cluster.local:8080"}`,
		`{"base_url":"file:///tmp/gateway.sock"}`,
		`{"base_url":"http://gateway.svc.cluster.local:8080","callback_token":"must-not-be-stored"}`,
	} {
		if err := uc.Set(context.Background(), SystemConfigKeyGatewayInternal, json.RawMessage(value), nil); err == nil {
			t.Fatalf("Set(%s) error = nil, want rejection", value)
		}
	}
}

func TestLLMGatewayReloadRehydratesEveryAPIKeySnapshot(t *testing.T) {
	cache := &systemConfigCacheStub{}
	catalog := &systemConfigCatalogStub{}
	l := live.New(&live.Snapshot{Generation: 7, LLMGateway: conf.LLMGateway{
		BaseURL: "https://old.example.com", APIKey: "old-secret",
	}})
	repo := &systemConfigSecurityRepo{rows: []SystemConfig{{
		Key:   SystemConfigKeyLLMGateway,
		Value: json.RawMessage(`{"base_url":"https://1.1.1.1","api_key":"new-secret","environment":"dev"}`),
	}}}
	uc := NewSystemConfigUsecase(repo, configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"), l, cache, catalog, log.DefaultLogger)

	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err != nil {
		t.Fatal(err)
	}
	if cache.hydrateAllCalls != 1 {
		t.Fatalf("HydrateAll() calls = %d, want 1", cache.hydrateAllCalls)
	}
	if catalog.refreshCalls != 0 {
		t.Fatalf("catalog Refresh() calls = %d, want 0 for inference-only config", catalog.refreshCalls)
	}
}

func TestLLMGatewayReloadReturnsCacheRefreshFailure(t *testing.T) {
	cache := &systemConfigCacheStub{err: context.DeadlineExceeded}
	catalog := &systemConfigCatalogStub{}
	l := live.New(&live.Snapshot{LLMGateway: conf.LLMGateway{BaseURL: "https://old.example.com", APIKey: "old"}})
	repo := &systemConfigSecurityRepo{rows: []SystemConfig{{Key: SystemConfigKeyLLMGateway, Value: json.RawMessage(`{"base_url":"https://1.1.1.1","api_key":"new"}`)}}}
	uc := NewSystemConfigUsecase(repo, configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"), l, cache, catalog, log.DefaultLogger)
	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err == nil {
		t.Fatal("Reload error = nil, want API key cache refresh failure")
	}
	cache.err = nil
	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err != nil {
		t.Fatalf("retry Reload error = %v", err)
	}
	if cache.hydrateAllCalls != 2 || catalog.refreshCalls != 0 {
		t.Fatalf("reconciliation calls = hydrate:%d catalog:%d, want 2/0", cache.hydrateAllCalls, catalog.refreshCalls)
	}
}

func TestModelCatalogReloadRefreshesCatalogBeforeAPIKeySnapshots(t *testing.T) {
	cache := &systemConfigCacheStub{}
	catalog := &systemConfigCatalogStub{}
	l := live.New(&live.Snapshot{ModelCatalog: conf.ModelCatalog{
		BaseURL: "https://old.example.com", APIKey: "old",
	}})
	repo := &systemConfigSecurityRepo{rows: []SystemConfig{{Key: SystemConfigKeyModelCatalog, Value: json.RawMessage(`{"base_url":"https://1.1.1.1","api_key":"new","allowed_hosts":"retired.example.com","refresh_interval":"1m","assume_text_output_when_missing":false}`)}}}
	uc := NewSystemConfigUsecase(repo, configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"), l, cache, catalog, log.DefaultLogger)
	bootstrap := &conf.Bootstrap{Data: &conf.Data{ModelCatalog: &conf.ModelCatalog{}}}
	if _, err := uc.Reload(context.Background(), bootstrap); err != nil {
		t.Fatal(err)
	}
	if catalog.refreshCalls != 1 || cache.hydrateAllCalls != 1 {
		t.Fatalf("calls = catalog:%d hydrate:%d, want 1/1", catalog.refreshCalls, cache.hydrateAllCalls)
	}
	if got := l.Snapshot().ModelCatalog.AssumeTextOutputWhenMissing; got == nil || *got {
		t.Fatalf("assume_text_output_when_missing = %v, want explicit false in live snapshot", got)
	}
}

func TestModelCatalogReloadInheritsBootstrapTextOutputAssumptionWhenOmitted(t *testing.T) {
	enabled := true
	bootstrap := &conf.Bootstrap{Data: &conf.Data{ModelCatalog: &conf.ModelCatalog{
		AssumeTextOutputWhenMissing: &enabled,
	}}}
	l := live.New(live.SnapshotFromBootstrap(bootstrap))
	repo := &systemConfigSecurityRepo{rows: []SystemConfig{{
		Key:   SystemConfigKeyModelCatalog,
		Value: json.RawMessage(`{"base_url":"https://1.1.1.1","api_key":"new","refresh_interval":"1m"}`),
	}}}
	uc := NewSystemConfigUsecase(
		repo,
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		l,
		nil,
		nil,
		log.DefaultLogger,
	)

	if _, err := uc.Reload(context.Background(), bootstrap); err != nil {
		t.Fatal(err)
	}
	if got := l.Snapshot().ModelCatalog.AssumeTextOutputWhenMissing; got == nil || !*got {
		t.Fatalf("assume_text_output_when_missing = %v, want inherited bootstrap true", got)
	}
}

func TestModelCatalogReloadRetriesCatalogWithoutBlockingSnapshotHydration(t *testing.T) {
	cache := &systemConfigCacheStub{}
	catalog := &systemConfigCatalogStub{err: context.DeadlineExceeded}
	l := live.New(&live.Snapshot{ModelCatalog: conf.ModelCatalog{
		BaseURL: "https://old.example.com", APIKey: "old",
	}})
	repo := &systemConfigSecurityRepo{rows: []SystemConfig{{Key: SystemConfigKeyModelCatalog, Value: json.RawMessage(`{"base_url":"https://1.1.1.1","api_key":"new","refresh_interval":"1m"}`)}}}
	uc := NewSystemConfigUsecase(repo, configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"), l, cache, catalog, log.DefaultLogger)
	bootstrap := &conf.Bootstrap{Data: &conf.Data{ModelCatalog: &conf.ModelCatalog{}}}
	if _, err := uc.Reload(context.Background(), bootstrap); err == nil {
		t.Fatal("Reload error = nil, want catalog refresh failure")
	}
	if catalog.refreshCalls != 1 || cache.hydrateAllCalls != 1 {
		t.Fatalf("calls = catalog:%d hydrate:%d, want 1/1", catalog.refreshCalls, cache.hydrateAllCalls)
	}
	catalog.err = nil
	if _, err := uc.Reload(context.Background(), bootstrap); err != nil {
		t.Fatalf("retry Reload error = %v", err)
	}
	if catalog.refreshCalls != 2 || cache.hydrateAllCalls != 2 {
		t.Fatalf("retry calls = catalog:%d hydrate:%d, want 2/2", catalog.refreshCalls, cache.hydrateAllCalls)
	}
}

func TestBillingExportS3SystemConfigEncryptsAndReloadsStaticCredentials(t *testing.T) {
	repo := &systemConfigSecurityRepo{}
	crypt := configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	l := live.New(nil)
	uc := NewSystemConfigUsecase(repo, crypt, l, nil, nil, log.DefaultLogger)
	raw := json.RawMessage(`{
		"enabled":true,"bucket":"exports","region":"us-east-1","prefix":"billing-exports",
		"endpoint_url":"http://ministack:4566","presign_endpoint_url":"http://s3.localhost",
		"force_path_style":true,"presign_ttl_minutes":15,"download_url_mode":"s3_presign","credential_mode":"static",
		"credentials":{"access_key_id":"test-key","secret_access_key":"test-secret","session_token":""}
	}`)
	if err := uc.Set(context.Background(), SystemConfigKeyBillingExportS3, raw, nil); err != nil {
		t.Fatal(err)
	}
	if repo.upsertKey != SystemConfigKeyBillingExportS3 || string(repo.upserted) == "" {
		t.Fatalf("upsert = %q %s", repo.upsertKey, repo.upserted)
	}
	if string(repo.upserted) == string(raw) || containsJSONSecret(repo.upserted, "test-secret") {
		t.Fatalf("static credential was stored in plaintext: %s", repo.upserted)
	}
	repo.rows = []SystemConfig{{Key: repo.upsertKey, Value: repo.upserted}}
	if _, err := uc.Reload(context.Background(), &conf.Bootstrap{}); err != nil {
		t.Fatal(err)
	}
	got := l.Snapshot().BillingExportS3
	if !got.Enabled || got.Credentials == nil || got.Credentials.SecretAccessKey != "test-secret" ||
		got.PresignEndpointURL != "http://s3.localhost" || got.DownloadURLMode != conf.BillingExportDownloadURLModeS3Presign {
		t.Fatalf("reloaded config = %+v", got)
	}
}

func TestBillingExportS3SystemConfigRejectsUnknownDownloadURLMode(t *testing.T) {
	uc := NewSystemConfigUsecase(
		&systemConfigSecurityRepo{},
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		live.New(nil),
		nil,
		nil,
		log.DefaultLogger,
	)
	raw := json.RawMessage(`{
		"enabled":true,"bucket":"exports","region":"ap-northeast-1","prefix":"billing-exports",
		"download_url_mode":"direct","credential_mode":"default_chain"
	}`)
	if err := uc.Set(context.Background(), SystemConfigKeyBillingExportS3, raw, nil); err == nil {
		t.Fatal("unknown download_url_mode accepted")
	}
}

func TestBillingExportS3SystemConfigRequiresPresignSettingsInS3Mode(t *testing.T) {
	uc := NewSystemConfigUsecase(
		&systemConfigSecurityRepo{},
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		live.New(nil),
		nil,
		nil,
		log.DefaultLogger,
	)
	raw := json.RawMessage(`{
		"enabled":true,"bucket":"exports","region":"us-east-1","prefix":"billing-exports",
		"endpoint_url":"http://ministack:4566","force_path_style":true,
		"download_url_mode":"s3_presign","credential_mode":"default_chain"
	}`)
	if err := uc.Set(context.Background(), SystemConfigKeyBillingExportS3, raw, nil); err == nil {
		t.Fatal("s3_presign without browser endpoint or TTL accepted")
	}
}

func TestBillingExportS3SystemConfigAcceptsCloudFrontDownloadWithoutLegacyPresignFields(t *testing.T) {
	repo := &systemConfigSecurityRepo{}
	uc := NewSystemConfigUsecase(
		repo,
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		live.New(nil),
		nil,
		nil,
		log.DefaultLogger,
	)
	raw := json.RawMessage(`{
		"enabled":true,"bucket":"exports","region":"ap-northeast-1","prefix":"billing-exports",
		"endpoint_url":"http://ministack:4566","force_path_style":true,"credential_mode":"static",
		"credentials":{"access_key_id":"test-key","secret_access_key":"test-secret"}
	}`)
	if err := uc.Set(context.Background(), SystemConfigKeyBillingExportS3, raw, nil); err != nil {
		t.Fatal(err)
	}
}

func TestBillingExportS3DisabledRowStillRequiresHistoricalAccessConfig(t *testing.T) {
	uc := NewSystemConfigUsecase(&systemConfigSecurityRepo{}, configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"), live.New(nil), nil, nil, log.DefaultLogger)
	if err := uc.Set(context.Background(), SystemConfigKeyBillingExportS3, json.RawMessage(`{"enabled":false}`), nil); err == nil {
		t.Fatal("disabled config without historical access settings accepted")
	}
}

func containsJSONSecret(value json.RawMessage, secret string) bool {
	return strings.Contains(string(value), secret)
}
