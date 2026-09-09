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
	ID                 int64 `gorm:"primaryKey"`
	Email              string
	EmailNormalized    string
	PasswordHash       string
	Name               string
	AvatarURL          *string
	Status             string
	Locale             string
	LocaleConfirmedAt  *time.Time
	Timezone           string
	LastLoginAt        *time.Time
	PasswordChangedAt  *time.Time
	DefaultWorkspaceID *int64
	AccountContact     *string
	BillingContact     *string
	IsProfileComplete  bool
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

func (User) TableName() string { return "users" }

// OAuthAccount maps oauth_accounts (§2.1).
type OAuthAccount struct {
	ID                    int64 `gorm:"primaryKey"`
	UserID                int64
	Provider              string
	ProviderUID           string
	ProviderEmail         *string
	ProviderEmailVerified bool
	BoundAt               time.Time
}

func (OAuthAccount) TableName() string { return "oauth_accounts" }

// Session maps sessions (§2.1): refresh-token rotation chain.
type Session struct {
	ID               int64 `gorm:"primaryKey"`
	UserID           int64
	RefreshTokenHash string
	ParentTokenHash  *string
	DeviceInfo       *string
	DeviceKeyHash    *string
	MFAAuthenticated bool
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

type UserMFAFactor struct {
	ID                  int64 `gorm:"primaryKey"`
	UserID              int64
	FactorType          string
	Status              string
	SecretCiphertext    string
	EnrollmentSessionID *int64
	LastAcceptedStep    *int64
	ExpiresAt           *time.Time
	VerifiedAt          *time.Time
	DisabledAt          *time.Time
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

func (UserMFAFactor) TableName() string { return "user_mfa_factors" }

type UserMFARecoveryCode struct {
	ID        int64 `gorm:"primaryKey"`
	FactorID  int64
	UserID    int64
	CodeHash  string
	UsedAt    *time.Time
	CreatedAt time.Time
}

func (UserMFARecoveryCode) TableName() string { return "user_mfa_recovery_codes" }

type MFALoginChallenge struct {
	TokenHash     string `gorm:"primaryKey"`
	UserID        int64
	Purpose       string
	Remember      bool
	DeviceInfo    *string
	DeviceKeyHash *string
	ClientIP      *string `gorm:"type:inet"`
	Attempts      int16
	ExpiresAt     time.Time
	ConsumedAt    *time.Time
	CreatedAt     time.Time
}

func (MFALoginChallenge) TableName() string { return "mfa_login_challenges" }

// OAuthState maps oauth_states (§2.1).
type OAuthState struct {
	State        string `gorm:"primaryKey"`
	Intent       string
	Provider     string
	Redirect     string
	Locale       string
	UserID       *int64
	SessionID    *int64
	CodeVerifier *string
	ExpiresAt    time.Time
}

func (OAuthState) TableName() string { return "oauth_states" }

// PasswordResetToken maps password_reset_tokens (§2.1).
type PasswordResetToken struct {
	TokenHash string `gorm:"primaryKey"`
	UserID    int64
	ExpiresAt time.Time
	UsedAt    *time.Time
}

func (PasswordResetToken) TableName() string { return "password_reset_tokens" }

// AccountClosureRequest maps account_closure_requests (§2.1).
type AccountClosureRequest struct {
	ID              int64 `gorm:"primaryKey"`
	UserID          int64
	Status          string
	Reason          *string
	RequestedAt     time.Time
	CancelableUntil time.Time
	ProcessedAt     *time.Time
}

func (AccountClosureRequest) TableName() string { return "account_closure_requests" }

// EmailDedupe maps email_dedupe (§2.10): short-window email-send throttle.
type EmailDedupe struct {
	DedupeKey string `gorm:"column:dedupe_key;primaryKey"`
	SentAt    time.Time
	ExpiresAt time.Time
}

func (EmailDedupe) TableName() string { return "email_dedupe" }

// Workspace maps workspaces (§2.2).
type Workspace struct {
	ID                  int64 `gorm:"primaryKey"`
	Type                string
	Label               string
	OwnerUserID         int64
	Timezone            string
	APIKeyDefaultLimits []byte `gorm:"type:jsonb"`
	Settings            []byte `gorm:"type:jsonb"`
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

func (Workspace) TableName() string { return "workspaces" }

// WorkspaceMember maps workspace_members (§2.2).
type WorkspaceMember struct {
	ID               int64 `gorm:"primaryKey"`
	WorkspaceID      int64
	UserID           *int64
	Email            string
	Name             *string
	Role             string
	Status           string
	InvitedBy        *int64
	JoinedAt         *time.Time
	LastActiveAt     *time.Time
	RemovedAt        *time.Time
	DayLimitUsdCents *int64
	D7LimitUsdCents  *int64 `gorm:"column:d7_limit_usd_cents"`
	D30LimitUsdCents *int64 `gorm:"column:d30_limit_usd_cents"`
	LimitsAnchor     *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (WorkspaceMember) TableName() string { return "workspace_members" }

// WorkspaceInvite maps workspace_invites (§2.2).
type WorkspaceInvite struct {
	ID           int64 `gorm:"primaryKey"`
	WorkspaceID  int64
	MemberID     int64
	Email        string
	TokenHash    string
	InvitedBy    int64
	ExpiresAt    time.Time
	AcceptedAt   *time.Time
	RejectedAt   *time.Time
	RevokedAt    *time.Time
	ResentCount  int
	LastResentAt *time.Time
	CreatedAt    time.Time
}

func (WorkspaceInvite) TableName() string { return "workspace_invites" }

// WorkspaceAuditPolicy controls user-visible operation log collection and retention.
type WorkspaceAuditPolicy struct {
	WorkspaceID       int64 `gorm:"primaryKey"`
	Enabled           bool
	RetentionDays     int
	Version           int
	UpdatedByMemberID int64
	UpdatedAt         time.Time
}

func (WorkspaceAuditPolicy) TableName() string { return "workspace_audit_policies" }

// AuditEvent is an append-only, workspace-scoped user operation record.
type AuditEvent struct {
	ID            int64 `gorm:"primaryKey"`
	WorkspaceID   int64
	ActorUserID   int64
	ActorMemberID int64
	ActorRole     string
	Action        string
	TargetType    *string
	TargetID      *string
	TargetName    *string
	Outcome       string
	BusinessCode  int
	TraceID       *string
	SourceIP      *string `gorm:"type:inet"`
	UserAgent     *string
	Attributes    []byte `gorm:"type:jsonb"`
	OccurredAt    time.Time
}

func (AuditEvent) TableName() string { return "audit_events" }

// Wallet maps wallets (§2.4).
type Wallet struct {
	WorkspaceID                           int64 `gorm:"primaryKey"`
	BalanceUsdCents                       int64
	MonthSpendUsdCents                    int64
	BalanceUSD                            string `gorm:"column:balance_usd;type:numeric(38,18)"`
	RefundableBalanceUSD                  string `gorm:"column:refundable_balance_usd;type:numeric(38,18)"`
	MonthSpendUSD                         string `gorm:"column:month_spend_usd;type:numeric(38,18)"`
	CreditLimitUSD                        string `gorm:"column:credit_limit_usd;type:numeric(38,18)"`
	BalanceAlertUsdCents                  int64
	BalanceAlertNotificationIntervalHours *int
	BalanceAlertNotificationMaxCount      *int
	BillingEmail                          *string
	TaxID                                 *string
	Currency                              string
	Version                               int
	CreatedAt                             time.Time
	UpdatedAt                             time.Time
}

func (Wallet) TableName() string { return "wallets" }

type BalanceAlertNotificationState struct {
	WorkspaceID       int64 `gorm:"primaryKey"`
	CycleNo           int64
	IsBelow           bool
	NotificationCount int
	LastIssuedAt      *time.Time
	UpdatedAt         time.Time
}

func (BalanceAlertNotificationState) TableName() string {
	return "balance_alert_notification_states"
}

type BalanceAlertNotificationIssuance struct {
	WorkspaceID          int64 `gorm:"primaryKey"`
	CycleNo              int64 `gorm:"primaryKey"`
	Sequence             int   `gorm:"primaryKey"`
	BalanceUsdCents      int64
	BalanceAlertUsdCents int64
	Attempt              int
	NextAttemptAt        time.Time
	LastError            *string
	FailedAt             *time.Time
	CreatedAt            time.Time
	ProcessedAt          *time.Time
}

func (BalanceAlertNotificationIssuance) TableName() string {
	return "balance_alert_notification_issuances"
}

// Subscription maps subscriptions (§2.4).
type Subscription struct {
	WorkspaceID          int64 `gorm:"primaryKey"`
	Tier                 string
	Status               string
	PaymentMode          string
	UpgradeMode          string
	MonthlyCreditLimit   int64
	CreditsUsed          int64
	CreditsUsedExact     string `gorm:"column:credits_used_exact;type:numeric(38,18)"`
	CurrentPeriodStart   time.Time
	CurrentPeriodEnd     time.Time
	CancelAtPeriodEnd    bool
	StripeSubscriptionID *string
	FallbackModel        *string
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

func (Subscription) TableName() string { return "subscriptions" }

// PaymentMethod maps payment_methods (§2.4).
type PaymentMethod struct {
	WorkspaceID               int64 `gorm:"primaryKey"`
	StripeCustomerID          string
	DefaultCardBrand          *string
	DefaultCardLast4          *string
	ExpMonth                  *int16
	ExpYear                   *int16
	StripeCustomerNameLabel   *string
	StripeCustomerNameVersion *int16
	CreatedAt                 time.Time
	UpdatedAt                 time.Time
}

func (PaymentMethod) TableName() string { return "payment_methods" }

// BillingRecord maps billing_records (§2.4).
type BillingRecord struct {
	ID             int64 `gorm:"primaryKey"`
	WorkspaceID    int64
	Time           time.Time
	Type           string
	AmountUsdCents int64
	InvoiceID      *string
	Status         string
	Note           *string
	Source         string
	SourceRef      *string
	CreatedAt      time.Time
}

func (BillingRecord) TableName() string { return "billing_records" }

// WorkspaceDailySettlement maps the T+1 Workspace-local Usage statement row.
type WorkspaceDailySettlement struct {
	ID                 int64 `gorm:"primaryKey"`
	WorkspaceID        int64
	BillingDay         string `gorm:"type:date"`
	Timezone           string
	PeriodStart        time.Time
	PeriodEnd          time.Time
	UsageSpendUSD      string
	UsageSpendUsdCents int64
	BalanceAfterUSD    string
	SettledAt          time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

func (WorkspaceDailySettlement) TableName() string { return "workspace_daily_settlements" }

// WorkspaceDailySettlementProjectionState marks the earliest instant from
// which wallet movements are complete enough to derive exact day-end balances.
type WorkspaceDailySettlementProjectionState struct {
	ID               int16 `gorm:"primaryKey"`
	HistoryStartedAt time.Time
	CreatedAt        time.Time
}

func (WorkspaceDailySettlementProjectionState) TableName() string {
	return "workspace_daily_settlement_projection_state"
}

// WalletBalanceEvent records non-Usage wallet movements. Usage debits remain
// authoritative in the physical Usage tables and are not duplicated here.
type WalletBalanceEvent struct {
	ID              int64 `gorm:"primaryKey"`
	WorkspaceID     int64
	Kind            string
	DeltaUSD        string `gorm:"column:delta_usd;type:numeric(38,18)"`
	BalanceAfterUSD string `gorm:"column:balance_after_usd;type:numeric(38,18)"`
	SourceRef       *string
	OccurredAt      time.Time
	CreatedAt       time.Time
}

func (WalletBalanceEvent) TableName() string { return "wallet_balance_events" }

// TopupSession maps topup_sessions (§2.4).
type TopupSession struct {
	ID               int64 `gorm:"primaryKey"`
	WorkspaceID      int64
	StripeSessionID  *string
	AmountUsdCents   int64
	RefundedUsdCents int64
	BillingEmail     string
	TaxID            *string
	PONumber         *string
	Status           string
	InvoiceID        *string
	PostedAt         *time.Time
	ExpiresAt        *time.Time
	CanceledAt       *time.Time
	CreatedAt        time.Time
}

func (TopupSession) TableName() string { return "topup_sessions" }

type TopupRefundRequest struct {
	RequestID              string `gorm:"primaryKey"`
	WorkspaceID            int64
	TopupSessionID         int64
	AmountUsdCents         int64
	StripeRefundID         *string
	Status                 string
	WalletBalanceBeforeUSD string `gorm:"column:wallet_balance_before_usd"`
	WalletBalanceAfterUSD  string `gorm:"column:wallet_balance_after_usd"`
	Reason                 string
	FailureCode            *string
	CreatedAt              time.Time
	UpdatedAt              time.Time
}

func (TopupRefundRequest) TableName() string { return "topup_refund_requests" }

// Invoice maps invoices (§2.4).
type Invoice struct {
	ID              int64 `gorm:"primaryKey"`
	WorkspaceID     int64
	StripeInvoiceID string
	AmountUsdCents  int64
	Status          string
	PDFURL          *string
	HostedURL       *string
	IssuedAt        time.Time
	CreatedAt       time.Time
}

func (Invoice) TableName() string { return "invoices" }

// PrivacyExport maps privacy_exports (§2.9).
type PrivacyExport struct {
	ID                int64 `gorm:"primaryKey"`
	WorkspaceID       int64
	UserID            int64
	Type              string
	Status            string
	Filters           []byte `gorm:"type:jsonb"`
	FilePath          *string
	SHA256            *string `gorm:"column:sha256"`
	SizeBytes         *int64
	DownloadExpiresAt *time.Time
	ErrorReason       *string
	RequestedAt       time.Time
	ReadyAt           *time.Time
}

func (PrivacyExport) TableName() string { return "privacy_exports" }

type BillingExportJob struct {
	ID                int64 `gorm:"primaryKey"`
	WorkspaceID       int64
	RequestedByUserID int64
	RetryRequestHash  *string
	PeriodType        string
	Period            string
	Timezone          string
	RangeStart        time.Time
	RangeEnd          time.Time
	DataAsOf          *time.Time
	Status            string
	ObjectKey         *string
	FileName          string
	SHA256            *string `gorm:"column:sha256"`
	SizeBytes         int64
	RequestCount      int64
	ErrorReason       *string
	Attempt           int
	RequestedAt       time.Time
	QueuedAt          time.Time
	StartedAt         *time.Time
	ReadyAt           *time.Time
	UpdatedAt         time.Time
	StorageLocator    []byte `gorm:"type:jsonb"`
}

func (BillingExportJob) TableName() string { return "billing_export_jobs" }

// RoutingRule maps routing_rules (§2.5): a policy = allowed_models + fallback
// strategy, bound to api keys via RoutingPolicyBinding.
type RoutingRule struct {
	ID             int64 `gorm:"primaryKey"`
	WorkspaceID    int64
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
	ID          int64 `gorm:"primaryKey"`
	PolicyID    int64
	APIKeyID    int64
	WorkspaceID int64
	CreatedAt   time.Time
}

func (RoutingPolicyBinding) TableName() string { return "routing_policy_bindings" }

// VirtualModel maps Platform-owned product models that are not supplied by the
// provider catalog. Restricted rows are only exposed through Workspace grants.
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

// WorkspaceModelEntitlement maps a source-specific Workspace model decision.
// The composite unique key is (workspace_id, model_slug, source).
type WorkspaceModelEntitlement struct {
	ID          int64 `gorm:"primaryKey"`
	WorkspaceID int64
	ModelSlug   string
	Effect      string
	Source      string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (WorkspaceModelEntitlement) TableName() string { return "workspace_model_entitlements" }

// Notification maps notifications (§2.11).
type Notification struct {
	ID          int64 `gorm:"primaryKey"`
	UserID      int64
	WorkspaceID *int64
	SourceRef   *string
	Kind        string
	Severity    string
	Title       []byte `gorm:"type:jsonb"`
	Body        []byte `gorm:"type:jsonb"`
	CTA         []byte `gorm:"column:cta;type:jsonb"`
	IsRead      bool
	ReadAt      *time.Time
	CreatedAt   time.Time
}

func (Notification) TableName() string { return "notifications" }

// UsageGuards maps usage_guards (§2.6).
type UsageGuards struct {
	WorkspaceID                            int64 `gorm:"primaryKey"`
	MonthlyBudgetUsdCents                  *int64
	MonthlyBudgetNotificationPercent       *int
	MonthlyBudgetNotificationIntervalHours *int
	MonthlyBudgetNotificationMaxCount      *int
	PremiumModelGuardEnabled               bool
	PremiumModels                          []byte `gorm:"type:jsonb"`
	BillingWindow                          string
	UpdatedAt                              time.Time
}

func (UsageGuards) TableName() string { return "usage_guards" }

type MonthlyBudgetNotificationIssuance struct {
	WorkspaceID         int64     `gorm:"primaryKey"`
	PeriodStart         time.Time `gorm:"primaryKey;type:date"`
	Sequence            int       `gorm:"primaryKey"`
	StagePercent        *int
	Timezone            *string
	RangeStart          *time.Time
	RangeEnd            *time.Time
	BudgetUsdCents      int64
	NotificationPercent int
	SpendUsdCents       int64
	Attempt             int
	NextAttemptAt       time.Time
	LastError           *string
	FailedAt            *time.Time
	CreatedAt           time.Time
	ProcessedAt         *time.Time
}

func (MonthlyBudgetNotificationIssuance) TableName() string {
	return "monthly_budget_notification_issuances"
}

// EventOutbox maps event_outbox (§2.10).
type EventOutbox struct {
	ID            int64 `gorm:"primaryKey"`
	Aggregate     string
	AggregateID   string
	Event         string
	Payload       []byte `gorm:"type:jsonb"`
	Attempt       int
	NextAttemptAt time.Time
	ProcessedAt   *time.Time
	CreatedAt     time.Time
}

func (EventOutbox) TableName() string { return "event_outbox" }

// UsageRecord is written to a Workspace-type-specific physical Usage parent.
type UsageRecord struct {
	RequestID                 string `gorm:"column:request_id;type:uuid"`
	UsageReportSchemaVersion  *int   `gorm:"column:usage_report_schema_version"`
	ResourceStatus            *string
	DeliveryStatus            *string
	UpstreamRequestID         *string
	ClientIP                  *string `gorm:"type:inet"`
	IsStream                  *bool
	RequestPath               *string `gorm:"type:varchar(256)"`
	RouteTrace                []byte  `gorm:"type:jsonb"`
	WorkspaceID               int64
	APIKeyID                  int64
	MemberID                  int64
	UserID                    int64
	Model                     string
	ResponseModel             *string
	Family                    string
	Vendor                    string
	BillingType               string
	FirstTokenMs              int
	DurationMs                int
	InputTokens               int
	OutputTokens              int
	CachedTokens              int
	ReasoningTokens           int
	CacheWrite5mTokens        int    `gorm:"column:cache_write_5m_tokens"`
	CacheWrite1hTokens        int    `gorm:"column:cache_write_1h_tokens"`
	DiscountSnapshot          []byte `gorm:"column:billing_discount_snapshot;type:jsonb"`
	OriginalCostUsdCents      *int64
	CostUsdCents              int64
	OriginalCostUSD           *string    `gorm:"column:original_cost_usd;type:numeric(38,18)"`
	CostUSD                   string     `gorm:"column:cost_usd;type:numeric(38,18)"`
	BillingBreakdown          []byte     `gorm:"type:jsonb"`
	BillingSource             *string    `gorm:"column:billing_source"`
	BillingEventID            *string    `gorm:"column:billing_event_id"`
	BillingSchemaVersion      *int       `gorm:"column:billing_schema_version"`
	BillingEventPayload       []byte     `gorm:"column:billing_event_payload;type:jsonb"`
	BillingDiscountOffPercent *string    `gorm:"column:billing_discount_off_percent;type:numeric(5,2)"`
	BillingBilledAt           *time.Time `gorm:"column:billing_billed_at"`
	BillingSettledAt          *time.Time `gorm:"column:billing_settled_at"`
	BillingFailureReason      *string    `gorm:"column:billing_failure_reason"`
	BillingStatus             string     `gorm:"column:billing_status"`
	CreditsCharged            int64
	IsFallback                bool
	Settled                   bool
	OK                        bool `gorm:"column:ok"`
	ErrorCode                 *string
	Ts                        time.Time
	ProviderUsage             []byte `gorm:"type:jsonb"`
	ToolFacts                 []byte `gorm:"type:jsonb"`
	ToolPricingSnapshot       []byte `gorm:"column:tool_pricing_snapshot;type:jsonb"`
	ToolSuccessfulCalls       int64
	ToolOriginalCostUSD       *string `gorm:"column:tool_original_cost_usd;type:numeric(38,18)"`
	ToolCostUSD               string  `gorm:"column:tool_cost_usd;type:numeric(38,18)"`
	ToolCostUsdCents          int64
	ToolBillingBreakdown      []byte `gorm:"type:jsonb"`
	ToolBillingStatus         string
	ToolBillingSettledAt      *time.Time
}

// APIKey maps api_keys (§2.3).
type APIKey struct {
	ID               int64 `gorm:"primaryKey"`
	WorkspaceID      int64
	MemberID         *int64
	OwnerUserID      *int64
	OwnerKind        string
	OwnerName        string `gorm:"->;column:owner_name"`
	Name             string
	Use              *string
	BillingType      string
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

// APIKeySecretHistory maps api_key_secret_history (§2.3): rotate grace window.
type APIKeySecretHistory struct {
	ID         int64 `gorm:"primaryKey"`
	APIKeyID   int64
	SecretHash string
	ValidUntil time.Time
	CreatedAt  time.Time
}

func (APIKeySecretHistory) TableName() string { return "api_key_secret_history" }

// WorkspaceModelDiscount maps workspace_model_discounts: per-workspace,
// per-model/family pricing discounts (workspace-specific).
type WorkspaceModelDiscount struct {
	ID                 int64 `gorm:"primaryKey"`
	WorkspaceID        int64
	TargetType         string
	TargetKey          string
	DiscountOffPercent money.Decimal `gorm:"column:discount_off_percent;type:numeric(5,2)"`
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

func (WorkspaceModelDiscount) TableName() string { return "workspace_model_discounts" }

// Model maps the models catalog table (§2.8).
type Model struct {
	Slug             string `gorm:"primaryKey"`
	Family           string
	Capabilities     []byte `gorm:"type:jsonb"`
	ModalityInput    []byte `gorm:"type:jsonb"`
	ModalityOutput   []byte `gorm:"type:jsonb"`
	ContextWindow    int
	Status           string
	PublishTimestamp int64
	BillingUnit      string
	PricingHeadline  []byte `gorm:"type:jsonb"`
	PriceItems       []byte `gorm:"type:jsonb"`
	DeprecatedAt     *time.Time
	SunsetAt         *time.Time
	UpdatedAt        time.Time
}

func (Model) TableName() string { return "models" }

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

type WorkspaceSupplyProvider struct {
	ID               int64 `gorm:"primaryKey"`
	WorkspaceID      int64
	Name             string
	Protocol         string
	BaseURL          string
	APIKeyEncrypted  string
	Enabled          bool
	AvailableBalance money.Decimal `gorm:"type:numeric(38,18)"`
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (WorkspaceSupplyProvider) TableName() string { return "workspace_supply_providers" }

type WorkspaceSupplyModel struct {
	ID          int64 `gorm:"primaryKey"`
	WorkspaceID int64
	Slug        string
	DisplayName string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (WorkspaceSupplyModel) TableName() string { return "workspace_supply_models" }

type WorkspaceSupplyModelOffer struct {
	ID               int64 `gorm:"primaryKey"`
	WorkspaceID      int64
	ModelID          int64
	ProviderID       int64
	UpstreamModel    string
	InputPrice       money.Decimal `gorm:"type:numeric(38,18)"`
	OutputPrice      money.Decimal `gorm:"type:numeric(38,18)"`
	CachedInputPrice money.Decimal `gorm:"type:numeric(38,18)"`
	Priority         int
	MaxInputTokens   int64
	MaxOutputTokens  int64
	Enabled          bool
	Version          int64
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (WorkspaceSupplyModelOffer) TableName() string { return "workspace_supply_model_offers" }

type WorkspaceSupplyReservation struct {
	ID               string `gorm:"primaryKey;type:uuid"`
	WorkspaceID      int64
	APIKeyID         int64
	RequestID        string `gorm:"type:uuid"`
	ModelSlug        string
	ProviderID       int64
	OfferID          int64
	OfferVersion     int64
	Protocol         string
	UpstreamModel    string
	InputPrice       money.Decimal `gorm:"type:numeric(38,18)"`
	OutputPrice      money.Decimal `gorm:"type:numeric(38,18)"`
	CachedInputPrice money.Decimal `gorm:"type:numeric(38,18)"`
	MaxInputTokens   int64
	MaxOutputTokens  int64
	ReservedAmount   money.Decimal  `gorm:"type:numeric(38,18)"`
	SettledAmount    *money.Decimal `gorm:"type:numeric(38,18)"`
	Status           string
	Outcome          *string
	CreatedAt        time.Time
	SettledAt        *time.Time
}

func (WorkspaceSupplyReservation) TableName() string { return "workspace_supply_reservations" }

type WorkspaceSupplyLedger struct {
	ID             int64 `gorm:"primaryKey"`
	WorkspaceID    int64
	ProviderID     int64
	Kind           string
	Amount         money.Decimal  `gorm:"type:numeric(38,18)"`
	SettledCost    *money.Decimal `gorm:"type:numeric(38,18)"`
	BalanceAfter   money.Decimal  `gorm:"type:numeric(38,18)"`
	IdempotencyKey *string
	ReservationID  *string `gorm:"type:uuid"`
	CreatedAt      time.Time
}

func (WorkspaceSupplyLedger) TableName() string { return "workspace_supply_ledger" }

func (ProviderUpstream) TableName() string { return "provider_upstreams" }

// SystemConfig maps system_configs — runtime-mutable integration credentials
// (Stripe / Mail / OAuth / LLMGateway / ModelCatalog) held one config_key per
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

// LegalDocumentDraft maps the singleton mutable legal-document bundle.
type LegalDocumentDraft struct {
	SingletonKey int16 `gorm:"column:singleton_key;primaryKey"`
	Version      int64
	Documents    []byte `gorm:"type:jsonb"`
	UpdatedBy    *int64
	UpdatedAt    time.Time
}

func (LegalDocumentDraft) TableName() string { return "legal_document_drafts" }

// LegalDocumentRevision maps an immutable, complete published bundle.
type LegalDocumentRevision struct {
	Revision    int64  `gorm:"primaryKey"`
	Documents   []byte `gorm:"type:jsonb"`
	PublishedBy *int64
	PublishedAt time.Time
}

func (LegalDocumentRevision) TableName() string { return "legal_document_revisions" }
