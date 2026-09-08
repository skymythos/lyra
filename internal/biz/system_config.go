package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/outboundurl"
)

// Well-known config keys stored in system_configs. Any other key set via the
// admin API is rejected — this keeps the schema-less jsonb column typed.
const (
	SystemConfigKeyStripe          = "stripe"
	SystemConfigKeyMail            = "mail"
	SystemConfigKeyOAuth           = "oauth"
	SystemConfigKeyLLMGateway      = "llm_gateway"
	SystemConfigKeyGatewayInternal = "gateway_internal"
	SystemConfigKeyModelCatalog    = "model_catalog"
	SystemConfigKeyChat            = "chat"
	SystemConfigKeyRabbitMQ        = "rabbitmq"
	SystemConfigKeyBillingExportS3 = "billing_export_s3"
	SystemConfigKeyLoginAllowlist  = "login_allowlist"
	SystemConfigKeyAuthRateLimits  = "auth_rate_limits"
	SystemConfigKeyWebSecurity     = "web_security"
)

// WellKnownConfigKeys is the exhaustive allow-list.
var WellKnownConfigKeys = []string{
	SystemConfigKeyStripe,
	SystemConfigKeyMail,
	SystemConfigKeyOAuth,
	SystemConfigKeyLLMGateway,
	SystemConfigKeyGatewayInternal,
	SystemConfigKeyModelCatalog,
	SystemConfigKeyChat,
	SystemConfigKeyBillingExportS3,
	SystemConfigKeyLoginAllowlist,
	SystemConfigKeyAuthRateLimits,
	SystemConfigKeyWebSecurity,
	SystemConfigKeyWebSearch,
}

// sensitiveFieldPaths per config key. Encrypted at set-time, masked on read.
// Paths use dot notation matching the JSON blob.
var sensitiveFieldPaths = map[string][]string{
	SystemConfigKeyStripe: {"secret_key", "webhook_secret", "thin_webhook_secret"},
	SystemConfigKeyMail: {
		"smtp.password",
		"postmark.server_token",
	},
	SystemConfigKeyOAuth: {
		"google.client_secret",
		"github.client_secret",
	},
	SystemConfigKeyLLMGateway:   {"api_key"},
	SystemConfigKeyModelCatalog: {"api_key"},
	SystemConfigKeyRabbitMQ:     {"accounts.consumer.username", "accounts.consumer.password"},
	SystemConfigKeyBillingExportS3: {
		"credentials.access_key_id",
		"credentials.secret_access_key",
		"credentials.session_token",
	},
	SystemConfigKeyWebSearch: {
		"providers.firecrawl.api_key",
		"providers.exa.api_key",
		"providers.perplexity.api_key",
		"providers.aliyun_websearch.api_key",
	},
}

// SystemConfig is one row from system_configs.
type SystemConfig struct {
	Key       string
	Value     json.RawMessage
	UpdatedAt time.Time
	Version   int
}

// SystemConfigRepo is the persistence port.
type SystemConfigRepo interface {
	Get(ctx context.Context, key string) (*SystemConfig, error)
	List(ctx context.Context) ([]SystemConfig, error)
	Upsert(ctx context.Context, key string, value json.RawMessage, updatedBy *int64) error
}

// APIKeyConfigHydrator is the narrow runtime refresh needed after the unified
// upstream changes.
type APIKeyConfigHydrator interface {
	HydrateAll(context.Context) (int, error)
}

// SystemConfigUsecase administers system-wide integration credentials and
// rebuilds the runtime live snapshot on demand.
type SystemConfigUsecase struct {
	repo              SystemConfigRepo
	crypt             *configcrypt.Manager
	live              *live.Live
	cache             APIKeyConfigHydrator
	catalog           CatalogSyncer
	log               *log.Helper
	reloadMu          sync.Mutex
	llmGatewayDirty   bool
	modelCatalogDirty bool
}

// NewSystemConfigUsecase constructs the usecase.
func NewSystemConfigUsecase(repo SystemConfigRepo, crypt *configcrypt.Manager, l *live.Live, cache APIKeyConfigHydrator, catalog CatalogSyncer, logger log.Logger) *SystemConfigUsecase {
	return &SystemConfigUsecase{repo: repo, crypt: crypt, live: l, cache: cache, catalog: catalog, log: log.NewHelper(logger)}
}

