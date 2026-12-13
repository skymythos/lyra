package biz

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/usageparser"
	"github.com/google/uuid"
)

// BillingLineItem is an immutable per-request pricing snapshot.
type BillingLineItem struct {
	ItemID                 string  `json:"item_id"`
	Quantity               int     `json:"quantity"`
	Unit                   string  `json:"unit"`
	PriceUnit              string  `json:"price_unit,omitempty"`
	PricingType            string  `json:"pricing_type,omitempty"`
	UnitPriceUSD           float64 `json:"unit_price_usd,omitempty"`
	UnitPriceUSDExact      string  `json:"unit_price_usd_exact,omitempty"`
	UnitPriceUSDPer1M      float64 `json:"unit_price_usd_per_1m"`
	UnitPriceUSDPer1MExact string  `json:"unit_price_usd_per_1m_exact,omitempty"`
	OriginalCostUSD        float64 `json:"original_cost_usd"`
	CostUSD                float64 `json:"cost_usd"`
	OriginalCostUSDExact   string  `json:"original_cost_usd_exact,omitempty"`
	CostUSDExact           string  `json:"cost_usd_exact,omitempty"`
}

// BillingBreakdown captures the prices used when the request was
// settled. Exact decimal strings are authoritative; numeric fields remain for
// compatibility with older consumers.
type BillingBreakdown struct {
	Currency              string            `json:"currency"`
	OriginalCostUSD       float64           `json:"original_cost_usd"`
	SubtotalUSD           float64           `json:"subtotal_usd"`
	RoundingAdjustmentUSD float64           `json:"rounding_adjustment_usd"`
	ChargedCostUSD        float64           `json:"charged_cost_usd"`
	OriginalCostUSDExact  string            `json:"original_cost_usd_exact,omitempty"`
	SubtotalUSDExact      string            `json:"subtotal_usd_exact,omitempty"`
	ChargedCostUSDExact   string            `json:"charged_cost_usd_exact,omitempty"`
	Items                 []BillingLineItem `json:"items"`
	Mode                  string            `json:"mode,omitempty"`
	Effort                string            `json:"effort,omitempty"`
	Complexity            string            `json:"complexity,omitempty"`
	TriggerReasons        []string          `json:"trigger_reasons,omitempty"`
	StopReason            string            `json:"stop_reason,omitempty"`
}

// RoutingTrace is the immutable, privacy-bounded snapshot of the routing
// policy decisions actually made by Gateway for one request.
type RoutingTrace struct {
	Version        int                `json:"version"`
	PolicyID       string             `json:"policy_id"`
	PolicyName     string             `json:"policy_name"`
	PolicyVersion  int                `json:"policy_version"`
	FallbackMode   string             `json:"fallback_mode"`
	RequestedModel string             `json:"requested_model"`
	FinalModel     string             `json:"final_model"`
	ModelRewritten bool               `json:"model_rewritten"`
	Truncated      bool               `json:"truncated"`
	Steps          []RoutingTraceStep `json:"steps"`
}

// RoutingTraceStep is one ordered policy-decision or execution event. There is
// deliberately no free-form detail field that could retain request secrets.
type RoutingTraceStep struct {
	Sequence   int    `json:"sequence"`
	Kind       string `json:"kind"`
	Outcome    string `json:"outcome"`
	Model      string `json:"model,omitempty"`
	ReasonCode string `json:"reason_code,omitempty"`
}

// GatewayReportInput is the flattened, priced usage snapshot that the gateway
// usecase writes to the outbox after normalising the provider-native report.
type GatewayReportInput struct {
	RequestID              string
	LyraExecutionID        string
	LyraParentRequestID    string
	SupplyReservationID    string
	UnpriceableReason      string
	RetailPriceUnavailable bool
	ReportSchemaVersion    int
	ResourceStatus         string
	DeliveryStatus         string
	// UpstreamRequestID is opaque even when the provider returns digits only.
	UpstreamRequestID   string
	ClientIP            string
	IsStream            *bool
	RequestPath         string
	RouteTrace          *RoutingTrace
	APIKeyID            int64
	UserID              int64
	Model               string
	ResponseModel       string
	Family              string
	Vendor              string
	FirstTokenMs        int
	DurationMs          int
	InputTokens         int
	OutputTokens        int
	CachedTokens        int
	ReasoningTokens     int
	CacheWrite5mTokens  int
	CacheWrite1hTokens  int
	CacheWriteTokens    int
	CacheWrite30mTokens int
	CacheWrite12hTokens int
	// ProviderUsage is the immutable semantic JSON snapshot of the provider's
	// native usage object. Normalized token fields and Billing remain the only
	// inputs to settlement and historical billing display.
	ProviderUsage json.RawMessage
	// ToolFacts is a bounded, immutable snapshot of Gateway-executed tool type,
	// counts, provider identity and provider-native numeric usage. It never
	// contains tool arguments, results, credentials, or prices.
	ToolFacts json.RawMessage
	// ToolPricingSnapshot freezes managed WebSearch pricing when the v3 usage
	// fact is accepted and synchronously settled.
	ToolPricingSnapshot json.RawMessage
	// Tool billing fields describe the independent WebSearch charge lifecycle.
	ToolSuccessfulCalls int64
	ToolOriginalCostUSD string
	ToolCostUSD         string
	ToolBillingStatus   string
	ToolBilling         *BillingBreakdown
	// OriginalCostUsdCents projects the original cost for display.
	OriginalCostUsdCents *int64
	// CostUsdCents is a legacy compatibility projection. CostUSD is the
	// authoritative amount that is actually settled.
	CostUsdCents    int64
	OriginalCostUSD string
	CostUSD         string
	Billing         *BillingBreakdown
	IsFallback      bool
	OK              bool
	ErrorCode       string
	Ts              time.Time
}

