package conf

import (
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Bootstrap is the root application configuration (API Spec v2).
type Bootstrap struct {
	Server *Server `json:"server"`
	Data   *Data   `json:"data"`
	Auth   *Auth   `json:"auth"`
	Stripe *Stripe `json:"stripe"`
	Log    *Log    `json:"log"`
	Mail   *Mail   `json:"mail"`

	// ConfigEncryptKey comes from config.yaml only for non-Kubernetes local
	// development. Deployed instances replace it from Secrets Manager.
	ConfigEncryptKey string `json:"config_encrypt_key" yaml:"config_encrypt_key"`
}

// Server holds the public API, internal, and Stripe webhook HTTP listeners.
// The v1 gateway contract retired the config-sync port — gateway now reads
// config directly from Redis via rl:apikey:* + apikey:invalidate Pub/Sub
// (Discussion #36).
type Server struct {
	PublicHTTP        *HTTP `json:"public_http" yaml:"public_http"`
	InternalHTTP      *HTTP `json:"internal_http" yaml:"internal_http"`
	StripeWebhookHTTP *HTTP `json:"stripe_webhook_http" yaml:"stripe_webhook_http"`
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
	Database                     *Database                 `json:"database"`
	Redis                        *Redis                    `json:"redis"`
	BillingFinalizedRabbitMQ     *BillingFinalizedRabbitMQ `json:"billing_finalized_rabbitmq" yaml:"billing_finalized_rabbitmq"`
	LLMGateway                   *LLMGateway               `json:"llm_gateway"`
	GatewayInternal              *GatewayInternal          `json:"gateway_internal" yaml:"gateway_internal"`
	ModelCatalog                 *ModelCatalog             `json:"model_catalog" yaml:"model_catalog"`
	Prometheus                   *Prometheus               `json:"prometheus" yaml:"prometheus"`
	ProviderUpstreamAllowedHosts string                    `json:"provider_upstream_allowed_hosts" yaml:"provider_upstream_allowed_hosts"`
}

// BillingFinalizedRabbitMQ configures the deployment-owned APIGO billing event
// transport. It is disabled by default so local development does not require a
// RabbitMQ broker.
type BillingFinalizedRabbitMQ struct {
	Enabled               bool   `json:"enabled"`
	Host                  string `json:"host"`
	Port                  int    `json:"port"`
	VHost                 string `json:"vhost"`
	Username              string `json:"username"`
	Password              string `json:"password"`
	TLSEnabled            bool   `json:"tls_enabled" yaml:"tls_enabled"`
	URL                   string `json:"url"`
	Queue                 string `json:"queue"`
	Prefetch              int    `json:"prefetch"`
	ReconnectInitialDelay string `json:"reconnect_initial_delay" yaml:"reconnect_initial_delay"`
	ReconnectMaxDelay     string `json:"reconnect_max_delay" yaml:"reconnect_max_delay"`
}

// ConnectionURL validates the startup-only billing consumer configuration and
// returns the AMQPS connection URL. URL remains supported only as a legacy
// bootstrap carrier; system_configs stores structured fields so only password
// needs encryption and the Admin UI never has to expose a credentialed URL.
func (c BillingFinalizedRabbitMQ) ConnectionURL() (string, error) {
	rawURL := strings.TrimSpace(c.URL)
	if rawURL == "" {
		host := strings.TrimSpace(c.Host)
		if host == "" || strings.Contains(host, "://") || strings.ContainsAny(host, "/?#@\x00\r\n") {
			return "", fmt.Errorf("billing finalized consumer: host must be a hostname without scheme or path")
		}
		if c.Port != 5671 {
			return "", fmt.Errorf("billing finalized consumer: port must be 5671")
		}
		if !c.TLSEnabled {
			return "", fmt.Errorf("billing finalized consumer: tls_enabled must be true")
		}
		if strings.TrimSpace(c.VHost) == "" || strings.ContainsAny(c.VHost, "\x00\r\n") {
			return "", fmt.Errorf("billing finalized consumer: vhost is required")
		}
		if strings.TrimSpace(c.Username) == "" || c.Password == "" {
			return "", fmt.Errorf("billing finalized consumer: username and password are required")
		}
		u := &url.URL{
			Scheme: "amqps",
			Host:   net.JoinHostPort(host, strconv.Itoa(c.Port)),
			User:   url.UserPassword(c.Username, c.Password),
			Path:   "/" + strings.TrimPrefix(c.VHost, "/"),
		}
		rawURL = u.String()
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme != "amqps" || parsed.Hostname() == "" {
		return "", fmt.Errorf("billing finalized consumer: url must be a valid amqps URL")
	}
	if parsed.Port() != "" && parsed.Port() != "5671" {
		return "", fmt.Errorf("billing finalized consumer: amqps port must be 5671")
	}
	if parsed.User == nil || parsed.User.Username() == "" {
		return "", fmt.Errorf("billing finalized consumer: url must include the consumer username")
	}
	if password, ok := parsed.User.Password(); !ok || password == "" {
		return "", fmt.Errorf("billing finalized consumer: url must include the consumer password")
	}
	if parsed.EscapedPath() == "" || parsed.EscapedPath() == "/" {
		return "", fmt.Errorf("billing finalized consumer: url must include the RabbitMQ vhost")
	}
	if strings.TrimSpace(c.Queue) != "billing.finalized" {
		return "", fmt.Errorf("billing finalized consumer: queue must be %q", "billing.finalized")
	}
	if c.Prefetch <= 0 || c.Prefetch > 1000 {
		return "", fmt.Errorf("billing finalized consumer: prefetch must be between 1 and 1000")
	}
	initial, err := time.ParseDuration(c.ReconnectInitialDelay)
	if err != nil || initial < time.Second {
		return "", fmt.Errorf("billing finalized consumer: reconnect_initial_delay must be at least 1s")
	}
	maxDelay, err := time.ParseDuration(c.ReconnectMaxDelay)
	if err != nil || maxDelay < initial || maxDelay > 30*time.Second {
		return "", fmt.Errorf("billing finalized consumer: reconnect_max_delay must be between reconnect_initial_delay and 30s")
	}
	return rawURL, nil
}

// Prometheus is deployment-owned observability infrastructure. It is not a
// runtime system_config because callers must never redirect Platform PromQL.
type Prometheus struct {
	BaseURL           string `json:"base_url" yaml:"base_url"`
	Database          string `json:"database" yaml:"database"`
	RuntimeDatabase   string `json:"runtime_database" yaml:"runtime_database"`
	WorkspaceDatabase string `json:"workspace_database" yaml:"workspace_database"`
	TimeoutMS         int    `json:"timeout_ms" yaml:"timeout_ms"`
	TrendTimeoutMS    int    `json:"trend_timeout_ms" yaml:"trend_timeout_ms"`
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

type BillingExportS3 struct {
	Enabled            bool                       `json:"enabled"`
	Bucket             string                     `json:"bucket"`
	Region             string                     `json:"region"`
	Prefix             string                     `json:"prefix"`
	EndpointURL        string                     `json:"endpoint_url"`
	PresignEndpointURL string                     `json:"presign_endpoint_url"`
	ForcePathStyle     bool                       `json:"force_path_style"`
	PresignTTLMinutes  int                        `json:"presign_ttl_minutes"`
	DownloadURLMode    string                     `json:"download_url_mode"`
	CredentialMode     string                     `json:"credential_mode"`
	Credentials        *BillingExportS3Credential `json:"credentials"`
}

const (
	BillingExportDownloadURLModeCloudFront = "cloudfront"
	BillingExportDownloadURLModeS3Presign  = "s3_presign"
)

// EffectiveDownloadURLMode preserves the pre-field production behavior while
// old Platform/Admin replicas roll through an upgrade. New writes should set
// the mode explicitly.
func (c BillingExportS3) EffectiveDownloadURLMode() string {
	mode := strings.TrimSpace(c.DownloadURLMode)
	if mode == "" {
		return BillingExportDownloadURLModeCloudFront
	}
	return mode
}

type BillingExportS3Credential struct {
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"`
	SessionToken    string `json:"session_token"`
}

// LoginAllowlist controls whether new authentication flows are restricted to
// a normalized set of account emails. An empty list means public access.
type LoginAllowlist struct {
	Emails []string `json:"emails"`
}

// AuthRateLimits controls runtime-mutable abuse protection for public
// authentication entry points, including the registration-code lifetime.
// The 60-second resend cooldown remains a fixed email-code lifecycle rule.
type AuthRateLimits struct {
	RegisterCode AuthRateLimitRule `json:"register_code"`
}

type AuthRateLimitRule struct {
	Enabled          bool `json:"enabled"`
	EmailLimit       int  `json:"email_limit"`
	IPLimit          int  `json:"ip_limit"`
	WindowSeconds    int  `json:"window_seconds"`
	ExpiresInSeconds int  `json:"expires_in_seconds"`
}

func DefaultAuthRateLimits() AuthRateLimits {
	return AuthRateLimits{RegisterCode: AuthRateLimitRule{
		Enabled:          true,
		EmailLimit:       5,
		IPLimit:          15,
		WindowSeconds:    3600,
		ExpiresInSeconds: 1800,
	}}
}

// NormalizeAuthRateLimits fills fields introduced after the original stored
// schema without replacing an operator's existing abuse-protection limits.
func NormalizeAuthRateLimits(value AuthRateLimits) AuthRateLimits {
	if value.RegisterCode.ExpiresInSeconds == 0 {
		value.RegisterCode.ExpiresInSeconds = DefaultAuthRateLimits().RegisterCode.ExpiresInSeconds
	}
	return value
}

// ModelCatalog configures the sync from the apigo resource center's third-party
// model catalog (`GET /open/third/models`, tenant API-key auth). The catalog is
// kept in memory and refreshed periodically; it is NOT persisted to Postgres.
// When BaseURL or APIKey is empty Platform uses its deterministic built-in
// local catalog.
type ModelCatalog struct {
	BaseURL                     string `json:"base_url" yaml:"base_url"`
	APIKey                      string `json:"api_key" yaml:"api_key"`
	RefreshInterval             string `json:"refresh_interval" yaml:"refresh_interval"`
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
	MFAEncryptKey     string `json:"mfa_encrypt_key" yaml:"mfa_encrypt_key"`
	TurnstileSecret   string `json:"turnstile_secret" yaml:"turnstile_secret"`
	OAuth             *OAuth `json:"oauth"`
}

type OAuth struct {
	FrontendBaseURL string         `json:"frontend_base_url"`
	StateTTLMinutes int            `json:"state_ttl_minutes"` // default 10
	Google          *OAuthProvider `json:"google"`
	GitHub          *OAuthProvider `json:"github"`
}

type OAuthProvider struct {
	BaseURL      string `json:"base_url"`
	TokenURL     string `json:"token_url"`
	APIBaseURL   string `json:"api_base_url"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	RedirectURL  string `json:"redirect_url"`
}

type Stripe struct {
	BaseURL                      string `json:"base_url"`
	SecretKey                    string `json:"secret_key"`
	PublishableKey               string `json:"publishable_key"`
	WebhookSecret                string `json:"webhook_secret"`
	ThinWebhookSecret            string `json:"thin_webhook_secret"`
	BillingPortalConfigID        string `json:"billing_portal_config_id"`
	CheckoutSessionExpireMinutes int    `json:"checkout_session_expire_minutes"`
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

// Mail is the shared delivery configuration snapshot managed through
// system_configs. Platform does not use it to send; tclaw-admin reads the same
// persisted config when consuming mail.delivery outbox events.
type Mail struct {
	Channel     string        `json:"channel"`
	FromEmail   string        `json:"from_email" yaml:"from_email"`
	FromName    string        `json:"from_name" yaml:"from_name"`
	FrontendURL string        `json:"frontend_url" yaml:"frontend_url"`
	SMTP        *MailSMTP     `json:"smtp"`
	Postmark    *MailPostmark `json:"postmark"`
}

type MailSMTP struct {
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Username  string `json:"username"`
	Password  string `json:"password"`
	StartTLS  bool   `json:"start_tls" yaml:"start_tls"`
	TimeoutMS int    `json:"timeout_ms" yaml:"timeout_ms"`
}

type MailPostmark struct {
	ServerToken   string `json:"server_token" yaml:"server_token"`
	MessageStream string `json:"message_stream" yaml:"message_stream"`
	TimeoutMS     int    `json:"timeout_ms" yaml:"timeout_ms"`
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
	if b.Server.StripeWebhookHTTP == nil {
		b.Server.StripeWebhookHTTP = &HTTP{}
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
	if b.Data.BillingFinalizedRabbitMQ == nil {
		b.Data.BillingFinalizedRabbitMQ = &BillingFinalizedRabbitMQ{}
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
	if b.Auth.OAuth == nil {
		b.Auth.OAuth = &OAuth{}
	}
	if b.Stripe == nil {
		b.Stripe = &Stripe{}
	}
	if b.Log == nil {
		b.Log = &Log{}
	}
	if b.Mail == nil {
		b.Mail = &Mail{}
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
	mfaKey := ""
	if b.Auth != nil {
		mfaKey = strings.TrimSpace(b.Auth.MFAEncryptKey)
	}
	if len(mfaKey) != 64 {
		report("auth.mfa_encrypt_key must be 64 hexadecimal characters")
	} else if _, decodeErr := hex.DecodeString(mfaKey); decodeErr != nil {
		report("auth.mfa_encrypt_key must be 64 hexadecimal characters")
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
			"public_http":         b.Server.PublicHTTP,
			"internal_http":       b.Server.InternalHTTP,
			"stripe_webhook_http": b.Server.StripeWebhookHTTP,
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