// Set validates the key, encrypts sensitive fields, and upserts. Sensitive
// paths that are missing or empty in the input are preserved from the
// currently-stored row — this lets an operator update non-secret fields
// (e.g. Stripe base_url) via the admin UI without re-entering credentials the
// UI could never show back to them (GetMasked replaces sensitive values with
// "***"). An empty first-time install has no existing row, so nothing is
// copied — the operator must provide secrets on the first Set for that key.
func (uc *SystemConfigUsecase) Set(ctx context.Context, key string, value json.RawMessage, updatedBy *int64) error {
	if !isWellKnown(key) {
		return apierr.New(apierr.ValidationFailed, "unknown config key: "+key)
	}
	if len(value) == 0 || string(value) == "null" {
		return apierr.New(apierr.ValidationFailed, "value is required")
	}
	var m map[string]any
	if err := json.Unmarshal(value, &m); err != nil {
		return apierr.New(apierr.ValidationFailed, "value must be a JSON object").WithCause(err)
	}
	// Merge unchanged sensitive fields from the existing row. A path is
	// "unchanged" when it's absent from m or its leaf is an empty string; in
	// both cases we copy the already-encrypted value from the existing row and
	// exclude the path from the fresh-encryption pass below.
	preserved := map[string]bool{}
	if existing, gerr := uc.repo.Get(ctx, key); gerr == nil && existing != nil && len(existing.Value) > 0 {
		var em map[string]any
		if err := json.Unmarshal(existing.Value, &em); err == nil {
			for _, path := range sensitiveFieldPaths[key] {
				if !isPathEmpty(m, path) {
					continue
				}
				v, ok := readPath(em, path)
				if !ok {
					continue
				}
				writePath(m, path, v)
				preserved[path] = true
			}
		}
	}
	if err := validateSystemConfigMap(key, m); err != nil {
		return err
	}
	if err := transformFieldsExcept(m, sensitiveFieldPaths[key], preserved, uc.crypt.Encrypt); err != nil {
		return apierr.New(apierr.InternalError, "encrypt sensitive fields").WithCause(err)
	}
	out, err := json.Marshal(m)
	if err != nil {
		return apierr.New(apierr.InternalError, "marshal").WithCause(err)
	}
	if err := uc.repo.Upsert(ctx, key, out, updatedBy); err != nil {
		return err
	}
	return nil
}

// GetMasked returns the current stored value with sensitive fields replaced
// by "***". Non-sensitive fields (base_url, from_email, etc.) come back
// plaintext so operators can eyeball config without exposing secrets.
func (uc *SystemConfigUsecase) GetMasked(ctx context.Context, key string) (*SystemConfig, error) {
	if !isWellKnown(key) {
		return nil, apierr.New(apierr.ValidationFailed, "unknown config key: "+key)
	}
	row, err := uc.repo.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, nil
	}
	masked, err := maskValue(row.Value, sensitiveFieldPaths[key])
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "mask").WithCause(err)
	}
	return &SystemConfig{Key: row.Key, Value: masked, UpdatedAt: row.UpdatedAt, Version: row.Version}, nil
}

// List returns every config in masked form.
func (uc *SystemConfigUsecase) List(ctx context.Context) ([]SystemConfig, error) {
	rows, err := uc.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SystemConfig, 0, len(rows))
	for i := range rows {
		masked, err := maskValue(rows[i].Value, sensitiveFieldPaths[rows[i].Key])
		if err != nil {
			continue
		}
		out = append(out, SystemConfig{Key: rows[i].Key, Value: masked, UpdatedAt: rows[i].UpdatedAt, Version: rows[i].Version})
	}
	return out, nil
}

// Reload reads every well-known row, decrypts sensitive fields, and swaps the
// live snapshot with a fresh Snapshot built from bootstrap (fallback) merged
// with DB values. Returns the new generation number.
func (uc *SystemConfigUsecase) Reload(ctx context.Context, bootstrap *conf.Bootstrap) (int64, error) {
	uc.reloadMu.Lock()
	defer uc.reloadMu.Unlock()
	snap := live.SnapshotFromBootstrap(bootstrap)
	rows, err := uc.repo.List(ctx)
	if err != nil {
		return 0, err
	}
	if err := ApplyDBOverlay(snap, rows, uc.crypt); err != nil {
		return 0, err
	}
	current := uc.live.Snapshot()
	sameSnapshot := sameSystemConfigSnapshot(current, snap)
	if sameSnapshot && !uc.llmGatewayDirty && !uc.modelCatalogDirty {
		return current.Generation, nil
	}
	generation := current.Generation
	if !sameSnapshot {
		llmGatewayChanged := current == nil || !reflect.DeepEqual(current.LLMGateway, snap.LLMGateway)
		modelCatalogChanged := current == nil || !reflect.DeepEqual(current.ModelCatalog, snap.ModelCatalog)
		generation = uc.live.Swap(snap)
		if llmGatewayChanged {
			uc.llmGatewayDirty = true
		}
		if modelCatalogChanged {
			uc.modelCatalogDirty = true
		}
	}
	var catalogRefreshErr error
	if uc.modelCatalogDirty && uc.catalog != nil {
		catalogRefreshErr = uc.catalog.Refresh(ctx)
	}
	if uc.llmGatewayDirty || uc.modelCatalogDirty {
		if uc.cache != nil {
			if _, err := uc.cache.HydrateAll(ctx); err != nil {
				return generation, fmt.Errorf("refresh API key gateway snapshots: %w", err)
			}
		}
		uc.llmGatewayDirty = false
		if catalogRefreshErr == nil {
			uc.modelCatalogDirty = false
		}
	}
	if catalogRefreshErr != nil {
		return generation, fmt.Errorf("refresh model catalog: %w", catalogRefreshErr)
	}
	return generation, nil
}

func sameSystemConfigSnapshot(left, right *live.Snapshot) bool {
	if left == nil || right == nil {
		return left == right
	}
	l, r := *left, *right
	l.Generation, r.Generation = 0, 0
	return reflect.DeepEqual(l, r)
}

// SystemConfigReloadWorker makes DB-backed runtime config converge across all
// Platform replicas. The admin webhook remains the fast path; polling is the
// reliable path when a Service request reaches only one pod.
type SystemConfigReloadWorker struct {
	uc        *SystemConfigUsecase
	webSearch *WebSearchRegistryUsecase
	bootstrap *conf.Bootstrap
	log       *log.Helper
	interval  time.Duration
	stop      chan struct{}
	done      chan struct{}
}