const (
	maxUpstreamRequestIDRunes = 512
	maxRequestPathRunes       = 256
	maxRoutingTraceBytes      = 16 * 1024
	maxRoutingTraceSteps      = 32
	maxProviderUsageBytes     = 64 * 1024
	maxToolFactsBytes         = 64 * 1024
	maxToolFactEntries        = 8
	maxToolCallsPerRequest    = 32
	maxToolExecutionDuration  = 24 * time.Hour
	maxToolExecutionResults   = 1000
)

// SupplyUpstreamRequestIDUntrusted retains a successful reserved execution
// without treating a missing or malformed provider request ID as billable proof.
const SupplyUpstreamRequestIDUntrusted = "supply_upstream_request_id_untrusted"

// GatewayRepo persists validated usage reports before acknowledging them.
type GatewayRepo interface {
	ReportUsage(context.Context, *GatewayReportInput) error
	ReportUsageBatch(context.Context, []*GatewayReportInput) []error
	RecordUnpriceableSupplyUsage(context.Context, *GatewayUnpriceableSupplyUsage) error
}

// GatewayUnpriceableSupplyUsage carries a bounded native usage fact for a
// claimed supply reservation whose price cannot be determined safely.
type GatewayUnpriceableSupplyUsage struct {
	Report GatewayReportInput
	Reason string
}

// OutboxEvent is a row in event_outbox.
type OutboxEvent struct {
	ID            int64
	Aggregate     string
	AggregateID   string
	Event         string
	Payload       json.RawMessage
	NextAttemptAt time.Time
	UsageTs       time.Time
}

// GatewayUsecase implements the internal gateway usage/report handler.
type GatewayUsecase struct {
	repo    GatewayRepo
	keys    APIKeyContextLookup
	catalog GatewayModelCatalog
	log     *log.Helper
}

// GatewayModelCatalog is the narrow catalog view needed to attribute a
// successful usage fact to the canonical model family frozen at request time.
type GatewayModelCatalog interface {
	Get(context.Context, string) (*CatalogModel, error)
}

// GatewayRawReport is the provider-native report accepted at the HTTP boundary.
type GatewayRawReport struct {
	APIKeyID, LatencyMs                  int64
	RequestID, UpstreamRequestID         string
	LyraExecutionID, LyraParentRequestID string
	SupplyReservationID                  string
	ClientIP, RequestPath                string
	Model, ResponseModel, Family, Status string
	SchemaVersion                        int
	DeliveryStatus                       string
	Usage                                map[string]any
	ProviderUsage                        json.RawMessage
	ToolFacts                            json.RawMessage
	RouteTrace                           json.RawMessage
	FirstTokenLatencyMs                  *int64
	IsStream                             *bool
	Ts                                   time.Time
}

type gatewayToolFacts struct {
	Version int               `json:"version"`
	Entries []gatewayToolFact `json:"entries"`
}

type gatewayToolFact struct {
	ToolType         string                        `json:"tool_type"`
	ModelCallCount   int                           `json:"model_call_count"`
	ProviderAttempts []gatewayToolProviderAttempts `json:"provider_attempts,omitempty"`
	Executions       []gatewayToolExecution        `json:"executions,omitempty"`
}

type gatewayToolProviderAttempts struct {
	Provider       string            `json:"provider"`
	AttemptedCount int               `json:"attempted_count"`
	SucceededCount int               `json:"succeeded_count"`
	ProviderUsage  []json.RawMessage `json:"provider_usage,omitempty"`
}

type gatewayToolExecution struct {
	Sequence    int    `json:"sequence"`
	Status      string `json:"status"`
	StartedAt   string `json:"started_at"`
	DurationMs  int64  `json:"duration_ms"`
	ResultCount *int   `json:"result_count,omitempty"`
	ErrorCode   string `json:"error_code,omitempty"`
}

// GatewayReportResult exposes the two settled request-level amounts.
type GatewayReportResult struct {
	OriginalCostUSDCents int64
	CostUSDCents         int64
	OriginalCostUSD      string
	CostUSD              string
	Settled              bool
}

// GatewayReportError preserves the internal gateway response code without
// leaking transport concerns into the pricing implementation.
type GatewayReportError struct {
	HTTPStatus int
	Code       string
	Message    string
}

const (
	UsageReportMaxAgeDays   = 180
	maxUsageReportClockSkew = 5 * time.Minute
)

var ErrUsageReportTooOld = errors.New("usage timestamp exceeds the maximum report age")

func UsageReportCutoff(now time.Time) time.Time {
	return time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC).
		AddDate(0, 0, -UsageReportMaxAgeDays)
}

func (e *GatewayReportError) Error() string { return e.Message }

// NewGatewayUsecase constructs the gateway usecase.
func NewGatewayUsecase(repo GatewayRepo, keys APIKeyContextLookup, catalog GatewayModelCatalog, logger log.Logger) *GatewayUsecase {
	return &GatewayUsecase{repo: repo, keys: keys, catalog: catalog, log: log.NewHelper(logger)}
}

// ProcessUsage records provider-native usage and settles confirmed supply costs.
// Successful usage without an explicit local price remains unavailable.
func (uc *GatewayUsecase) ProcessUsage(ctx context.Context, raw GatewayRawReport) (GatewayReportResult, error) {
	return uc.processUsage(ctx, raw, uc.persistUsage)
}

// GatewayUsageBatchResult preserves the result/error pair for one input item.
type GatewayUsageBatchResult struct {
	Result GatewayReportResult
	Err    error
}

// ProcessUsageBatch validates each report independently, then settles every
// valid report before returning its result.
func (uc *GatewayUsecase) ProcessUsageBatch(ctx context.Context, raws []GatewayRawReport) []GatewayUsageBatchResult {
	results := make([]GatewayUsageBatchResult, len(raws))
	reports := make([]*GatewayReportInput, 0, len(raws))
	positions := make([]int, 0, len(raws))
	for i := range raws {
		var report GatewayReportInput
		result, err := uc.processUsage(ctx, raws[i], func(_ context.Context, in *GatewayReportInput) error {
			report = *in
			return ValidateUsageReport(&report)
		})
		if err != nil {
			results[i].Err = err
			continue
		}
		results[i].Result = result
		reports = append(reports, &report)
		positions = append(positions, i)
	}
	if len(reports) == 0 {
		return results
	}
	itemErrs := uc.repo.ReportUsageBatch(ctx, reports)
	for i, position := range positions {
		if len(itemErrs) != len(reports) {
			results[position].Err = gatewayUsagePersistenceError(fmt.Errorf("usage batch repository returned %d item errors for %d reports", len(itemErrs), len(reports)))
			continue
		}
		results[position].Err = gatewayUsagePersistenceError(itemErrs[i])
		if results[position].Err == nil {
			results[position].Result = gatewayReportResultFromInput(reports[i])
		}
	}
	return results
}

