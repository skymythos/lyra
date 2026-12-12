package biz

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
)

type systemConfigSecurityRepo struct {
	rows      []SystemConfig
	upsertKey string
	upserted  json.RawMessage
}

type roundTripSystemConfigRepo struct {
	row *SystemConfig
}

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

func TestSystemConfigReloadDoesNotAdvanceGenerationWhenSnapshotIsUnchanged(t *testing.T) {
	l := live.New(&live.Snapshot{Generation: 7})
	uc := NewSystemConfigUsecase(&systemConfigSecurityRepo{}, configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"), l)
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
		l)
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
		live.New(nil))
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

func TestSystemConfigRejectsRemovedProductFeatures(t *testing.T) {
	uc := NewSystemConfigUsecase(&systemConfigSecurityRepo{}, configcrypt.New(strings.Repeat("a", 64)), live.New(nil))
	for _, key := range []string{"stripe", "mail", "oauth", "rabbitmq", "billing_export_s3", "auth_rate_limits"} {
		if err := uc.Set(context.Background(), key, json.RawMessage(`{}`), nil); err == nil {
			t.Fatalf("removed config %q must be rejected", key)
		}
	}
}

func TestDeploymentConfigurationIsReadOnlyAndIgnoresRetainedDatabaseValues(t *testing.T) {
	bc := &conf.Bootstrap{
		Data: &conf.Data{
			LLMGateway:      &conf.LLMGateway{BaseURL: "http://file-gateway", APIKey: "file-key"},
			ModelCatalog:    &conf.ModelCatalog{BaseURL: "https://file-catalog.example", APIKey: "file-catalog-key"},
			GatewayInternal: &conf.GatewayInternal{BaseURL: "http://file-callback"},
		},
		Server: &conf.Server{PublicHTTP: &conf.HTTP{CORSAllowedOrigins: "https://file-console.example"}},
	}
	l := live.New(live.SnapshotFromBootstrap(bc))
	repo := &systemConfigSecurityRepo{}
	for _, key := range fileManagedConfigKeys {
		repo.rows = append(repo.rows, SystemConfig{Key: key, Value: json.RawMessage(`{"api_key":"database-secret","base_url":"https://database.example"}`)})
	}
	uc := NewSystemConfigUsecase(repo, configcrypt.New(strings.Repeat("a", 64)), l)
	for _, key := range fileManagedConfigKeys {
		if err := uc.Set(context.Background(), key, json.RawMessage(`{}`), nil); err == nil {
			t.Fatalf("%s is writable", key)
		}
		row, err := uc.GetMasked(context.Background(), key)
		if err != nil || row == nil || row.Source != "file" || !strings.Contains(string(row.Value), "file-") ||
			strings.Contains(string(row.Value), "file-key") || strings.Contains(string(row.Value), "file-catalog-key") ||
			strings.Contains(string(row.Value), "database") {
			t.Fatalf("%s has unexpected view: %+v, %v", key, row, err)
		}
	}
	generation, err := uc.Reload(context.Background(), bc)
	if err != nil || generation != 1 || l.Snapshot().GatewayInternalBaseURL != "http://file-callback" {
		t.Fatalf("reload let stored rows override deployment configuration: %d, %v", generation, err)
	}
	items, err := uc.List(context.Background())
	if err != nil || len(items) != len(fileManagedConfigKeys) {
		t.Fatalf("list duplicated deployment rows: %v, %v", items, err)
	}
}