func NewSystemConfigReloadWorker(uc *SystemConfigUsecase, webSearch *WebSearchRegistryUsecase, bootstrap *conf.Bootstrap, logger log.Logger) *SystemConfigReloadWorker {
	return &SystemConfigReloadWorker{uc: uc, webSearch: webSearch, bootstrap: bootstrap, log: log.NewHelper(logger), interval: 30 * time.Second, stop: make(chan struct{}), done: make(chan struct{})}
}

func (w *SystemConfigReloadWorker) Start(ctx context.Context) error {
	if w.webSearch != nil {
		if _, err := w.webSearch.RefreshProjection(ctx); err != nil {
			return fmt.Errorf("initial websearch registry projection: %w", err)
		}
	}
	go func() {
		defer close(w.done)
		ticker := time.NewTicker(w.interval)
		defer ticker.Stop()
		for {
			select {
			case <-w.stop:
				return
			case <-ticker.C:
				if _, err := w.uc.Reload(context.Background(), w.bootstrap); err != nil {
					w.log.Warnw("msg", "system_config_periodic_reload", "err", err)
				}
				if w.webSearch != nil {
					if _, err := w.webSearch.RefreshProjection(context.Background()); err != nil {
						w.log.Warnw("msg", "websearch_registry_periodic_projection", "err", err)
					}
				}
			}
		}
	}()
	return nil
}

