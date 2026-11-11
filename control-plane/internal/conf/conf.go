package conf

import (
	"encoding/hex"
	"fmt"
	"net"
	"strings"
)

// Bootstrap is the root application configuration (API Spec v2).
type Bootstrap struct {
	Server *Server `json:"server"`
	Data   *Data   `json:"data"`
	Auth   *Auth   `json:"auth"`
	Log    *Log    `json:"log"`

	// ConfigEncryptKey comes from config.yaml only for non-Kubernetes local
	// development. Deployed instances replace it from Secrets Manager.
	ConfigEncryptKey string `json:"config_encrypt_key" yaml:"config_encrypt_key"`
}

// Server holds the public and internal API HTTP listeners.
// The v1 gateway contract retired the config-sync port — gateway now reads
// config directly from Redis via rl:apikey:* + apikey:invalidate Pub/Sub
// (Discussion #36).
type Server struct {
	PublicHTTP   *HTTP `json:"public_http" yaml:"public_http"`
	InternalHTTP *HTTP `json:"internal_http" yaml:"internal_http"`
}

type HTTP struct {
	Network            string `json:"network"`
	Addr               string `json:"addr"`
	Timeout            string `json:"timeout"`
	CORSAllowedOrigins string `json:"cors_allowed_origins" yaml:"cors_allowed_origins"`
	TrustedProxyCIDRs  string `json:"trusted_proxy_cidrs" yaml:"trusted_proxy_cidrs"`
}

// WebSecurity is the runtime-mutable browser security policy.
type WebSecurity struct {
	AllowedOrigins []string `json:"allowed_origins" yaml:"allowed_origins"`
}

// Data holds datastore and upstream-relay configuration.
type Data struct {
	Database                        *Database        `json:"database"`
	Redis                           *Redis           `json:"redis"`
	LLMGateway                      *LLMGateway      `json:"llm_gateway"`
	GatewayInternal                 *GatewayInternal `json:"gateway_internal" yaml:"gateway_internal"`
	ModelCatalog                    *ModelCatalog    `json:"model_catalog" yaml:"model_catalog"`
	Prometheus                      *Prometheus      `json:"prometheus" yaml:"prometheus"`
	SupplyDecisionProjectionEnabled bool             `json:"supply_decision_projection_enabled" yaml:"supply_decision_projection_enabled"`
}

// Prometheus is deployment-owned observability infrastructure. It is not a
// runtime system_config because callers must never redirect Platform PromQL.
type Prometheus struct {
	BaseURL          string `json:"base_url" yaml:"base_url"`
	Database         string `json:"database" yaml:"database"`
	RuntimeDatabase  string `json:"runtime_database" yaml:"runtime_database"`
	InstanceDatabase string `json:"instance_database" yaml:"instance_database"`
	TimeoutMS        int    `json:"timeout_ms" yaml:"timeout_ms"`
	TrendTimeoutMS   int    `json:"trend_timeout_ms" yaml:"trend_timeout_ms"`
}

// GatewayInternal combines the runtime-mutable Platform -> tclaw-gateway
// base URL with deployment-owned callback credentials and stream timeouts.
type GatewayInternal struct {
	BaseURL                 string `json:"base_url" yaml:"base_url"`
	CallbackToken           string `json:"callback_token" yaml:"callback_token"`
	ResponseHeaderTimeout   string `json:"response_header_timeout" yaml:"response_header_timeout"`
	StreamFirstEventTimeout string `json:"stream_first_event_timeout" yaml:"stream_first_event_timeout"`
	StreamIdleTimeout       string `json:"stream_idle_timeout" yaml:"stream_idle_timeout"`
	MaxStreamDuration       string `json:"max_stream_duration" yaml:"max_stream_duration"`
}

// LoginAllowlist restricts password sign-in to normalized account emails. An empty list permits all provisioned accounts.
type LoginAllowlist struct {
	Emails []string `json:"emails"`
}

// ModelCatalog configures the sync from the apigo resource center's third-party
// model catalog (`GET /open/third/models`, tenant API-key auth). The catalog is
// kept in memory and refreshed periodically; it is NOT persisted to Postgres.
// When BaseURL or APIKey is empty Platform uses its deterministic built-in
// local catalog.
type ModelCatalog struct {
	BaseURL                     string `json:"base_url" yaml:"base_url"`
	APIKey                      string `json:"api_key" yaml:"api_key"`
	TimeoutMS                   int    `json:"timeout_ms" yaml:"timeout_ms"`
	AssumeTextOutputWhenMissing *bool  `json:"assume_text_output_when_missing" yaml:"assume_text_output_when_missing"`
}

// Chat contains browser Chat presentation defaults. It does not grant model
// access or change routing; the live catalog remains authoritative.
type Chat struct {
	DefaultModelSlug string `json:"default_model_slug" yaml:"default_model_slug"`
}

// Database points at the PostgreSQL primary and analytics-replica pools.
// AnalyticsDSN may be empty, in which case analytics queries fall back to the
// primary (single-instance dev/local mode).
type Database struct {
	PrimaryDSN   string `json:"primary_dsn" yaml:"primary_dsn"`
	AnalyticsDSN string `json:"analytics_dsn" yaml:"analytics_dsn"`
}

type Redis struct {
	Addr     string `json:"addr"`
	Password string `json:"password"`
	DB       int    `json:"db"`
	// TLS enables a go-redis TLS client (MinVersion TLS 1.2), matching
	// tclaw-gateway REDIS_TLS for direct ElastiCache connections.
	TLS bool `json:"tls"`
}

