package conf

// Bootstrap is the root application configuration (API Spec v2).
type Bootstrap struct {
	Version       int           `json:"-" yaml:"version"`
	Environment   string        `json:"-" yaml:"environment"`
	Console       Console       `json:"-" yaml:"console"`
	Observability Observability `json:"-" yaml:"observability"`
	Integration   Integration   `json:"-" yaml:"integration"`
	OIDC          OIDC          `json:"-" yaml:"oidc"`
	Server        *Server       `json:"server"`
	Data          *Data         `json:"data"`
	Auth          *Auth         `json:"auth"`
	Log           *Log          `json:"log"`

	ConfigEncryptKey     string `json:"-" yaml:"-"`
	ConfigEncryptKeyFile string `json:"-" yaml:"config_encrypt_key_file"`
}

type Console struct {
	SiteURL          string `yaml:"site_url"`
	TurnstileSiteKey string `yaml:"turnstile_site_key"`
	DevProxyURL      string `yaml:"dev_proxy_url"`
}

type Observability struct {
	OTLP OTLP `yaml:"otlp"`
}

type OTLP struct {
	TracesEndpoint string `yaml:"traces_endpoint"`
}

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

// WebSecurity is the configured browser security policy.
type WebSecurity struct {
	AllowedOrigins []string `json:"allowed_origins" yaml:"allowed_origins"`
}

// Data holds datastore and upstream-relay configuration.
type Data struct {
	LyraContentCaptureTTLSeconds    int              `json:"lyra_content_capture_ttl_seconds" yaml:"lyra_content_capture_ttl_seconds"`
	Database                        *Database        `json:"database"`
	Redis                           *Redis           `json:"redis"`
	LLMGateway                      *LLMGateway      `json:"llm_gateway" yaml:"llm_gateway"`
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

// GatewayInternal configures the control plane connection to the gateway.
type GatewayInternal struct {
	BaseURL string `json:"base_url" yaml:"base_url"`

	CallbackToken           string `json:"callback_token" yaml:"-"`
	CallbackTokenFile       string `json:"-" yaml:"callback_token_file"`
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
	BaseURL string `json:"base_url" yaml:"base_url"`

	APIKey                      string `json:"api_key" yaml:"-"`
	APIKeyFile                  string `json:"-" yaml:"api_key_file"`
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
	PrimaryDSN     string `json:"primary_dsn" yaml:"-"`
	PrimaryDSNFile string `json:"-" yaml:"primary_dsn_file"`

	AnalyticsDSN     string `json:"analytics_dsn" yaml:"-"`
	AnalyticsDSNFile string `json:"-" yaml:"analytics_dsn_file"`
}

type Redis struct {
	Addr string `json:"addr"`

	Password     string `json:"password" yaml:"-"`
	PasswordFile string `json:"-" yaml:"password_file"`
	DB           int    `json:"db"`
	// TLS enables a go-redis TLS client (MinVersion TLS 1.2), matching
	// tclaw-gateway REDIS_TLS for direct ElastiCache connections.
	TLS bool `json:"tls"`
}

// LLMGateway configures the unified external LLM Gateway used by
// tclaw-gateway after it validates and removes the caller's sk-apg-*.
type LLMGateway struct {
	BaseURL string `json:"base_url" yaml:"base_url"`

	APIKey      string `json:"api_key" yaml:"-"`
	APIKeyFile  string `json:"-" yaml:"api_key_file"`
	Environment string `json:"environment" yaml:"environment"`
}

type Auth struct {
	JWTSecret         string `json:"jwt_secret" yaml:"-"`
	JWTSecretFile     string `json:"-" yaml:"jwt_secret_file"`
	JWTExpireMinutes  int    `json:"jwt_expire_minutes" yaml:"jwt_expire_minutes"`
	RefreshExpireDays int    `json:"refresh_expire_days" yaml:"refresh_expire_days"`

	InternalAPIToken     string `json:"internal_api_token" yaml:"-"`
	InternalAPITokenFile string `json:"-" yaml:"internal_api_token_file"`
}

type Log struct {
	Dir        string `json:"dir"`
	Filename   string `json:"filename"`
	Level      string `json:"level"`
	MaxSizeMB  int    `json:"max_size_mb" yaml:"max_size_mb"`
	MaxBackups int    `json:"max_backups" yaml:"max_backups"`
	MaxAgeDays int    `json:"max_age_days" yaml:"max_age_days"`
	Compress   bool   `json:"compress"`
	Stdout     bool   `json:"stdout"`
}

// Normalize allocates nil sub-structs so downstream `!= nil` checks are safe.
// The file loader provides defaults before decoding YAML.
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