func (w *SystemConfigReloadWorker) Stop(ctx context.Context) error {
	close(w.stop)
	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ApplyDBOverlay overwrites snap's sub-trees with DB rows for each well-known
// key present in rows. Sensitive fields are decrypted via crypt. Exported so
// the pre-composition bootstrap path in main.go can reuse the same logic.
func ApplyDBOverlay(snap *live.Snapshot, rows []SystemConfig, crypt *configcrypt.Manager) error {
	for _, r := range rows {
		if !isWellKnown(r.Key) {
			continue
		}
		if len(r.Value) == 0 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(r.Value, &m); err != nil {
			return fmt.Errorf("system_config %s: unmarshal: %w", r.Key, err)
		}
		if err := transformFields(m, sensitiveFieldPaths[r.Key], crypt.Decrypt); err != nil {
			return fmt.Errorf("system_config %s: decrypt: %w", r.Key, err)
		}
		plain, err := json.Marshal(m)
		if err != nil {
			return fmt.Errorf("system_config %s: remarshal: %w", r.Key, err)
		}
		switch r.Key {
		case SystemConfigKeyStripe:
			var v conf.Stripe
			if err := json.Unmarshal(plain, &v); err != nil {
				return fmt.Errorf("stripe decode: %w", err)
			}
			if strings.TrimSpace(v.SecretKey) == "" || strings.TrimSpace(v.WebhookSecret) == "" {
				return fmt.Errorf("stripe config requires secret_key and webhook_secret")
			}
			if v.BaseURL != "" {
				if _, err := outboundurl.ValidatePublicHTTPS(v.BaseURL); err != nil {
					return fmt.Errorf("stripe base_url: %w", err)
				}
			}
			snap.Stripe = v
		case SystemConfigKeyMail:
			var v conf.Mail
			if err := json.Unmarshal(plain, &v); err != nil {
				return fmt.Errorf("mail decode: %w", err)
			}
			snap.Mail = v
		case SystemConfigKeyOAuth:
			var v conf.OAuth
			if err := json.Unmarshal(plain, &v); err != nil {
				return fmt.Errorf("oauth decode: %w", err)
			}
			snap.OAuth = v
		case SystemConfigKeyLLMGateway:
			var v conf.LLMGateway
			if err := json.Unmarshal(plain, &v); err != nil {
				return fmt.Errorf("llm_gateway decode: %w", err)
			}
			if strings.TrimSpace(v.APIKey) == "" {
				return fmt.Errorf("llm_gateway api_key is required")
			}
			if _, err := outboundurl.ValidateGatewayBaseURL(v.BaseURL); err != nil {
				return fmt.Errorf("llm_gateway base_url: %w", err)
			}
			snap.LLMGateway = v
		case SystemConfigKeyGatewayInternal:
			var v struct {
				BaseURL string `json:"base_url"`
			}
			if err := json.Unmarshal(plain, &v); err != nil {
				return fmt.Errorf("gateway_internal decode: %w", err)
			}
			if err := validateGatewayInternalBaseURL(v.BaseURL); err != nil {
				return fmt.Errorf("gateway_internal base_url: %w", err)
			}
			snap.GatewayInternalBaseURL = strings.TrimRight(strings.TrimSpace(v.BaseURL), "/")
		case SystemConfigKeyModelCatalog:
			assumeTextOutputWhenMissing := snap.ModelCatalog.AssumeTextOutputWhenMissing
			var v conf.ModelCatalog
			if err := json.Unmarshal(plain, &v); err != nil {
				return fmt.Errorf("model_catalog decode: %w", err)
			}
			if strings.TrimSpace(v.APIKey) == "" {
				return fmt.Errorf("model_catalog api_key is required")
			}
			if _, err := outboundurl.ValidateModelCatalogBaseURL(v.BaseURL); err != nil {
				return fmt.Errorf("model_catalog base_url: %w", err)
			}
			if v.AssumeTextOutputWhenMissing == nil {
				v.AssumeTextOutputWhenMissing = assumeTextOutputWhenMissing
			}
			snap.ModelCatalog = v
		case SystemConfigKeyChat:
			if err := validateSystemConfigMap(SystemConfigKeyChat, m); err != nil {
				return fmt.Errorf("chat validation: %w", err)
			}
			var v conf.Chat
			if err := json.Unmarshal(plain, &v); err != nil {
				return fmt.Errorf("chat decode: %w", err)
			}
			v.DefaultModelSlug = strings.TrimSpace(v.DefaultModelSlug)
			snap.Chat = v
		case SystemConfigKeyBillingExportS3:
			var v conf.BillingExportS3
			if err := json.Unmarshal(plain, &v); err != nil {
				return fmt.Errorf("billing_export_s3 decode: %w", err)
			}
			if err := validateBillingExportS3(v); err != nil {
				return fmt.Errorf("billing_export_s3: %w", err)
			}
			snap.BillingExportS3 = v
		case SystemConfigKeyLoginAllowlist:
			if err := validateSystemConfigMap(SystemConfigKeyLoginAllowlist, m); err != nil {
				return fmt.Errorf("login_allowlist validation: %w", err)
			}
			var v conf.LoginAllowlist
			if err := json.Unmarshal(plain, &v); err != nil {
				return fmt.Errorf("login_allowlist decode: %w", err)
			}
			normalized, err := validateAndNormalizeLoginEmails(v.Emails)
			if err != nil {
				return fmt.Errorf("login_allowlist: %w", err)
			}
			v.Emails = normalized
			snap.LoginAllowlist = v
		case SystemConfigKeyAuthRateLimits:
			if err := validateSystemConfigMap(SystemConfigKeyAuthRateLimits, m); err != nil {
				return fmt.Errorf("auth_rate_limits validation: %w", err)
			}
			var v conf.AuthRateLimits
			if err := json.Unmarshal(plain, &v); err != nil {
				return fmt.Errorf("auth_rate_limits decode: %w", err)
			}
			snap.AuthRateLimits = conf.NormalizeAuthRateLimits(v)
			snap.AuthRateLimitsVersion = r.Version
		case SystemConfigKeyWebSecurity:
			if err := validateSystemConfigMap(SystemConfigKeyWebSecurity, m); err != nil {
				return fmt.Errorf("web_security validation: %w", err)
			}
			origins, ok := m["allowed_origins"].([]string)
			if !ok {
				return fmt.Errorf("web_security allowed_origins normalization failed")
			}
			snap.WebSecurity = conf.WebSecurity{AllowedOrigins: append([]string(nil), origins...)}
		case SystemConfigKeyWebSearch:
			if err := validateSystemConfigMap(SystemConfigKeyWebSearch, m); err != nil {
				return fmt.Errorf("web_search validation: %w", err)
			}
		}
	}
	return nil
}

// ApplyStartupDBOverlay loads Admin-managed system_configs.rabbitmq before
// Explicit composition constructs the billing consumer. Changes require a restart.
func ApplyStartupDBOverlay(bootstrap *conf.Bootstrap, rows []SystemConfig, crypt *configcrypt.Manager) error {
	if bootstrap == nil {
		return fmt.Errorf("bootstrap is nil")
	}
	bootstrap.Normalize()
	for _, row := range rows {
		if row.Key != SystemConfigKeyRabbitMQ || len(row.Value) == 0 {
			continue
		}
		var fields map[string]any
		if err := json.Unmarshal(row.Value, &fields); err != nil {
			return fmt.Errorf("system_config %s: unmarshal: %w", row.Key, err)
		}
		if err := transformFields(fields, sensitiveFieldPaths[row.Key], crypt.Decrypt); err != nil {
			return fmt.Errorf("system_config %s: decrypt: %w", row.Key, err)
		}
		plain, err := json.Marshal(fields)
		if err != nil {
			return fmt.Errorf("system_config %s: remarshal: %w", row.Key, err)
		}
		var stored struct {
			EndpointURL string `json:"endpoint_url"`
			VHost       string `json:"vhost"`
			Accounts    struct {
				Consumer struct {
					Username string `json:"username"`
					Password string `json:"password"`
				} `json:"consumer"`
			} `json:"accounts"`
		}
		if err := json.Unmarshal(plain, &stored); err != nil {
			return fmt.Errorf("rabbitmq decode: %w", err)
		}
		endpoint, err := url.Parse(strings.TrimSpace(stored.EndpointURL))
		if err != nil || endpoint.Scheme != "amqps" || endpoint.Hostname() == "" ||
			(endpoint.Port() != "" && endpoint.Port() != "5671") ||
			endpoint.RawQuery != "" || endpoint.Fragment != "" ||
			(strings.TrimSpace(stored.VHost) == "" || strings.ContainsAny(stored.VHost, "\x00\r\n")) ||
			strings.TrimSpace(stored.Accounts.Consumer.Username) == "" ||
			stored.Accounts.Consumer.Password == "" {
			return fmt.Errorf("rabbitmq: invalid AMQPS endpoint, vhost or consumer credentials")
		}
		endpoint.User = url.UserPassword(stored.Accounts.Consumer.Username, stored.Accounts.Consumer.Password)
		endpoint.Path = "/" + strings.TrimSpace(stored.VHost)
		cfg := conf.BillingFinalizedRabbitMQ{
			Enabled:               true,
			URL:                   endpoint.String(),
			Queue:                 "billing.finalized",
			Prefetch:              100,
			ReconnectInitialDelay: "1s",
			ReconnectMaxDelay:     "30s",
		}
		if _, err := cfg.ConnectionURL(); err != nil {
			return fmt.Errorf("rabbitmq: %w", err)
		}
		*bootstrap.Data.BillingFinalizedRabbitMQ = cfg
	}
	return nil
}

func validateSystemConfigMap(key string, m map[string]any) error {
	required := func(path string) error {
		v, ok := readPath(m, path)
		if !ok || strings.TrimSpace(fmt.Sprint(v)) == "" || v == configcrypt.MaskedValue {
			return apierr.New(apierr.ValidationFailed, path+" is required")
		}
		return nil
	}
	publicBaseURL := func() error {
		v, ok := readPath(m, "base_url")
		if !ok || strings.TrimSpace(fmt.Sprint(v)) == "" {
			return apierr.New(apierr.ValidationFailed, "base_url is required")
		}
		if _, err := outboundurl.ValidatePublicHTTPS(fmt.Sprint(v)); err != nil {
			return apierr.New(apierr.ValidationFailed, "base_url is not an allowed public HTTPS origin").WithCause(err)
		}
		return nil
	}
	switch key {
	case SystemConfigKeyStripe:
		if err := required("secret_key"); err != nil {
			return err
		}
		if err := required("webhook_secret"); err != nil {
			return err
		}
		if v, ok := readPath(m, "base_url"); ok && strings.TrimSpace(fmt.Sprint(v)) != "" {
			return publicBaseURL()
		}
	case SystemConfigKeyModelCatalog:
		if _, legacy := m["allowed_hosts"]; legacy {
			return apierr.New(apierr.ValidationFailed, "allowed_hosts is no longer supported")
		}
		if err := required("api_key"); err != nil {
			return err
		}
		if raw, exists := m["assume_text_output_when_missing"]; exists {
			if _, ok := raw.(bool); !ok {
				return apierr.New(apierr.ValidationFailed, "assume_text_output_when_missing must be a boolean")
			}
		}
		v, _ := readPath(m, "base_url")
		if _, err := outboundurl.ValidateModelCatalogBaseURL(fmt.Sprint(v)); err != nil {
			return apierr.New(apierr.ValidationFailed, "base_url must use HTTPS for a hostname or HTTP(S) for a unicast IPv4 address").WithCause(err)
		}
		return nil
	case SystemConfigKeyChat:
		if len(m) != 1 {
			return apierr.New(apierr.ValidationFailed, "chat only accepts the default_model_slug field")
		}
		raw, exists := m["default_model_slug"]
		value, ok := raw.(string)
		if !exists || !ok || strings.TrimSpace(value) == "" {
			return apierr.New(apierr.ValidationFailed, "default_model_slug is required")
		}
		if len(value) > 255 || strings.ContainsAny(value, "\x00\r\n") {
			return apierr.New(apierr.ValidationFailed, "default_model_slug is invalid")
		}
		m["default_model_slug"] = strings.TrimSpace(value)
		return nil
	case SystemConfigKeyLLMGateway:
		if _, legacy := m["gateway_token"]; legacy {
			return apierr.New(apierr.ValidationFailed, "gateway_token is infrastructure-owned; use api_key for the external LLM Gateway")
		}
		if err := required("api_key"); err != nil {
			return err
		}
		v, _ := readPath(m, "base_url")
		if _, err := outboundurl.ValidateGatewayBaseURL(fmt.Sprint(v)); err != nil {
			return apierr.New(apierr.ValidationFailed, "base_url must be an HTTP(S) origin with a valid hostname or unicast IPv4 address").WithCause(err)
		}
		return nil
	case SystemConfigKeyGatewayInternal:
		if len(m) != 1 {
			return apierr.New(apierr.ValidationFailed, "gateway_internal only supports base_url")
		}
		v, ok := m["base_url"]
		if !ok {
			return apierr.New(apierr.ValidationFailed, "base_url is required")
		}
		if err := validateGatewayInternalBaseURL(fmt.Sprint(v)); err != nil {
			return apierr.New(apierr.ValidationFailed, "base_url must be an HTTP(S) origin without credentials, path, query, or fragment").WithCause(err)
		}
		return nil
	case SystemConfigKeyBillingExportS3:
		plain, err := json.Marshal(m)
		if err != nil {
			return apierr.New(apierr.ValidationFailed, "invalid billing export S3 config").WithCause(err)
		}
		var v conf.BillingExportS3
		if err := json.Unmarshal(plain, &v); err != nil {
			return apierr.New(apierr.ValidationFailed, "invalid billing export S3 config").WithCause(err)
		}
		if err := validateBillingExportS3(v); err != nil {
			return apierr.New(apierr.ValidationFailed, err.Error()).WithCause(err)
		}
	case SystemConfigKeyLoginAllowlist:
		if len(m) != 1 {
			return apierr.New(apierr.ValidationFailed, "login_allowlist only accepts the emails field")
		}
		raw, exists := m["emails"]
		if !exists {
			return apierr.New(apierr.ValidationFailed, "emails is required")
		}
		items, ok := raw.([]any)
		if !ok {
			return apierr.New(apierr.ValidationFailed, "emails must be an array of strings")
		}
		emails := make([]string, 0, len(items))
		for _, item := range items {
			email, ok := item.(string)
			if !ok {
				return apierr.New(apierr.ValidationFailed, "emails must contain only strings")
			}
			emails = append(emails, email)
		}
		normalized, err := validateAndNormalizeLoginEmails(emails)
		if err != nil {
			return apierr.New(apierr.ValidationFailed, err.Error()).WithCause(err)
		}
		m["emails"] = normalized
	case SystemConfigKeyAuthRateLimits:
		if len(m) != 1 {
			return apierr.New(apierr.ValidationFailed, "auth_rate_limits only accepts the register_code field")
		}
		rawRule, exists := m["register_code"]
		if !exists {
			return apierr.New(apierr.ValidationFailed, "register_code is required")
		}
		rule, ok := rawRule.(map[string]any)
		if !ok {
			return apierr.New(apierr.ValidationFailed, "register_code must be an object")
		}
		allowed := map[string]struct{}{
			"enabled": {}, "email_limit": {}, "ip_limit": {}, "window_seconds": {}, "expires_in_seconds": {},
		}
		if len(rule) < 4 || len(rule) > len(allowed) {
			return apierr.New(apierr.ValidationFailed, "register_code requires enabled, email_limit, ip_limit and window_seconds")
		}
		for field := range rule {
			if _, known := allowed[field]; !known {
				return apierr.New(apierr.ValidationFailed, "unknown register_code field: "+field)
			}
		}
		if _, ok := rule["enabled"].(bool); !ok {
			return apierr.New(apierr.ValidationFailed, "register_code.enabled must be a boolean")
		}
		for _, field := range []string{"email_limit", "ip_limit", "window_seconds"} {
			value, ok := rule[field].(float64)
			if !ok || value != float64(int(value)) {
				return apierr.New(apierr.ValidationFailed, "register_code."+field+" must be an integer")
			}
			max := float64(1_000_000)
			if field == "window_seconds" {
				max = 86_400
			}
			if value < 1 || value > max {
				return apierr.New(apierr.ValidationFailed, "register_code."+field+" is out of range")
			}
		}
		if raw, exists := rule["expires_in_seconds"]; exists {
			value, ok := raw.(float64)
			if !ok || value != float64(int(value)) {
				return apierr.New(apierr.ValidationFailed, "register_code.expires_in_seconds must be an integer")
			}
			if value < 300 || value > 3600 {
				return apierr.New(apierr.ValidationFailed, "register_code.expires_in_seconds is out of range")
			}
		}
	case SystemConfigKeyWebSecurity:
		if len(m) != 1 {
			return apierr.New(apierr.ValidationFailed, "web_security only accepts the allowed_origins field")
		}
		raw, exists := m["allowed_origins"]
		if !exists {
			return apierr.New(apierr.ValidationFailed, "allowed_origins is required")
		}
		items, ok := raw.([]any)
		if !ok {
			return apierr.New(apierr.ValidationFailed, "allowed_origins must be an array of strings")
		}
		origins := make([]string, 0, len(items))
		for _, item := range items {
			origin, ok := item.(string)
			if !ok {
				return apierr.New(apierr.ValidationFailed, "allowed_origins must contain only strings")
			}
			origins = append(origins, origin)
		}
		normalized, err := validateAndNormalizeAllowedOrigins(origins)
		if err != nil {
			return apierr.New(apierr.ValidationFailed, err.Error()).WithCause(err)
		}
		m["allowed_origins"] = normalized
	case SystemConfigKeyWebSearch:
		if len(m) != 2 {
			return apierr.New(apierr.ValidationFailed, "web_search only accepts schema_version and providers")
		}
		providers, ok := m["providers"].(map[string]any)
		if !ok {
			return apierr.New(apierr.ValidationFailed, "web_search providers must be an object")
		}
		allowedProviderFields := map[string]struct{}{
			"enabled": {}, "base_url": {}, "api_key": {}, "timeout_ms": {}, "priority": {}, "engine_type": {},
		}
		for kind, rawProvider := range providers {
			provider, ok := rawProvider.(map[string]any)
			expectedFields := 5
			if kind == WebSearchProviderAliyunWebSearch {
				expectedFields = 6
			}
			if !ok || len(provider) != expectedFields {
				return apierr.New(apierr.ValidationFailed, "providers."+kind+" has unsupported or missing fields")
			}
			for field := range provider {
				if _, allowed := allowedProviderFields[field]; !allowed {
					return apierr.New(apierr.ValidationFailed, "unknown providers."+kind+" field: "+field)
				}
			}
		}
		raw, err := json.Marshal(m)
		if err != nil {
			return apierr.New(apierr.ValidationFailed, "invalid web_search config").WithCause(err)
		}
		var registry WebSearchRegistry
		if err := json.Unmarshal(raw, &registry); err != nil {
			return apierr.New(apierr.ValidationFailed, "invalid web_search config").WithCause(err)
		}
		normalized, err := normalizeWebSearchRegistry(registry)
		if err != nil {
			return apierr.New(apierr.ValidationFailed, err.Error()).WithCause(err)
		}
		normalizedRaw, err := json.Marshal(normalized)
		if err != nil {
			return apierr.New(apierr.InternalError, "marshal normalized web_search config").WithCause(err)
		}
		var normalizedMap map[string]any
		if err := json.Unmarshal(normalizedRaw, &normalizedMap); err != nil {
			return apierr.New(apierr.InternalError, "decode normalized web_search config").WithCause(err)
		}
		for key := range m {
			delete(m, key)
		}
		for key, value := range normalizedMap {
			m[key] = value
		}
	}
	return nil
}

func validateAndNormalizeAllowedOrigins(origins []string) ([]string, error) {
	if len(origins) == 0 {
		return nil, fmt.Errorf("allowed_origins must not be empty")
	}
	if len(origins) > 100 {
		return nil, fmt.Errorf("allowed_origins must contain at most 100 origins")
	}
	normalized := make([]string, 0, len(origins))
	seen := make(map[string]struct{}, len(origins))
	for _, raw := range origins {
		origin := strings.TrimSpace(raw)
		if origin == "" || origin == "*" || strings.EqualFold(origin, "null") {
			return nil, fmt.Errorf("allowed origin must be an exact http or https origin")
		}
		if len(origin) > 2048 || strings.ContainsAny(origin, "\x00\r\n") {
			return nil, fmt.Errorf("allowed origin is invalid")
		}
		u, err := url.Parse(origin)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
			u.User != nil || u.Opaque != "" || u.Path != "" || u.RawPath != "" ||
			u.RawQuery != "" || u.Fragment != "" || u.Hostname() == "" {
			return nil, fmt.Errorf("allowed origin must be scheme://host[:port] without credentials, path, query or fragment")
		}
		canonical, err := serializeASCIIOrigin(u)
		if err != nil {
			return nil, err
		}
		if _, duplicate := seen[canonical]; duplicate {
			return nil, fmt.Errorf("allowed_origins contains duplicate origin: %s", canonical)
		}
		seen[canonical] = struct{}{}
		normalized = append(normalized, canonical)
	}
	return normalized, nil
}

func serializeASCIIOrigin(u *url.URL) (string, error) {
	for _, b := range []byte(u.Host) {
		if b >= 0x80 {
			return "", fmt.Errorf("allowed origin host must use ASCII")
		}
	}
	if strings.Contains(u.Host, "%") {
		return "", fmt.Errorf("allowed origin host must not use percent encoding")
	}
	hostname := strings.ToLower(u.Hostname())
	if addr, err := netip.ParseAddr(hostname); err == nil {
		if addr.Is4In6() {
			return "", fmt.Errorf("allowed origin host must not use IPv4-mapped IPv6")
		}
		hostname = addr.String()
	} else if isLegacyNumericIPHost(hostname) {
		return "", fmt.Errorf("allowed origin host uses a legacy numeric IP format")
	}
	port := u.Port()
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("allowed origin port is invalid")
		}
		if (u.Scheme == "http" && n == 80) || (u.Scheme == "https" && n == 443) {
			port = ""
		} else {
			port = strconv.Itoa(n)
		}
	}
	authority := hostname
	if strings.Contains(hostname, ":") {
		authority = "[" + hostname + "]"
	}
	if port != "" {
		authority = net.JoinHostPort(hostname, port)
	}
	return u.Scheme + "://" + authority, nil
}