// LLMGateway configures the unified external LLM Gateway used by
// tclaw-gateway after it validates and removes the caller's sk-apg-*.
type LLMGateway struct {
	BaseURL     string `json:"base_url"`
	APIKey      string `json:"api_key" yaml:"api_key"`
	Environment string `json:"environment" yaml:"environment"`
}

type Auth struct {
	JWTSecret         string `json:"jwt_secret"`
	JWTExpireMinutes  int    `json:"jwt_expire_minutes" yaml:"jwt_expire_minutes"`
	RefreshExpireDays int    `json:"refresh_expire_days"`
	InternalAPIToken  string `json:"internal_api_token"`
}

type Log struct {
	Dir        string `json:"dir"`
	Filename   string `json:"filename"`
	Level      string `json:"level"`
	MaxSizeMB  int    `json:"max_size_mb"`
	MaxBackups int    `json:"max_backups"`
	MaxAgeDays int    `json:"max_age_days"`
	Compress   bool   `json:"compress"`
	Stdout     bool   `json:"stdout"`
}

// weakJWTSecret is the placeholder default that must never survive into a
// non-dev environment. Validate rejects it in pro/tst.
const weakJWTSecret = "your-jwt-secret-key-change-in-production"

// Normalize allocates nil sub-structs so downstream `!= nil` checks are safe.
// It sets NO values: config.yaml (`${VAR:default}` and literal blocks) is the
// single source of truth for every default. A section fully omitted from yaml
// therefore stays at Go zero values rather than being silently back-filled.
func (b *Bootstrap) Normalize() {
	if b == nil {
		return
	}
	if b.Server == nil {
		b.Server = &Server{}
	}
	if b.Server.PublicHTTP == nil {
		b.Server.PublicHTTP = &HTTP{}
	}
	if b.Server.InternalHTTP == nil {
		b.Server.InternalHTTP = &HTTP{}
	}
	if b.Data == nil {
		b.Data = &Data{}
	}
	if b.Data.Database == nil {
		b.Data.Database = &Database{}
	}
	if b.Data.Redis == nil {
		b.Data.Redis = &Redis{}
	}
	if b.Data.LLMGateway == nil {
		b.Data.LLMGateway = &LLMGateway{}
	}
	if b.Data.GatewayInternal == nil {
		b.Data.GatewayInternal = &GatewayInternal{}
	}
	if b.Data.ModelCatalog == nil {
		b.Data.ModelCatalog = &ModelCatalog{}
	}
	if b.Data.Prometheus == nil {
		b.Data.Prometheus = &Prometheus{}
	}
	if b.Auth == nil {
		b.Auth = &Auth{}
	}
	if b.Log == nil {
		b.Log = &Log{}
	}
}

// Validate enforces production safety invariants after Normalize. In pro/tst it
// fails on missing/weak secrets; in dev it only surfaces warnings (returned as
// the second value) so local development is never blocked.
//
// env is the resolved PLATFORM_ENV bucket ("dev" / "pro" / ...).
func Validate(b *Bootstrap, env string) (warnings []string, err error) {
	if b == nil {
		return nil, fmt.Errorf("config: bootstrap is nil")
	}

	strict := isStrictEnv(env)

	var problems []string
	report := func(msg string) {
		if strict {
			problems = append(problems, msg)
		} else {
			warnings = append(warnings, msg)
		}
	}

	jwt := ""
	if b.Auth != nil {
		jwt = strings.TrimSpace(b.Auth.JWTSecret)
	}
	switch {
	case jwt == "":
		report("auth.jwt_secret is empty (bootstrap field platform-jwt-secret)")
	case jwt == weakJWTSecret:
		report("auth.jwt_secret is the built-in placeholder")
	}

	if b.Auth == nil || strings.TrimSpace(b.Auth.InternalAPIToken) == "" {
		report("auth.internal_api_token is empty (bootstrap field platform-internal-token)")
	}

	if b.Data == nil || b.Data.Database == nil || strings.TrimSpace(b.Data.Database.PrimaryDSN) == "" {
		report("data.database.primary_dsn is empty (bootstrap field postgres-dsn)")
	}

	configKey := strings.TrimSpace(b.ConfigEncryptKey)
	if len(configKey) != 64 {
		report("config_encrypt_key must be 64 hexadecimal characters")
	} else if _, decodeErr := hex.DecodeString(configKey); decodeErr != nil {
		report("config_encrypt_key must be 64 hexadecimal characters")
	}

	if b.Data == nil || b.Data.GatewayInternal == nil ||
		strings.TrimSpace(b.Data.GatewayInternal.CallbackToken) == "" {
		report("data.gateway_internal.callback_token is empty")
	}
	if b.Server != nil {
		for name, httpConf := range map[string]*HTTP{
			"public_http":   b.Server.PublicHTTP,
			"internal_http": b.Server.InternalHTTP,
		} {
			if httpConf == nil {
				continue
			}
			for _, rawCIDR := range strings.Split(httpConf.TrustedProxyCIDRs, ",") {
				rawCIDR = strings.TrimSpace(rawCIDR)
				if rawCIDR == "" {
					continue
				}
				if _, _, parseErr := net.ParseCIDR(rawCIDR); parseErr != nil {
					report(fmt.Sprintf("server.%s.trusted_proxy_cidrs contains invalid CIDR %q", name, rawCIDR))
				}
			}
		}
	}

	if len(problems) > 0 {
		return warnings, fmt.Errorf("config validation failed for env %q:\n  - %s",
			env, strings.Join(problems, "\n  - "))
	}
	return warnings, nil
}

// isStrictEnv reports whether the environment must pass secret validation.
// Anything that is not a recognised local/dev bucket is treated as strict.
func isStrictEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "", "dev", "development", "local", "test":
		return false
	default:
		return true
	}
}