func (uc *GatewayUsecase) processUsage(ctx context.Context, raw GatewayRawReport, persist func(context.Context, *GatewayReportInput) error) (GatewayReportResult, error) {
	status, err := canonicalGatewayUsageStatus(raw.Status)
	if err != nil {
		return GatewayReportResult{}, &GatewayReportError{HTTPStatus: 400, Code: "invalid_request", Message: err.Error()}
	}
	raw.Status = status
	clientIP, err := canonicalGatewayClientIP(raw.ClientIP)
	if err != nil {
		return GatewayReportResult{}, &GatewayReportError{HTTPStatus: 400, Code: "invalid_request", Message: err.Error()}
	}
	requestPath, err := canonicalGatewayRequestPath(raw.RequestPath)
	if err != nil {
		return GatewayReportResult{}, &GatewayReportError{HTTPStatus: 400, Code: "invalid_request", Message: err.Error()}
	}
	routeTrace, err := canonicalGatewayRouteTrace(raw.RouteTrace)
	if err != nil {
		return GatewayReportResult{}, &GatewayReportError{HTTPStatus: 400, Code: "invalid_request", Message: err.Error()}
	}
	effectiveModel := strings.TrimSpace(raw.Model)
	if raw.Status == "success" && effectiveModel == "" {
		return GatewayReportResult{}, &GatewayReportError{
			HTTPStatus: 400,
			Code:       "invalid_request",
			Message:    "usage report model is required for successful requests",
		}
	}
	if routeTrace != nil && routeTrace.FinalModel != effectiveModel {
		return GatewayReportResult{}, &GatewayReportError{
			HTTPStatus: 400,
			Code:       "invalid_request",
			Message:    "usage report model does not match route_trace.final_model",
		}
	}
	providerUsage, err := canonicalGatewayProviderUsage(raw.ProviderUsage, raw.Usage)
	if err != nil {
		return GatewayReportResult{}, &GatewayReportError{HTTPStatus: 400, Code: "invalid_request", Message: err.Error()}
	}
	toolFacts, err := canonicalGatewayToolFacts(raw.ToolFacts)
	if err != nil {
		return GatewayReportResult{}, &GatewayReportError{HTTPStatus: 400, Code: "invalid_request", Message: err.Error()}
	}
	toolCharge, err := managedToolCharge(toolFacts)
	if err != nil {
		return GatewayReportResult{}, &GatewayReportError{HTTPStatus: 400, Code: "invalid_request", Message: err.Error()}
	}
	if raw.SchemaVersion < 3 && !gatewayUsageSucceeded(raw.Status) {
		toolCharge = ManagedToolCharge{AmountUSD: "0"}
	}
	if uc.keys == nil {
		return GatewayReportResult{}, apierr.New(apierr.InternalError, "apikey lookup unavailable")
	}
	key, err := uc.keys.LookupByID(ctx, raw.APIKeyID)
	if err != nil {
		return GatewayReportResult{}, err
	}
	if key == nil {
		return GatewayReportResult{}, apierr.New(apierr.ValidationFailed, "unknown apikey_id")
	}
	nowUTC := time.Now().UTC()
	reportTs := raw.Ts
	if reportTs.IsZero() {
		reportTs = nowUTC
	}
	reportTs = reportTs.UTC()
	raw.Ts = reportTs
	cutoff := UsageReportCutoff(nowUTC)
	if reportTs.Before(cutoff) {
		return GatewayReportResult{}, &GatewayReportError{
			HTTPStatus: 400,
			Code:       "usage_report_too_old",
			Message:    ErrUsageReportTooOld.Error(),
		}
	}
	if reportTs.After(nowUTC.Add(maxUsageReportClockSkew)) {
		return GatewayReportResult{}, &GatewayReportError{
			HTTPStatus: 400,
			Code:       "invalid_usage_timestamp",
			Message:    "usage timestamp is too far in the future",
		}
	}
	protocolFamily := strings.TrimSpace(raw.Family)
	tc := usageparser.Parse(usageparser.Family(strings.ToLower(protocolFamily)), raw.Usage)
	pricingIssue := tc.PricingIssue != "" && (raw.Status == "success" || len(raw.Usage) > 0 || (strings.EqualFold(protocolFamily, string(usageparser.FamilyTypeSafe)) && raw.SupplyReservationID != ""))
	pricingReason := tc.PricingIssue
	if integerIssue := usagePersistedIntegerIssue(tc, raw.LatencyMs, raw.FirstTokenLatencyMs); integerIssue != "" {
		pricingIssue = true
		if pricingReason == "" {
			pricingReason = integerIssue
		}
	}
	attributionFamily := protocolFamily
	untrustedSupplyID := gatewayUsageSucceeded(raw.Status) && raw.SupplyReservationID != "" && !trustedSupplyUpstreamRequestID(raw.UpstreamRequestID, raw.RequestID)
	if raw.Status == "success" || (raw.SchemaVersion >= 3 && toolCharge.SuccessfulCalls > 0) {
		if !opaqueBillingRequestID(raw.UpstreamRequestID) && !untrustedSupplyID {
			return GatewayReportResult{}, &GatewayReportError{
				HTTPStatus: 400,
				Code:       "invalid_request",
				Message:    "successful usage report requires a valid upstream_request_id string",
			}
		}
	}
	if pricingIssue || untrustedSupplyID {
		if raw.SupplyReservationID == "" {
			return GatewayReportResult{}, &GatewayReportError{HTTPStatus: 400, Code: "usage_pricing_unsupported", Message: pricingReason}
		}
		reviewReason := "usage_pricing_unsupported"
		if untrustedSupplyID {
			reviewReason = SupplyUpstreamRequestIDUntrusted
		}
		in := GatewayReportInput{
			RequestID: raw.RequestID, SupplyReservationID: raw.SupplyReservationID, APIKeyID: raw.APIKeyID,
			UnpriceableReason: reviewReason,
			LyraExecutionID:   raw.LyraExecutionID, LyraParentRequestID: raw.LyraParentRequestID,
			UserID: key.UserID, Model: effectiveModel, ResponseModel: raw.ResponseModel, Family: protocolFamily,
			Vendor: protocolFamily, UpstreamRequestID: raw.UpstreamRequestID, ReportSchemaVersion: raw.SchemaVersion,
			ResourceStatus: raw.Status, DeliveryStatus: "unknown", ProviderUsage: providerUsage, ToolFacts: toolFacts,
			ClientIP: clientIP, IsStream: raw.IsStream, RequestPath: requestPath, RouteTrace: routeTrace,
			IsFallback: routeTrace.usedFallback(), OK: gatewayUsageSucceeded(raw.Status),
			Ts: raw.Ts, ErrorCode: reviewReason,
		}
		in.DurationMs = int(raw.LatencyMs)
		if raw.FirstTokenLatencyMs != nil {
			in.FirstTokenMs = int(*raw.FirstTokenLatencyMs)
		}
		if err := persist(ctx, &in); err != nil {
			return GatewayReportResult{}, gatewayUsagePersistenceError(err)
		}
		return gatewayReportResultFromInput(&in), nil
	}
	retailPriceUnavailable := raw.Status == "success" && raw.SupplyReservationID == ""
	if raw.Status == "success" && raw.SupplyReservationID == "" {
		if uc.catalog == nil {
			return GatewayReportResult{}, apierr.New(apierr.InternalError, "model catalog unavailable")
		}
		catalogModel, catalogErr := uc.catalog.Get(ctx, effectiveModel)
		if catalogErr != nil {
			return GatewayReportResult{}, catalogErr
		}
		if catalogModel == nil {
			return GatewayReportResult{}, apierr.New(apierr.InternalError, "model catalog returned no model")
		}
		attributionFamily = strings.TrimSpace(catalogModel.Family)
		if attributionFamily == "" {
			return GatewayReportResult{}, apierr.New(apierr.InternalError, "model catalog family unavailable")
		}
	}
	in := GatewayReportInput{
		RequestID: raw.RequestID, UpstreamRequestID: raw.UpstreamRequestID,
		LyraExecutionID: raw.LyraExecutionID, LyraParentRequestID: raw.LyraParentRequestID,
		SupplyReservationID:    raw.SupplyReservationID,
		RetailPriceUnavailable: retailPriceUnavailable,
		ReportSchemaVersion:    raw.SchemaVersion,
		ClientIP:               clientIP, IsStream: raw.IsStream, RequestPath: requestPath, RouteTrace: routeTrace,
		APIKeyID: raw.APIKeyID, UserID: key.UserID, Model: effectiveModel, ResponseModel: raw.ResponseModel,
		Family: attributionFamily, Vendor: attributionFamily,
		DurationMs: int(raw.LatencyMs), InputTokens: tc.InputTokens, OutputTokens: tc.OutputTokens,
		CachedTokens: tc.CachedTokens, ReasoningTokens: tc.ReasoningTokens,
		CacheWrite5mTokens: tc.CacheWrite5mTokens, CacheWrite1hTokens: tc.CacheWrite1hTokens,
		CacheWriteTokens:    tc.CacheWriteTokens,
		CacheWrite30mTokens: tc.CacheWrite30mTokens,
		CacheWrite12hTokens: tc.CacheWrite12hTokens,
		ProviderUsage:       providerUsage,
		ToolFacts:           toolFacts,
		ToolSuccessfulCalls: toolCharge.SuccessfulCalls,
		ToolOriginalCostUSD: toolCharge.AmountUSD,
		ToolCostUSD:         toolCharge.AmountUSD,
		ToolBilling:         toolCharge.Billing,
		IsFallback:          routeTrace.usedFallback(),
		OK:                  gatewayUsageSucceeded(raw.Status), ErrorCode: gatewayNonSuccessCode(raw.Status), Ts: raw.Ts,
	}
	if raw.SchemaVersion >= 3 && toolCharge.SuccessfulCalls > 0 {
		pricingSnapshot, snapshotErr := currentManagedToolPricingSnapshot()
		if snapshotErr != nil {
			return GatewayReportResult{}, apierr.New(apierr.InternalError, "snapshot managed tool pricing").WithCause(snapshotErr)
		}
		in.ToolPricingSnapshot = pricingSnapshot
		settledTool, settleErr := managedToolChargeFromSnapshot(toolCharge.SuccessfulCalls, pricingSnapshot)
		if settleErr != nil {
			return GatewayReportResult{}, apierr.New(apierr.InternalError, "settle managed tool usage").WithCause(settleErr)
		}
		in.ToolBillingStatus = "settled"
		in.ToolOriginalCostUSD = settledTool.AmountUSD
		in.ToolCostUSD = settledTool.AmountUSD
		in.ToolBilling = settledTool.Billing
		in.OriginalCostUSD = settledTool.AmountUSD
		in.CostUSD = settledTool.AmountUSD
		in.CostUsdCents = settledTool.SuccessfulCalls
		originalCents := settledTool.SuccessfulCalls
		in.OriginalCostUsdCents = &originalCents
		in.Billing = settledTool.Billing
	} else if toolCharge.SuccessfulCalls > 0 {
		in.ToolBillingStatus = "settled"
		in.OriginalCostUSD = toolCharge.AmountUSD
		in.CostUSD = toolCharge.AmountUSD
		in.CostUsdCents = toolCharge.SuccessfulCalls
		originalCents := toolCharge.SuccessfulCalls
		in.OriginalCostUsdCents = &originalCents
		in.Billing = toolCharge.Billing
	} else {
		in.ToolBillingStatus = "not_applicable"
	}
	if raw.SchemaVersion >= 2 {
		in.ResourceStatus = raw.Status
		in.DeliveryStatus = raw.DeliveryStatus
	}
	if raw.FirstTokenLatencyMs != nil {
		in.FirstTokenMs = int(*raw.FirstTokenLatencyMs)
	}
	if err := persist(ctx, &in); err != nil {
		return GatewayReportResult{}, gatewayUsagePersistenceError(err)
	}
	return gatewayReportResultFromInput(&in), nil
}