func isLegacyNumericIPHost(hostname string) bool {
	if hostname == "" {
		return false
	}
	for _, ch := range hostname {
		if (ch < '0' || ch > '9') && ch != '.' {
			return false
		}
	}
	return true
}

func validateGatewayInternalBaseURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("URL must be an absolute HTTP(S) origin")
	}
	if u.Path != "" && u.Path != "/" {
		return fmt.Errorf("URL must not contain a path")
	}
	if strings.HasSuffix(u.Host, ":") {
		return fmt.Errorf("URL must use a valid port")
	}
	return nil
}

func validateAndNormalizeLoginEmails(emails []string) ([]string, error) {
	for _, raw := range emails {
		email := NormalizeEmail(raw)
		if len(email) > 320 || !emailRe.MatchString(email) {
			return nil, fmt.Errorf("invalid allowlist email: %s", strings.TrimSpace(raw))
		}
	}
	return normalizeLoginAllowlist(emails), nil
}

func validateBillingExportS3(v conf.BillingExportS3) error {
	if strings.TrimSpace(v.Bucket) == "" || strings.TrimSpace(v.Region) == "" {
		return fmt.Errorf("bucket and region are required")
	}
	prefix := strings.TrimSpace(v.Prefix)
	if prefix == "" || strings.Contains(prefix, "..") || strings.ContainsAny(prefix, "\\\r\n\x00") {
		return fmt.Errorf("prefix must be a safe non-empty object prefix")
	}
	downloadURLMode := v.EffectiveDownloadURLMode()
	if downloadURLMode != conf.BillingExportDownloadURLModeCloudFront &&
		downloadURLMode != conf.BillingExportDownloadURLModeS3Presign {
		return fmt.Errorf("download_url_mode must be cloudfront or s3_presign")
	}
	if v.PresignTTLMinutes != 0 && (v.PresignTTLMinutes < 1 || v.PresignTTLMinutes > 10080) {
		return fmt.Errorf("presign_ttl_minutes must be between 1 and 10080")
	}
	if err := validateS3Endpoint(v.EndpointURL, "endpoint_url"); err != nil {
		return err
	}
	if err := validateS3Endpoint(v.PresignEndpointURL, "presign_endpoint_url"); err != nil {
		return err
	}
	if v.ForcePathStyle && strings.TrimSpace(v.EndpointURL) == "" {
		return fmt.Errorf("force_path_style requires a custom endpoint")
	}
	if downloadURLMode == conf.BillingExportDownloadURLModeS3Presign {
		if v.PresignTTLMinutes < 1 {
			return fmt.Errorf("presign_ttl_minutes is required in s3_presign mode")
		}
		if strings.TrimSpace(v.EndpointURL) != "" && strings.TrimSpace(v.PresignEndpointURL) == "" {
			return fmt.Errorf("presign_endpoint_url is required for a custom endpoint in s3_presign mode")
		}
	}
	mode := strings.TrimSpace(v.CredentialMode)
	if mode != "default_chain" && mode != "static" {
		return fmt.Errorf("credential_mode must be default_chain or static")
	}
	credentials := v.Credentials
	if mode == "static" {
		if credentials == nil || strings.TrimSpace(credentials.AccessKeyID) == "" || strings.TrimSpace(credentials.SecretAccessKey) == "" {
			return fmt.Errorf("static credentials require access_key_id and secret_access_key")
		}
	}
	return nil
}

