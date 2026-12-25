package biz

import (
	"context"
	"encoding/json"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// LogItem is a request-log row (§8.1).
type LogItem struct {
	RequestID            string
	Time                 time.Time
	ClientIP             *string
	IsStream             *bool
	RequestPath          *string
	LyraExecutionID      *string
	LyraParentRequestID  *string
	LyraExecution        *LogLyraExecution
	LyraAttempt          *LogLyraAttempt
	RoutingTrace         *RoutingTrace
	UserName             string
	UserID               int64
	APIKeyName           string
	APIKeyID             int64
	Model                string
	ResponseModel        string
	FirstTokenMs         int
	DurationMs           int
	OriginalCostUsdCents *int64
	CostUsdCents         int64
	OriginalCostUSD      *string
	CostUSD              string
	Settled              bool
	BillingStatus        string
	OK                   bool
	ErrorCode            string
	IsFallback           bool
	InputTokens          int
	OutputTokens         int
	CachedTokens         int
	ReasoningTokens      int
	CacheWrite5mTokens   int
	CacheWrite1hTokens   int
	CacheWriteTokens     int
}

type LogLyraExecution struct {
	ExecutionID  string
	AttemptCount int
	Model        string
	Mode         string
	Status       string
	StartedAt    time.Time
	FinishedAt   *time.Time
	InputTokens  int
	OutputTokens int
	TotalTokens  int
	CostUSD      string
}

type LogLyraAttempt struct {
	Role      string
	Status    string
	StartedAt time.Time
	EndedAt   *time.Time
}

// LogDetail extends LogItem with request/response snippets (§8.2).
type LogDetail struct {
	LogItem
	RequestSnippet    string
	ResponseSnippet   string
	RequestHeaders    map[string]string
	UpstreamRequestID string
	Family            string
	ErrorReason       string
	Billing           *BillingBreakdown
	ProviderUsage     json.RawMessage
	ToolFacts         json.RawMessage
	ToolBilling       *ToolBillingDetail
	LyraContent       *LogLyraContent
}

type LogLyraContent struct {
	Request             json.RawMessage            `json:"request"`
	RequestJSON         string                     `json:"request_json"`
	Output              string                     `json:"output"`
	Redacted            bool                       `json:"redacted"`
	ExpiresAt           string                     `json:"expires_at"`
	OriginalRequest     json.RawMessage            `json:"original_request,omitempty"`
	OriginalRequestJSON *string                    `json:"original_request_json,omitempty"`
	Candidates          *[]LogLyraContentCandidate `json:"candidates,omitempty"`
}

type LogLyraContentCandidate struct {
	RequestID string `json:"request_id"`
	Model     string `json:"model"`
	Output    string `json:"output"`
}

// ToolBillingDetail is the independently persisted managed-tool settlement.
// Its status must not be inferred from the LLM Usage settled flag.
type ToolBillingDetail struct {
	Status          string
	SuccessfulCalls int64
	OriginalCostUSD string
	CostUSD         string
	SettledAt       *time.Time
	Billing         *BillingBreakdown
}

const (
	LogViewGrouped   = "grouped"
	LogViewLyraCalls = "lyra_calls"
)

// LogFilter carries the logs/list query (§8.1).
type LogFilter struct {
	Scope    string
	Query    string
	Status   string // all | ok | fail
	From     time.Time
	To       time.Time
	UserID   *int64
	APIKeyID *int64
	Model    string

	View        string
	ExecutionID string
}

// LogsRepo is the analytics-read port for Call Logs.
type LogsRepo interface {
	List(ctx context.Context, scope UserScope, f LogFilter, offset, limit int) ([]*LogItem, int64, error)
	Detail(ctx context.Context, scope UserScope, requestID string, keyID *int64) (*LogDetail, error)
}

// LogsUsecase serves the request-log surface (§8).
type LogsUsecase struct {
	repo       LogsRepo
	identities *IdentityUsecase
	log        *log.Helper
}

// NewLogsUsecase constructs the logs usecase.
func NewLogsUsecase(repo LogsRepo, identities *IdentityUsecase, logger log.Logger) *LogsUsecase {
	return &LogsUsecase{repo: repo, identities: identities, log: log.NewHelper(logger)}
}

// ResolveLogTime maps a time keyword (1h/1d/7d/30d/custom) to a window.
// "today" remains an alias for older clients.
// enforcing the 30-day custom-window cap (§8.1).
func ResolveLogTime(timeKey, from, to string) (time.Time, time.Time, error) {
	now := time.Now().UTC()
	switch timeKey {
	case "1h":
		return now.Add(-time.Hour), now, nil
	case "1d":
		return now.Add(-24 * time.Hour), now, nil
	case "today":
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC), now, nil
	case "", "7d":
		return now.AddDate(0, 0, -7), now, nil
	case "30d":
		return now.AddDate(0, 0, -30), now, nil
	case "custom":
		return ResolveRFC3339Range(from, to, 30*24*time.Hour)
	default:
		return time.Time{}, time.Time{}, apierr.New(apierr.ValidationFailed, "invalid time")
	}
}

// List returns paginated request logs (§8.1).
func (uc *LogsUsecase) List(ctx context.Context, userID int64, f LogFilter, offset, limit int) ([]*LogItem, int64, error) {
	scope, err := uc.identities.ResolveUserScope(ctx, userID)
	if err != nil {
		return nil, 0, err
	}
	return uc.repo.List(ctx, *scope, f, offset, limit)
}

// Detail returns a single log with snippets (§8.2).
func (uc *LogsUsecase) Detail(ctx context.Context, userID int64, requestID string, keyID *int64) (*LogDetail, error) {
	scope, err := uc.identities.ResolveUserScope(ctx, userID)
	if err != nil {
		return nil, err
	}
	d, err := uc.repo.Detail(ctx, *scope, requestID, keyID)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, apierr.New(apierr.LogNotFound, "log not found")
	}
	return d, nil
}