func usagePersistedIntegerIssue(tc usageparser.TokenCounts, durationMs int64, firstTokenMs *int64) string {
	const maxPostgresInteger = int64(1<<31 - 1)
	withinRange := func(value int64) bool { return value >= 0 && value <= maxPostgresInteger }
	if !withinRange(durationMs) || (firstTokenMs != nil && !withinRange(*firstTokenMs)) {
		return "usage latency exceeds PostgreSQL integer range"
	}
	for _, value := range []int{tc.InputTokens, tc.OutputTokens, tc.CachedTokens, tc.ReasoningTokens,
		tc.CacheWriteTokens, tc.CacheWrite5mTokens, tc.CacheWrite1hTokens, tc.CacheWrite30mTokens, tc.CacheWrite12hTokens} {
		if !withinRange(int64(value)) {
			return "usage tokens exceed PostgreSQL integer range"
		}
	}
	return ""
}

func gatewayReportResultFromInput(in *GatewayReportInput) GatewayReportResult {
	amountSettled := !in.OK || usageReportAmountIsExplicit(in)
	if in.SupplyReservationID != "" && in.DeliveryStatus == "unknown" {
		amountSettled = false
	}
	return GatewayReportResult{
		OriginalCostUSDCents: in.CostUsdCents,
		CostUSDCents:         in.CostUsdCents,
		OriginalCostUSD:      in.OriginalCostUSD,
		CostUSD:              in.CostUSD,
		Settled:              amountSettled,
	}
}