func validateS3Endpoint(raw, field string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%s must be an absolute HTTP(S) origin", field)
	}
	if u.Path != "" && u.Path != "/" {
		return fmt.Errorf("%s must not contain a path", field)
	}
	return nil
}

func isWellKnown(key string) bool {
	for _, k := range WellKnownConfigKeys {
		if k == key {
			return true
		}
	}
	return false
}

// transformFields walks the JSON map by dot-path, applying fn to each string
// leaf. Missing paths are silently skipped; non-string leaves throw an error.
func transformFields(m map[string]any, paths []string, fn func(string) (string, error)) error {
	return transformFieldsExcept(m, paths, nil, fn)
}

// transformFieldsExcept behaves like transformFields but skips any path
// present in the `skip` set (used by Set to avoid re-encrypting ciphertext
// values that were just copied over from the existing row for "preserve
// unchanged secret" behavior).
func transformFieldsExcept(m map[string]any, paths []string, skip map[string]bool, fn func(string) (string, error)) error {
	for _, p := range paths {
		if skip[p] {
			continue
		}
		if err := transformOne(m, strings.Split(p, "."), fn); err != nil {
			return err
		}
	}
	return nil
}

// readPath resolves the leaf at dot-path in m. Returns (nil, false) when any
// segment is missing or a non-object appears mid-path.
func readPath(m map[string]any, path string) (any, bool) {
	parts := strings.Split(path, ".")
	cur := m
	for i, p := range parts {
		if i == len(parts)-1 {
			v, ok := cur[p]
			return v, ok
		}
		next, ok := cur[p].(map[string]any)
		if !ok || next == nil {
			return nil, false
		}
		cur = next
	}
	return nil, false
}

