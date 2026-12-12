package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
)

// Well-known config keys exposed by the internal administration API.
const (
	SystemConfigKeyLLMGateway      = "llm_gateway"
	SystemConfigKeyGatewayInternal = "gateway_internal"
	SystemConfigKeyModelCatalog    = "model_catalog"
	SystemConfigKeyChat            = "chat"
	SystemConfigKeyLoginAllowlist  = "login_allowlist"
	SystemConfigKeyWebSecurity     = "web_security"
)

// WellKnownConfigKeys is the exhaustive allow-list.
var WellKnownConfigKeys = []string{
	SystemConfigKeyLLMGateway,
	SystemConfigKeyGatewayInternal,
	SystemConfigKeyModelCatalog,
	SystemConfigKeyChat,
	SystemConfigKeyLoginAllowlist,
	SystemConfigKeyWebSecurity,
	SystemConfigKeyWebSearch,
}

// sensitiveFieldPaths per config key. Encrypted at set-time, masked on read.
// Paths use dot notation matching the JSON blob.
var sensitiveFieldPaths = map[string][]string{
	SystemConfigKeyWebSearch: {
		"providers.firecrawl.api_key",
		"providers.exa.api_key",
		"providers.perplexity.api_key",
		"providers.aliyun_websearch.api_key",
	},
}

// SystemConfig represents a file-managed setting or a stored policy row.
type SystemConfig struct {
	Key       string
	Value     json.RawMessage
	UpdatedAt time.Time
	Version   int
	Source    string
}

// SystemConfigRepo is the persistence port.
type SystemConfigRepo interface {
	Get(ctx context.Context, key string) (*SystemConfig, error)
	List(ctx context.Context) ([]SystemConfig, error)
	Upsert(ctx context.Context, key string, value json.RawMessage, updatedBy *int64) error
}

// SystemConfigUsecase manages online business policy.
type SystemConfigUsecase struct {
	repo     SystemConfigRepo
	crypt    *configcrypt.Manager
	live     *live.Live
	reloadMu sync.Mutex
}

func NewSystemConfigUsecase(repo SystemConfigRepo, crypt *configcrypt.Manager, l *live.Live) *SystemConfigUsecase {
	return &SystemConfigUsecase{repo: repo, crypt: crypt, live: l}
}

var fileManagedConfigKeys = []string{
	SystemConfigKeyLLMGateway,
	SystemConfigKeyGatewayInternal,
	SystemConfigKeyModelCatalog,
	SystemConfigKeyWebSecurity,
}

func isFileManagedConfig(key string) bool {
	return slices.Contains(fileManagedConfigKeys, key)
}

func fileManagedSystemConfig(key string, snap *live.Snapshot) (*SystemConfig, error) {
	var value any
	switch key {
	case SystemConfigKeyLLMGateway:
		cfg := snap.LLMGateway
		if cfg.APIKey != "" {
			cfg.APIKey = configcrypt.MaskedValue
		}
		value = cfg
	case SystemConfigKeyModelCatalog:
		cfg := snap.ModelCatalog
		if cfg.APIKey != "" {
			cfg.APIKey = configcrypt.MaskedValue
		}
		value = cfg
	case SystemConfigKeyGatewayInternal:
		value = map[string]string{"base_url": snap.GatewayInternalBaseURL}
	case SystemConfigKeyWebSecurity:
		value = conf.WebSecurity{AllowedOrigins: append([]string{}, snap.WebSecurity.AllowedOrigins...)}
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return &SystemConfig{Key: key, Value: raw, Source: "file"}, nil
}

// Set validates the key, encrypts sensitive fields, and upserts. Sensitive
// paths that are missing or empty in the input are preserved from the
// stored row. Operators can update non-secret WebSearch fields without
// re-entering the provider credentials.
func (uc *SystemConfigUsecase) Set(ctx context.Context, key string, value json.RawMessage, updatedBy *int64) error {
	if !isWellKnown(key) {
		return apierr.New(apierr.ValidationFailed, "unknown config key: "+key)
	}
	if isFileManagedConfig(key) {
		return apierr.New(apierr.ValidationFailed, "configuration is file-managed and read-only")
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

// GetMasked returns the effective setting with configured secrets replaced by "***".
func (uc *SystemConfigUsecase) GetMasked(ctx context.Context, key string) (*SystemConfig, error) {
	if !isWellKnown(key) {
		return nil, apierr.New(apierr.ValidationFailed, "unknown config key: "+key)
	}
	if isFileManagedConfig(key) {
		return fileManagedSystemConfig(key, uc.live.Snapshot())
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
	return &SystemConfig{Key: row.Key, Value: masked, UpdatedAt: row.UpdatedAt, Version: row.Version, Source: "database"}, nil
}

// List returns every config in masked form.
func (uc *SystemConfigUsecase) List(ctx context.Context) ([]SystemConfig, error) {
	rows, err := uc.repo.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]SystemConfig, 0, len(rows)+len(fileManagedConfigKeys))
	snap := uc.live.Snapshot()
	for _, key := range fileManagedConfigKeys {
		config, err := fileManagedSystemConfig(key, snap)
		if err != nil {
			return nil, err
		}
		out = append(out, *config)
	}
	for i := range rows {
		if isFileManagedConfig(rows[i].Key) {
			continue
		}
		masked, err := maskValue(rows[i].Value, sensitiveFieldPaths[rows[i].Key])
		if err != nil {
			continue
		}
		out = append(out, SystemConfig{Key: rows[i].Key, Value: masked, UpdatedAt: rows[i].UpdatedAt, Version: rows[i].Version, Source: "database"})
	}
	return out, nil
}

// Reload refreshes online business policy while retaining file-managed configuration.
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
	if sameSystemConfigSnapshot(current, snap) {
		return current.Generation, nil
	}
	return uc.live.Swap(snap), nil
}

func sameSystemConfigSnapshot(left, right *live.Snapshot) bool {
	if left == nil || right == nil {
		return left == right
	}
	l, r := *left, *right
	l.Generation, r.Generation = 0, 0
	return reflect.DeepEqual(l, r)
}

// ApplyDBOverlay applies only online business policy at startup and on reload.
func ApplyDBOverlay(snap *live.Snapshot, rows []SystemConfig, crypt *configcrypt.Manager) error {
	for _, r := range rows {
		if !isWellKnown(r.Key) || isFileManagedConfig(r.Key) {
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
		case SystemConfigKeyWebSearch:
			if err := validateSystemConfigMap(SystemConfigKeyWebSearch, m); err != nil {
				return fmt.Errorf("web_search validation: %w", err)
			}
		}
	}
	return nil
}

func validateSystemConfigMap(key string, m map[string]any) error {
	switch key {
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

func validateAndNormalizeLoginEmails(emails []string) ([]string, error) {
	for _, raw := range emails {
		email := NormalizeEmail(raw)
		if len(email) > 320 || !emailRe.MatchString(email) {
			return nil, fmt.Errorf("invalid allowlist email: %s", strings.TrimSpace(raw))
		}
	}
	return normalizeLoginAllowlist(emails), nil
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