func usageReportAmountIsExplicit(in *GatewayReportInput) bool {
	return in.SupplyReservationID != "" || (in.ToolBillingStatus == "settled" && in.ToolSuccessfulCalls > 0)
}

func gatewayUsagePersistenceError(err error) error {
	if errors.Is(err, ErrUsageReportTooOld) {
		return &GatewayReportError{
			HTTPStatus: 400,
			Code:       "usage_report_too_old",
			Message:    ErrUsageReportTooOld.Error(),
		}
	}
	return err
}

func canonicalGatewayProviderUsage(raw json.RawMessage, usage map[string]any) (json.RawMessage, error) {
	if len(raw) > 0 {
		if len(raw) > maxProviderUsageBytes {
			return nil, fmt.Errorf("provider usage exceeds %d bytes", maxProviderUsageBytes)
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(raw, &object); err != nil {
			return nil, errors.New("provider usage must be a JSON object")
		}
		if object == nil {
			return nil, nil
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, raw); err != nil {
			return nil, fmt.Errorf("provider usage must be valid JSON: %w", err)
		}
		return json.RawMessage(bytes.Clone(compact.Bytes())), nil
	}
	if len(usage) == 0 {
		return nil, nil
	}
	payload, err := json.Marshal(usage)
	if err != nil {
		return nil, fmt.Errorf("provider usage must be valid JSON: %w", err)
	}
	if len(payload) > maxProviderUsageBytes {
		return nil, fmt.Errorf("provider usage exceeds %d bytes", maxProviderUsageBytes)
	}
	return json.RawMessage(payload), nil
}

func canonicalGatewayToolFacts(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	if len(trimmed) > maxToolFactsBytes {
		return nil, fmt.Errorf("tool_facts exceeds %d bytes", maxToolFactsBytes)
	}
	var facts gatewayToolFacts
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&facts); err != nil {
		return nil, errors.New("tool_facts must be a valid v1 or v2 object")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("tool_facts must contain one JSON object")
	}
	if (facts.Version != 1 && facts.Version != 2) || len(facts.Entries) == 0 || len(facts.Entries) > maxToolFactEntries {
		return nil, errors.New("tool_facts must use version 1 or 2 with between 1 and 8 entries")
	}
	seenTools := make(map[string]struct{}, len(facts.Entries))
	totalModelCalls := 0
	for i := range facts.Entries {
		entry := &facts.Entries[i]
		if entry.ToolType != "web_search" {
			return nil, errors.New("tool_facts contains an unsupported tool_type")
		}
		if _, duplicate := seenTools[entry.ToolType]; duplicate {
			return nil, errors.New("tool_facts contains duplicate tool_type entries")
		}
		seenTools[entry.ToolType] = struct{}{}
		if entry.ModelCallCount < 1 || entry.ModelCallCount > maxToolCallsPerRequest {
			return nil, errors.New("tool_facts model_call_count is out of range")
		}
		totalModelCalls += entry.ModelCallCount
		seenProviders := make(map[string]struct{}, len(entry.ProviderAttempts))
		totalAttempts := 0
		totalSucceeded := 0
		for j := range entry.ProviderAttempts {
			attempts := &entry.ProviderAttempts[j]
			switch attempts.Provider {
			case WebSearchProviderFirecrawl, WebSearchProviderExa, WebSearchProviderPerplexity, WebSearchProviderAliyunWebSearch:
			default:
				return nil, errors.New("tool_facts contains an unsupported provider")
			}
			if _, duplicate := seenProviders[attempts.Provider]; duplicate {
				return nil, errors.New("tool_facts contains duplicate provider attempts")
			}
			seenProviders[attempts.Provider] = struct{}{}
			if attempts.AttemptedCount < 1 || attempts.SucceededCount < 0 || attempts.SucceededCount > attempts.AttemptedCount {
				return nil, errors.New("tool_facts provider counts are inconsistent")
			}
			if len(attempts.ProviderUsage) > attempts.SucceededCount {
				return nil, errors.New("tool_facts provider_usage exceeds succeeded_count")
			}
			totalAttempts += attempts.AttemptedCount
			totalSucceeded += attempts.SucceededCount
			for k := range attempts.ProviderUsage {
				if err := validateToolFactJSON(&attempts.ProviderUsage[k]); err != nil || len(attempts.ProviderUsage[k]) == 0 {
					return nil, errors.New("tool_facts provider_usage must contain only audit-safe JSON objects")
				}
			}
		}
		if totalAttempts > entry.ModelCallCount {
			return nil, errors.New("tool_facts provider attempts exceed model_call_count")
		}
		if facts.Version == 1 {
			if len(entry.Executions) != 0 {
				return nil, errors.New("tool_facts v1 must not contain executions")
			}
			continue
		}
		if len(entry.Executions) == 0 || len(entry.Executions) > entry.ModelCallCount {
			return nil, errors.New("tool_facts v2 executions must cover processed model calls")
		}
		executedAttempts := 0
		executedSucceeded := 0
		for j := range entry.Executions {
			execution := &entry.Executions[j]
			if execution.Sequence != j+1 {
				return nil, errors.New("tool_facts executions must use contiguous sequence numbers")
			}
			startedAt, err := time.Parse(time.RFC3339Nano, execution.StartedAt)
			if err != nil || startedAt.Location() != time.UTC || !strings.HasSuffix(execution.StartedAt, "Z") {
				return nil, errors.New("tool_facts execution started_at must be canonical UTC")
			}
			if execution.DurationMs < 0 || execution.DurationMs > maxToolExecutionDuration.Milliseconds() {
				return nil, errors.New("tool_facts execution duration_ms is out of range")
			}
			switch execution.Status {
			case "succeeded":
				executedAttempts++
				executedSucceeded++
				if execution.ResultCount == nil || *execution.ResultCount < 0 || *execution.ResultCount > maxToolExecutionResults || execution.ErrorCode != "" {
					return nil, errors.New("tool_facts succeeded execution is inconsistent")
				}
			case "failed":
				executedAttempts++
				if execution.ResultCount != nil || !validToolExecutionErrorCode(execution.ErrorCode) {
					return nil, errors.New("tool_facts failed execution is inconsistent")
				}
			case "skipped":
				if execution.ResultCount != nil || !validToolExecutionErrorCode(execution.ErrorCode) {
					return nil, errors.New("tool_facts skipped execution is inconsistent")
				}
			default:
				return nil, errors.New("tool_facts execution status is unsupported")
			}
		}
		if totalAttempts > executedAttempts || totalSucceeded != executedSucceeded {
			return nil, errors.New("tool_facts executions do not match provider aggregates")
		}
	}
	if totalModelCalls > maxToolCallsPerRequest {
		return nil, errors.New("tool_facts total model calls exceed the request limit")
	}
	payload, err := json.Marshal(facts)
	if err != nil || len(payload) > maxToolFactsBytes {
		return nil, errors.New("tool_facts cannot be represented safely")
	}
	return json.RawMessage(payload), nil
}