// writePath sets the leaf at dot-path in m, creating intermediate objects as
// needed. Overwrites a non-object mid-path.
func writePath(m map[string]any, path string, v any) {
	parts := strings.Split(path, ".")
	cur := m
	for i, p := range parts {
		if i == len(parts)-1 {
			cur[p] = v
			return
		}
		next, ok := cur[p].(map[string]any)
		if !ok {
			next = map[string]any{}
			cur[p] = next
		}
		cur = next
	}
}

// isPathEmpty reports whether the leaf at path is missing, nil, or the empty
// string. Non-string leaves count as "not empty" (they'll fall through to
// transformFields, which errors on non-string sensitive leaves).
func isPathEmpty(m map[string]any, path string) bool {
	v, ok := readPath(m, path)
	if !ok || v == nil {
		return true
	}
	s, isStr := v.(string)
	if !isStr {
		return false
	}
	return s == "" || s == configcrypt.MaskedValue
}

func transformOne(m map[string]any, parts []string, fn func(string) (string, error)) error {
	if len(parts) == 0 || m == nil {
		return nil
	}
	head, rest := parts[0], parts[1:]
	if len(rest) == 0 {
		raw, ok := m[head]
		if !ok || raw == nil {
			return nil
		}
		s, ok := raw.(string)
		if !ok {
			return fmt.Errorf("field %s is not a string", head)
		}
		if s == "" {
			return nil
		}
		out, err := fn(s)
		if err != nil {
			return err
		}
		m[head] = out
		return nil
	}
	next, ok := m[head].(map[string]any)
	if !ok || next == nil {
		return nil
	}
	return transformOne(next, rest, fn)
}

// maskValue returns a fresh JSON blob with sensitive fields set to
// configcrypt.MaskedValue. Non-sensitive fields pass through untouched.
func maskValue(value json.RawMessage, paths []string) (json.RawMessage, error) {
	if len(value) == 0 {
		return value, nil
	}
	var m map[string]any
	if err := json.Unmarshal(value, &m); err != nil {
		return nil, err
	}
	for _, p := range paths {
		_ = transformOne(m, strings.Split(p, "."), func(_ string) (string, error) {
			return configcrypt.MaskedValue, nil
		})
	}
	return json.Marshal(m)
}

// Sentinel errors.
var (
	// ErrConfigNotFound is returned when GetMasked's key isn't in DB (allows
	// the service layer to translate to 404 without confusion with app errors).
	ErrConfigNotFound = errors.New("system config not found")
)
