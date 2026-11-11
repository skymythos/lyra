package data

import (
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/money"
)

// GORM models for the API Spec v2 PostgreSQL schema. Table names are set
// explicitly via TableName() since the struct names don't pluralize to the
// schema names in all cases. IDs are app-generated snowflakes (see idcodec).

// User maps the users table (§2.1).
type User struct {
	ID                int64 `gorm:"primaryKey"`
	Email             string
	EmailNormalized   string
	PasswordHash      string
	Name              string
	AvatarURL         *string
	Status            string
	Role              string
	AccessStatus      string
	JoinedAt          time.Time
	LastActiveAt      *time.Time
	RemovedAt         *time.Time
	DayLimitUsdCents  *int64
	D7LimitUsdCents   *int64 `gorm:"column:d7_limit_usd_cents"`
	D30LimitUsdCents  *int64 `gorm:"column:d30_limit_usd_cents"`
	LimitsAnchor      time.Time
	Locale            string
	LocaleConfirmedAt *time.Time
	Timezone          string
	LastLoginAt       *time.Time
	PasswordChangedAt *time.Time
	AccountContact    *string
	BillingContact    *string
	IsProfileComplete bool
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

func (User) TableName() string { return "users" }

// PlatformSettings stores the one instance's configuration and bootstrap owner.
type PlatformSettings struct {
	ID                  int64 `gorm:"primaryKey"`
	CreatorUserID       int64
	Label               string
	Timezone            string
	APIKeyDefaultLimits []byte `gorm:"type:jsonb"`
	Settings            []byte `gorm:"type:jsonb"`
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

func (PlatformSettings) TableName() string { return "platform_settings" }

// Session maps sessions (§2.1): refresh-token rotation chain.
type Session struct {
	ID               int64 `gorm:"primaryKey"`
	UserID           int64
	RefreshTokenHash string
	ParentTokenHash  *string
	DeviceInfo       *string
	DeviceKeyHash    *string
	ExpiresAt        time.Time
	RevokedAt        *time.Time
	ReusedAt         *time.Time
	CreatedAt        time.Time
}

func (Session) TableName() string { return "sessions" }

type UserLoginDevice struct {
	ID            int64 `gorm:"primaryKey"`
	UserID        int64
	DeviceKeyHash string
	UserAgent     string
	ClientIP      *string `gorm:"type:inet"`
	FirstLoginAt  time.Time
	LastLoginAt   time.Time
}

func (UserLoginDevice) TableName() string { return "user_login_devices" }

// AuditEvent is an append-only, user operation record.
type AuditEvent struct {
	ID           int64 `gorm:"primaryKey"`
	ActorUserID  int64
	ActorRole    string
	Action       string
	TargetType   *string
	TargetID     *string
	TargetName   *string
	Outcome      string
	BusinessCode int
	TraceID      *string
	SourceIP     *string `gorm:"type:inet"`
	UserAgent    *string
	Attributes   []byte `gorm:"type:jsonb"`
	OccurredAt   time.Time
}

func (AuditEvent) TableName() string { return "audit_events" }

// RoutingRule maps routing_rules (§2.5): a policy = allowed_models + fallback
// strategy, bound to api keys via RoutingPolicyBinding.
type RoutingRule struct {
	ID             int64 `gorm:"primaryKey"`
	Name           string
	Status         string
	APIKeyScope    string
	Priority       int
	AllowedModels  []byte `gorm:"type:jsonb"`
	FallbackMode   string
	FallbackChains []byte `gorm:"type:jsonb"`
	// FallbackModels is the legacy policy-level chain retained during the
	// transition to per-primary fallback_chains. New writes always clear it.
	FallbackModels []byte `gorm:"type:jsonb"`
	Version        int
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (RoutingRule) TableName() string { return "routing_rules" }

// RoutingPolicyBinding maps selected-scope policies to API keys. One key has
// at most one selected policy; all-scope candidates need no binding rows.
type RoutingPolicyBinding struct {
	ID        int64 `gorm:"primaryKey"`
	PolicyID  int64
	APIKeyID  int64
	CreatedAt time.Time
}

func (RoutingPolicyBinding) TableName() string { return "routing_policy_bindings" }

// VirtualModel maps Platform-owned product models that are not supplied by the
// provider catalog. Restricted rows are only exposed through Platform grants.
type VirtualModel struct {
	Slug              string `gorm:"primaryKey"`
	Family            string
	Name              string
	Description       string
	Status            string
	DefaultVisibility string
	APIProtocols      []byte `gorm:"type:jsonb"`
	Capabilities      []byte `gorm:"type:jsonb"`
	ModalityInput     []byte `gorm:"type:jsonb"`
	ModalityOutput    []byte `gorm:"type:jsonb"`
	ContextWindow     int
	MaxOutputTokens   int
	BillingUnit       string
	PublishTimestamp  int64
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

func (VirtualModel) TableName() string { return "virtual_models" }

// ModelEntitlement maps a source-specific Platform model decision.
// The composite unique key is (model_slug, source).
type ModelEntitlement struct {
	ID        int64 `gorm:"primaryKey"`
	ModelSlug string
	Effect    string
	Source    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (ModelEntitlement) TableName() string { return "model_entitlements" }

// UsageGuards maps usage_guards (§2.6).
type UsageGuards struct {
	ID                       int64 `gorm:"primaryKey"`
	MonthlyBudgetUsdCents    *int64
	PremiumModelGuardEnabled bool
	PremiumModels            []byte `gorm:"type:jsonb"`
	BillingWindow            string
	UpdatedAt                time.Time
}

func (UsageGuards) TableName() string { return "usage_guards" }

// UsageRecord is written to the unified usage parent with user and API key attribution.
type UsageRecord struct {
	RequestID                string  `gorm:"column:request_id;type:uuid"`
	LyraExecutionID          *string `gorm:"column:lyra_execution_id"`
	LyraParentRequestID      *string `gorm:"column:lyra_parent_request_id;type:uuid"`
	UsageReportSchemaVersion *int    `gorm:"column:usage_report_schema_version"`
	ResourceStatus           *string
	DeliveryStatus           *string
	UpstreamRequestID        *string
	ClientIP                 *string `gorm:"type:inet"`
	IsStream                 *bool
	RequestPath              *string `gorm:"type:varchar(256)"`
	RouteTrace               []byte  `gorm:"type:jsonb"`
	APIKeyID                 int64
	// UserID is NULL for project-owned keys: usage is attributed to the API
	// key only, never to a member.
	UserID               *int64
	Model                string
	ResponseModel        *string
	Family               string
	Vendor               string
	FirstTokenMs         int
	DurationMs           int
	InputTokens          int
	OutputTokens         int
	CachedTokens         int
	ReasoningTokens      int
	CacheWrite5mTokens   int `gorm:"column:cache_write_5m_tokens"`
	CacheWrite1hTokens   int `gorm:"column:cache_write_1h_tokens"`
	CacheWriteTokens     int `gorm:"column:cache_write_tokens"`
	CacheWrite30mTokens  int `gorm:"column:cache_write_30m_tokens"`
	CacheWrite12hTokens  int `gorm:"column:cache_write_12h_tokens"`
	OriginalCostUsdCents *int64
	CostUsdCents         int64
	OriginalCostUSD      *string `gorm:"column:original_cost_usd;type:numeric(38,18)"`
	CostUSD              string  `gorm:"column:cost_usd;type:numeric(38,18)"`
	BillingBreakdown     []byte  `gorm:"type:jsonb"`
	BillingFailureReason *string `gorm:"column:billing_failure_reason"`
	BillingStatus        string  `gorm:"column:billing_status"`
	IsFallback           bool
	Settled              bool
	OK                   bool `gorm:"column:ok"`
	ErrorCode            *string
	Ts                   time.Time
	ProviderUsage        []byte `gorm:"type:jsonb"`
	ToolFacts            []byte `gorm:"type:jsonb"`
	ToolPricingSnapshot  []byte `gorm:"column:tool_pricing_snapshot;type:jsonb"`
	ToolSuccessfulCalls  int64
	ToolOriginalCostUSD  *string `gorm:"column:tool_original_cost_usd;type:numeric(38,18)"`
	ToolCostUSD          string  `gorm:"column:tool_cost_usd;type:numeric(38,18)"`
	ToolCostUsdCents     int64
	ToolBillingBreakdown []byte `gorm:"type:jsonb"`
	ToolBillingStatus    string
	ToolBillingSettledAt *time.Time
}

// APIKey maps api_keys (§2.3). The owning subject is polymorphic:
// scope_type 'user' points at users.id, 'project' at projects.id.
type APIKey struct {
	ID               int64  `gorm:"primaryKey"`
	ScopeType        string `gorm:"column:scope_type"`
	ScopeID          int64  `gorm:"column:scope_id"`
	OwnerName        string `gorm:"->;column:owner_name"`
	Name             string
	Use              *string
	SecretHash       string
	SecretPrefix     string
	SecretEncrypted  string
	DayLimitUsdCents *int64
	D7LimitUsdCents  *int64 `gorm:"column:d7_limit_usd_cents"`
	D30LimitUsdCents *int64 `gorm:"column:d30_limit_usd_cents"`
	LimitsAnchor     *time.Time
	Status           string
	AutoCreated      bool
	LastUsedAt       *time.Time
	RotatedAt        *time.Time
	DeletedAt        *time.Time
	NameReusableAt   *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (APIKey) TableName() string { return "api_keys" }

// Project maps projects (§2.4).
type Project struct {
	ID          int64 `gorm:"primaryKey"`
	Name        string
	Description *string
	Status      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (Project) TableName() string { return "projects" }

// ProjectMember maps project_members (§2.4): many-to-many membership.
type ProjectMember struct {
	ID        int64 `gorm:"primaryKey"`
	ProjectID int64
	UserID    int64
	CreatedAt time.Time
}

func (ProjectMember) TableName() string { return "project_members" }

// APIKeySecretHistory maps api_key_secret_history (§2.3): rotate grace window.
type APIKeySecretHistory struct {
	ID         int64 `gorm:"primaryKey"`
	APIKeyID   int64
	SecretHash string
	ValidUntil time.Time
	CreatedAt  time.Time
}

func (APIKeySecretHistory) TableName() string { return "api_key_secret_history" }

// ModelToolBinding is one explicit model-level tool authorization. A missing
// row means disabled; adapter availability never creates authorization.
type ModelToolBinding struct {
	ModelSlug string `gorm:"primaryKey"`
	ToolType  string `gorm:"primaryKey"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (ModelToolBinding) TableName() string { return "model_tool_bindings" }

// ProviderUpstream maps provider_upstreams (Discussion #36 §3.3):
// real base URL + API key per upstream family (Anthropic/OpenAI/Google/…),
// written into every apikey's :cfg so gateway can proxy direct.
type ProviderUpstream struct {
	Family    string `gorm:"primaryKey"`
	BaseURL   string
	APIKey    string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type SupplyProvider struct {
	Slug             string
	Vendor           string
	Protocols        []byte `gorm:"type:jsonb"`
	BaseURLs         []byte `gorm:"type:jsonb"`
	ID               int64  `gorm:"primaryKey"`
	Name             string
	Protocol         string
	BaseURL          string
	APIKeyEncrypted  string
	Enabled          bool
	AvailableBalance money.Decimal `gorm:"type:numeric(38,18)"`
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (SupplyProvider) TableName() string { return "supply_providers" }

type SupplyModel struct {
	ID                          int64 `gorm:"primaryKey"`
	Slug                        string
	DisplayName                 string
	Modalities                  []byte `gorm:"type:jsonb"`
	ExposedProtocols            []byte `gorm:"type:jsonb"`
	ContextWindow               int64
	EmployeeInputPrice          money.Decimal  `gorm:"type:numeric(38,18)"`
	EmployeeOutputPrice         money.Decimal  `gorm:"type:numeric(38,18)"`
	EmployeeCachedInputPrice    money.Decimal  `gorm:"type:numeric(38,18)"`
	EmployeeCacheWritePrice     *money.Decimal `gorm:"type:numeric(38,18)"`
	EmployeeCacheWriteFlatPrice *money.Decimal `gorm:"type:numeric(38,18)"`
	EmployeeCacheWrite5mPrice   *money.Decimal `gorm:"column:employee_cache_write_5m_price;type:numeric(38,18)"`
	EmployeeCacheWrite1hPrice   *money.Decimal `gorm:"column:employee_cache_write_1h_price;type:numeric(38,18)"`
	EmployeeCacheWrite30mPrice  *money.Decimal `gorm:"column:employee_cache_write_30m_price;type:numeric(38,18)"`
	EmployeeCacheWrite12hPrice  *money.Decimal `gorm:"column:employee_cache_write_12h_price;type:numeric(38,18)"`
	Manufacturer                string
	ManufacturerSource          string
	CreatedAt                   time.Time
	UpdatedAt                   time.Time
}

func (SupplyModel) TableName() string { return "supply_models" }

type SupplyModelOffer struct {
	Protocols                 []byte `gorm:"type:jsonb"`
	ID                        int64  `gorm:"primaryKey"`
	ModelID                   int64
	ProviderID                int64
	UpstreamModel             string
	InputPrice                money.Decimal  `gorm:"type:numeric(38,18)"`
	OutputPrice               money.Decimal  `gorm:"type:numeric(38,18)"`
	CachedInputPrice          money.Decimal  `gorm:"type:numeric(38,18)"`
	CacheWritePrice           *money.Decimal `gorm:"type:numeric(38,18)"`
	CacheWriteFlatPrice       *money.Decimal `gorm:"type:numeric(38,18)"`
	CacheWrite5mPrice         *money.Decimal `gorm:"column:cache_write_5m_price;type:numeric(38,18)"`
	CacheWrite1hPrice         *money.Decimal `gorm:"column:cache_write_1h_price;type:numeric(38,18)"`
	CacheWrite30mPrice        *money.Decimal `gorm:"column:cache_write_30m_price;type:numeric(38,18)"`
	CacheWrite12hPrice        *money.Decimal `gorm:"column:cache_write_12h_price;type:numeric(38,18)"`
	CacheWritePricingContract string
	Weight                    int
	MaxInputTokens            int64
	MaxOutputTokens           int64
	MaxBillableInputTokens    *int64
	Enabled                   bool
	Version                   int64
	CreatedAt                 time.Time
	UpdatedAt                 time.Time
}

func (SupplyModelOffer) TableName() string { return "supply_model_offers" }

type SupplyAffinity struct {
	APIKeyID  int64 `gorm:"primaryKey"`
	ModelID   int64 `gorm:"primaryKey"`
	OfferID   *int64
	Version   int64
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (SupplyAffinity) TableName() string { return "supply_affinities" }

type SupplyOfferCooldown struct {
	OfferID    int64 `gorm:"primaryKey"`
	RetryAfter time.Time
	LastStatus int
	UpdatedAt  time.Time
}

func (SupplyOfferCooldown) TableName() string { return "supply_offer_cooldowns" }

type SupplyReservation struct {
	EmployeeInputPrice          money.Decimal  `gorm:"type:numeric(38,18)"`
	EmployeeOutputPrice         money.Decimal  `gorm:"type:numeric(38,18)"`
	EmployeeCachedInputPrice    money.Decimal  `gorm:"type:numeric(38,18)"`
	EmployeeCacheWritePrice     *money.Decimal `gorm:"type:numeric(38,18)"`
	EmployeeCacheWriteFlatPrice *money.Decimal `gorm:"type:numeric(38,18)"`
	EmployeeCacheWrite5mPrice   *money.Decimal `gorm:"column:employee_cache_write_5m_price;type:numeric(38,18)"`
	EmployeeCacheWrite1hPrice   *money.Decimal `gorm:"column:employee_cache_write_1h_price;type:numeric(38,18)"`
	EmployeeCacheWrite30mPrice  *money.Decimal `gorm:"column:employee_cache_write_30m_price;type:numeric(38,18)"`
	EmployeeCacheWrite12hPrice  *money.Decimal `gorm:"column:employee_cache_write_12h_price;type:numeric(38,18)"`
	EmployeeReservedAmount      money.Decimal  `gorm:"type:numeric(38,18)"`
	EmployeeSettledAmount       *money.Decimal `gorm:"type:numeric(38,18)"`
	ID                          string         `gorm:"primaryKey;type:uuid"`
	APIKeyID                    int64
	RequestID                   string  `gorm:"type:uuid"`
	RootReservationID           *string `gorm:"type:uuid"`
	PreviousReservationID       *string `gorm:"type:uuid"`
	Attempt                     int
	AffinityVersion             int64
	ModelSlug                   string
	ProviderID                  int64
	OfferID                     int64
	OfferVersion                int64
	ContractVersion             int
	CandidateProtocols          []byte `gorm:"type:jsonb"`
	RequestContract             []byte `gorm:"type:jsonb"`
	UpstreamProtocol            *string
	TargetBaseURL               *string
	TargetCredentialDigest      *string
	Protocol                    string
	EntryProtocol               *string
	UpstreamModel               string
	InputPrice                  money.Decimal  `gorm:"type:numeric(38,18)"`
	OutputPrice                 money.Decimal  `gorm:"type:numeric(38,18)"`
	CachedInputPrice            money.Decimal  `gorm:"type:numeric(38,18)"`
	CacheWritePrice             *money.Decimal `gorm:"type:numeric(38,18)"`
	CacheWriteFlatPrice         *money.Decimal `gorm:"type:numeric(38,18)"`
	CacheWrite5mPrice           *money.Decimal `gorm:"column:cache_write_5m_price;type:numeric(38,18)"`
	CacheWrite1hPrice           *money.Decimal `gorm:"column:cache_write_1h_price;type:numeric(38,18)"`
	CacheWrite30mPrice          *money.Decimal `gorm:"column:cache_write_30m_price;type:numeric(38,18)"`
	CacheWrite12hPrice          *money.Decimal `gorm:"column:cache_write_12h_price;type:numeric(38,18)"`
	CacheWritePricingContract   string
	MaxInputTokens              int64
	MaxOutputTokens             int64
	ReservedAmount              money.Decimal  `gorm:"type:numeric(38,18)"`
	SettledAmount               *money.Decimal `gorm:"type:numeric(38,18)"`
	Status                      string
	DispatchStatus              string
	Outcome                     *string
	CreatedAt                   time.Time
	PreparedExpiresAt           time.Time
	SettledAt                   *time.Time
}

func (SupplyReservation) TableName() string { return "supply_reservations" }

type SupplyLedger struct {
	ID             int64 `gorm:"primaryKey"`
	ProviderID     int64
	Kind           string
	Amount         money.Decimal  `gorm:"type:numeric(38,18)"`
	SettledCost    *money.Decimal `gorm:"type:numeric(38,18)"`
	BalanceAfter   money.Decimal  `gorm:"type:numeric(38,18)"`
	IdempotencyKey *string
	ReservationID  *string `gorm:"type:uuid"`
	CreatedAt      time.Time
}

func (SupplyLedger) TableName() string { return "supply_ledger" }

func (ProviderUpstream) TableName() string { return "provider_upstreams" }

// SystemConfig maps system_configs — runtime-mutable integration credentials
// (LLMGateway / ModelCatalog) held one config_key per
// row. Sensitive fields inside `value` are AES-GCM ciphertext prefixed
// `enc:v1:` (see internal/pkg/configcrypt).
type SystemConfig struct {
	ConfigKey string `gorm:"column:config_key;primaryKey"`
	Value     []byte `gorm:"type:jsonb"`
	UpdatedBy *int64
	UpdatedAt time.Time
	Version   int
}

func (SystemConfig) TableName() string { return "system_configs" }