func validateToolFactJSON(raw *json.RawMessage) error {
	if raw == nil || len(*raw) == 0 {
		return nil
	}
	trimmed := bytes.TrimSpace(*raw)
	if bytes.Equal(trimmed, []byte("null")) {
		*raw = nil
		return nil
	}
	if len(trimmed) > 64<<10 || !json.Valid(trimmed) {
		return errors.New("provider usage must be valid JSON of at most 64 KiB")
	}
	var usage map[string]any
	if err := json.Unmarshal(trimmed, &usage); err != nil || usage == nil {
		return errors.New("provider usage must be a JSON object")
	}
	if containsUnsafeToolFact(usage, 0) {
		return errors.New("provider usage contains content or credential material")
	}
	*raw = append((*raw)[:0], trimmed...)
	return nil
}

func containsUnsafeToolFact(value any, depth int) bool {
	if depth > 16 {
		return true
	}
	switch typed := value.(type) {
	case map[string]any:
		for key, nested := range typed {
			normalized := strings.Map(func(r rune) rune {
				if unicode.IsLetter(r) || unicode.IsDigit(r) {
					return unicode.ToLower(r)
				}
				return -1
			}, key)
			switch normalized {
			case "prompt", "query", "queries", "response", "request", "messages", "content", "authorization", "auth", "bearer", "token",
				"apikey", "xapikey", "accesstoken", "refreshtoken", "oauthtoken", "idtoken", "privatekey", "clientsecret",
				"credential", "credentials", "secret", "password", "cookie", "setcookie":
				return true
			}
			if containsUnsafeToolFact(nested, depth+1) {
				return true
			}
		}
	case []any:
		for _, nested := range typed {
			if containsUnsafeToolFact(nested, depth+1) {
				return true
			}
		}
	case string:
		return true
	}
	return false
}

func validToolExecutionErrorCode(code string) bool {
	switch code {
	case "unavailable", "invalid_request", "provider_error":
		return true
	default:
		return false
	}
}

func canonicalGatewayClientIP(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	addr, err := netip.ParseAddr(raw)
	if err != nil || addr.Zone() != "" {
		return "", fmt.Errorf("client_ip must be a canonical IPv4 or IPv6 address")
	}
	return addr.Unmap().String(), nil
}

func canonicalGatewayRequestPath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") || strings.ContainsAny(raw, "?#") ||
		!utf8.ValidString(raw) || utf8.RuneCountInString(raw) > maxRequestPathRunes {
		return "", fmt.Errorf("request_path must be an absolute path without query or fragment and at most 256 characters")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("request_path contains control characters")
		}
	}
	return raw, nil
}

var routingTraceKindOutcomes = map[string]map[string]struct{}{
	"policy_match":         {"matched": {}},
	"candidate_evaluation": {"eligible": {}, "ineligible": {}},
	"model_selection":      {"selected": {}},
	"request_rewrite":      {"applied": {}},
	"upstream_attempt":     {"succeeded": {}, "failed": {}},
}

var routingTraceReasonCodes = map[string]struct{}{
	"protocol_compatible":         {},
	"protocol_mismatch":           {},
	"requested_model_allowed":     {},
	"candidate_model_not_allowed": {},
	"fallback_mode_auto":          {},
	"fallback_mode_explicit":      {},
	"request_model_rewritten":     {},
	"upstream_response_success":   {},
	"upstream_response_error":     {},
	"upstream_idle_timeout":       {},
	"client_cancelled":            {},
	"upstream_stream_interrupted": {},
	"upstream_stream_error":       {},
	"upstream_transport_error":    {},
}

var gatewayUsageStatuses = map[string]struct{}{
	"success":             {},
	"http_5xx":            {}, // accepted for reports from pre-stream-lifecycle Gateway versions
	"cache_hit":           {},
	"transport_error":     {},
	"idle_timeout":        {},
	"cancelled_by_client": {},
	"stream_interrupted":  {},
	"upstream_error":      {},
}

func canonicalGatewayUsageStatus(raw string) (string, error) {
	if _, ok := gatewayUsageStatuses[raw]; !ok {
		const prefix = "http_"
		if !strings.HasPrefix(raw, prefix) {
			return "", fmt.Errorf("status is invalid")
		}
		code, err := strconv.Atoi(strings.TrimPrefix(raw, prefix))
		if err != nil || code < 300 || code > 499 || raw != prefix+strconv.Itoa(code) {
			return "", fmt.Errorf("status is invalid")
		}
	}
	return raw, nil
}

func canonicalGatewayRouteTrace(raw json.RawMessage) (*RoutingTrace, error) {
	if len(raw) > maxRoutingTraceBytes {
		return nil, fmt.Errorf("route_trace exceeds %d bytes", maxRoutingTraceBytes)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var trace RoutingTrace
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&trace); err != nil {
		return nil, fmt.Errorf("route_trace is invalid: %w", err)
	}
	if err := ensureJSONEOF(decoder); err != nil {
		return nil, fmt.Errorf("route_trace is invalid: %w", err)
	}
	if trace.Version != 1 {
		return nil, fmt.Errorf("route_trace.version must be 1")
	}
	policyID, err := strconv.ParseInt(trace.PolicyID, 10, 64)
	if err != nil || policyID <= 0 || strconv.FormatInt(policyID, 10) != trace.PolicyID {
		return nil, fmt.Errorf("route_trace.policy_id must be a canonical positive decimal id")
	}
	trace.PolicyID = idcodec.Encode(idcodec.PrefixRoutingRule, policyID)
	if trace.PolicyVersion <= 0 {
		return nil, fmt.Errorf("route_trace.policy_version must be positive")
	}
	if trace.FallbackMode != FallbackModeAuto && trace.FallbackMode != FallbackModeExplicit {
		return nil, fmt.Errorf("route_trace.fallback_mode is invalid")
	}
	if err := validateRoutingTraceText("policy_name", trace.PolicyName, 128, true); err != nil {
		return nil, err
	}
	if err := validateRoutingTraceText("requested_model", trace.RequestedModel, 128, true); err != nil {
		return nil, err
	}
	if err := validateRoutingTraceText("final_model", trace.FinalModel, 128, true); err != nil {
		return nil, err
	}
	if trace.ModelRewritten != (trace.RequestedModel != trace.FinalModel) {
		return nil, fmt.Errorf("route_trace.model_rewritten does not match requested_model/final_model")
	}
	if len(trace.Steps) == 0 || len(trace.Steps) > maxRoutingTraceSteps {
		return nil, fmt.Errorf("route_trace.steps must contain 1 to %d entries", maxRoutingTraceSteps)
	}
	hasRewrite := false
	for i := range trace.Steps {
		step := &trace.Steps[i]
		if step.Sequence != i+1 {
			return nil, fmt.Errorf("route_trace.steps sequence must start at 1 and be contiguous")
		}
		outcomes, ok := routingTraceKindOutcomes[step.Kind]
		if !ok {
			return nil, fmt.Errorf("route_trace.steps[%d].kind is invalid", i)
		}
		if _, ok := outcomes[step.Outcome]; !ok {
			return nil, fmt.Errorf("route_trace.steps[%d].outcome is invalid for kind", i)
		}
		if err := validateRoutingTraceText(fmt.Sprintf("steps[%d].model", i), step.Model, 128, false); err != nil {
			return nil, err
		}
		if step.ReasonCode != "" {
			if _, ok := routingTraceReasonCodes[step.ReasonCode]; !ok {
				return nil, fmt.Errorf("route_trace.steps[%d].reason_code is invalid", i)
			}
		}
		if step.Kind == "request_rewrite" {
			hasRewrite = true
		}
	}
	if trace.Steps[0].Kind != "policy_match" || trace.Steps[0].Outcome != "matched" {
		return nil, fmt.Errorf("route_trace.steps must start with a matched policy")
	}
	if hasRewrite != trace.ModelRewritten {
		return nil, fmt.Errorf("route_trace request_rewrite step does not match model_rewritten")
	}
	return &trace, nil
}

func ensureJSONEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("multiple JSON values")
		}
		return err
	}
	return nil
}

func validateRoutingTraceText(field, value string, maxRunes int, required bool) error {
	if required && value == "" {
		return fmt.Errorf("route_trace.%s is required", field)
	}
	if value == "" {
		return nil
	}
	if strings.TrimSpace(value) != value || !utf8.ValidString(value) || utf8.RuneCountInString(value) > maxRunes {
		return fmt.Errorf("route_trace.%s is invalid or exceeds %d characters", field, maxRunes)
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("route_trace.%s contains control characters", field)
		}
	}
	lower := strings.ToLower(value)
	if strings.Contains(lower, "://") || strings.HasPrefix(lower, "www.") ||
		strings.Contains(lower, "bearer ") || strings.Contains(lower, "sk-") || strings.Contains(lower, "sk_") ||
		strings.Contains(lower, "api_key=") || strings.Contains(lower, "apikey=") ||
		strings.Contains(lower, "token=") || strings.Contains(lower, "password=") || strings.Contains(lower, "secret=") {
		return fmt.Errorf("route_trace.%s contains URL or credential-like content", field)
	}
	return nil
}

func gatewayNonSuccessCode(status string) string {
	if status == "" || status == "success" {
		return ""
	}
	return status
}

func gatewayUsageSucceeded(status string) bool {
	return status == "success" || status == "cache_hit"
}

func (trace *RoutingTrace) usedFallback() bool {
	if trace == nil {
		return false
	}
	failedModel := ""
	for _, step := range trace.Steps {
		if step.Kind == "upstream_attempt" && step.Outcome == "failed" {
			failedModel = step.Model
			continue
		}
		if failedModel != "" &&
			step.Kind == "model_selection" &&
			step.Outcome == "selected" &&
			step.Model == trace.FinalModel &&
			step.Model != failedModel {
			return true
		}
	}
	return false
}

// ReportUsage validates and atomically persists one usage report. It is
// idempotent on the API key and request pair.
func (uc *GatewayUsecase) ReportUsage(ctx context.Context, in GatewayReportInput) error {
	return uc.persistUsage(ctx, &in)
}

func (uc *GatewayUsecase) persistUsage(ctx context.Context, in *GatewayReportInput) error {
	if err := ValidateUsageReport(in); err != nil {
		return err
	}
	return uc.repo.ReportUsage(ctx, in)
}

func ValidateUsageReport(in *GatewayReportInput) error {
	if in == nil {
		return apierr.New(apierr.ValidationFailed, "usage report is required")
	}
	if in.RequestID == "" {
		return apierr.New(apierr.ValidationFailed, "request_id is required")
	}
	if err := validateUsageFact(in); err != nil {
		return apierr.New(apierr.ValidationFailed, err.Error())
	}
	if in.Ts.IsZero() {
		in.Ts = time.Now()
	}
	if in.UpstreamRequestID != "" && !opaqueBillingRequestID(in.UpstreamRequestID) && !untrustedSupplyRequestIDReview(in) {
		return apierr.New(apierr.ValidationFailed, "upstream_request_id must be a valid opaque string of at most 512 characters")
	}
	return nil
}

// validateUsageFact validates the immutable usage fact and derives the
// independent managed-tool charge intent before persistence.
func validateUsageFact(in *GatewayReportInput) error {
	if in == nil {
		return fmt.Errorf("usage settlement payload is required")
	}
	if _, err := uuid.Parse(in.RequestID); err != nil {
		return fmt.Errorf("request_id must be a UUID")
	}
	if in.UnpriceableReason == SupplyUpstreamRequestIDUntrusted && !untrustedSupplyRequestIDReview(in) {
		return fmt.Errorf("untrusted upstream request ID requires a successful reserved usage review")
	}
	if in.SupplyReservationID != "" && gatewayUsageSucceeded(in.ResourceStatus) && !trustedSupplyUpstreamRequestID(in.UpstreamRequestID, in.RequestID) && !untrustedSupplyRequestIDReview(in) {
		return fmt.Errorf("reserved success requires an independent upstream request ID or review")
	}
	if in.LyraExecutionID != "" || in.LyraParentRequestID != "" {
		if len(in.LyraExecutionID) > 128 || strings.TrimSpace(in.LyraExecutionID) != in.LyraExecutionID || in.LyraExecutionID == "" {
			return fmt.Errorf("lyra_execution_id is invalid")
		}
		if _, err := uuid.Parse(in.LyraParentRequestID); err != nil {
			return fmt.Errorf("lyra_parent_request_id must be a UUID")
		}
	}
	if in.ReportSchemaVersion >= 2 {
		if in.ReportSchemaVersion != 2 && in.ReportSchemaVersion != 3 {
			return fmt.Errorf("unsupported usage report schema version %d", in.ReportSchemaVersion)
		}
		if in.ResourceStatus == "" || in.ResourceStatus == "cancelled_by_client" {
			return fmt.Errorf("v2 resource_status is invalid")
		}
		switch in.DeliveryStatus {
		case "completed", "cancelled_by_client", "interrupted", "unknown":
		default:
			return fmt.Errorf("v2 delivery_status is invalid")
		}
		if in.OK != gatewayUsageSucceeded(in.ResourceStatus) {
			return fmt.Errorf("v2 billing eligibility must follow resource_status")
		}
	}
	if err := applyManagedToolBilling(in); err != nil {
		return err
	}
	if in.ReportSchemaVersion >= 3 && (in.OK || in.ToolBillingStatus == "waiting_bill") && !opaqueBillingRequestID(in.UpstreamRequestID) && !untrustedSupplyRequestIDReview(in) {
		return fmt.Errorf("billable usage requires a valid upstream_request_id")
	}
	return nil
}

func trustedSupplyUpstreamRequestID(value, requestID string) bool {
	if strings.EqualFold(value, requestID) || !opaqueBillingRequestID(value) || !utf8.ValidString(value) || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range value {
		if unicode.IsControl(character) {
			return false
		}
	}
	return true
}

// The exception applies only to a validated review intent. Ordinary successful
// usage still requires the provider ID, and no synthetic ID is introduced.
func untrustedSupplyRequestIDReview(in *GatewayReportInput) bool {
	return in.UnpriceableReason == SupplyUpstreamRequestIDUntrusted &&
		in.APIKeyID > 0 && uuid.Validate(in.SupplyReservationID) == nil &&
		gatewayUsageSucceeded(in.ResourceStatus) && in.OK && in.DeliveryStatus == "unknown" &&
		!trustedSupplyUpstreamRequestID(in.UpstreamRequestID, in.RequestID)
}
