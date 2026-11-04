package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	mw "github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// GatewayService exposes the internal usage/report handler (Discussion #36
// §4.1 v1 body). Served on the internal server behind the gateway-token filter.
type GatewayService struct {
	uc *biz.GatewayUsecase
}

// NewGatewayService constructs the gateway service.
func NewGatewayService(uc *biz.GatewayUsecase) *GatewayService {
	return &GatewayService{uc: uc}
}

// v1 wire body per Discussion #36 §4.1. Gateway forwards each provider's
// native usage object verbatim under token_detail.usage; the platform stores
// it as request metadata while APIGO finalizes the authoritative bill.
type reportV1 struct {
	SchemaVersion       int             `json:"schema_version,omitempty"`
	LyraExecutionID     string          `json:"lyra_execution_id,omitempty"`
	LyraParentRequestID string          `json:"lyra_parent_request_id,omitempty"`
	APIKeyID            int64           `json:"apikey_id"`
	RequestID           string          `json:"request_id"`
	SupplyReservationID string          `json:"supply_reservation_id,omitempty"`
	UpstreamRequestID   string          `json:"upstream_request_id"`
	ClientIP            string          `json:"client_ip"`
	IsStream            *bool           `json:"is_stream"`
	RequestPath         string          `json:"request_path"`
	RouteTrace          json.RawMessage `json:"route_trace"`
	ToolFacts           json.RawMessage `json:"tool_facts"`
	Model               string          `json:"model"`
	ResponseModel       string          `json:"response_model"`
	LatencyMs           int64           `json:"latency_ms"`
	FirstTokenLatencyMs *int64          `json:"first_token_latency_ms"`
	Status              string          `json:"status"` // success | http_3xx/4xx code | cache_hit | transport_error | idle_timeout | cancelled_by_client | stream_interrupted | upstream_error
	DeliveryStatus      string          `json:"delivery_status,omitempty"`
	TokenDetail         tokenDetailV1   `json:"token_detail"`
	Ts                  string          `json:"ts"` // optional RFC3339 instant; missing falls back to Platform receive time
}

type tokenDetailV1 struct {
	Family string          `json:"family"`
	Usage  json.RawMessage `json:"usage"`
}

const maxUsageBatchReports = 64

const usageBatchProbeHeader = "X-Usage-Batch-Probe"

type batchReportV1 struct {
	Reports []reportV1 `json:"reports"`
}

type batchReportResultV1 struct {
	Index     int    `json:"index"`
	RequestID string `json:"request_id"`
	Recorded  bool   `json:"recorded"`
	Retryable bool   `json:"retryable"`
	Code      string `json:"code,omitempty"`
}

// ReportUsage handles POST /inner/api/v1/gateway/usage/report.
func (s *GatewayService) ReportUsage(ctx transporthttp.Context) error {
	if !mw.GatewayMeteringAuthenticatedFromContext(ctx) {
		return gatewayErrResponse(ctx, 401, "unauthenticated", "unauthenticated")
	}
	var req reportV1
	if err := ctx.Bind(&req); err != nil {
		return gatewayErrResponse(ctx, 400, "invalid request body", "invalid_request")
	}
	result, err := s.processUsageReport(ctx, req)
	if err != nil {
		return gatewayUsageError(ctx, err)
	}
	return ctx.Result(200, map[string]any{
		"recorded":   true,
		"request_id": req.RequestID,
		"settled":    result.Settled,
	})
}

// BatchReportUsage handles a bounded set of the same v1 usage facts accepted
// by ReportUsage. HTTP 200 means the envelope was processed; callers must use
// each result's recorded/retryable fields to decide which reports need retry.
func (s *GatewayService) BatchReportUsage(ctx transporthttp.Context) error {
	if !mw.GatewayMeteringAuthenticatedFromContext(ctx) {
		return gatewayErrResponse(ctx, 401, "unauthenticated", "unauthenticated")
	}
	if ctx.Request().Header.Get(usageBatchProbeHeader) == "1" {
		return ctx.Blob(http.StatusNoContent, "", nil)
	}
	var req batchReportV1
	if err := ctx.Bind(&req); err != nil {
		return gatewayErrResponse(ctx, 400, "invalid request body", "invalid_request")
	}
	if len(req.Reports) == 0 || len(req.Reports) > maxUsageBatchReports {
		return gatewayErrResponse(ctx, 400, "reports must contain between 1 and 64 items", "invalid_request")
	}
	results := make([]batchReportResultV1, len(req.Reports))
	raws := make([]biz.GatewayRawReport, 0, len(req.Reports))
	positions := make([]int, 0, len(req.Reports))
	for i := range req.Reports {
		report := req.Reports[i]
		result := batchReportResultV1{Index: i, RequestID: report.RequestID}
		raw, err := gatewayRawReport(report)
		if err != nil {
			result.Retryable, result.Code = classifyBatchReportError(err)
		} else {
			raws = append(raws, raw)
			positions = append(positions, i)
		}
		results[i] = result
	}
	for i, outcome := range s.uc.ProcessUsageBatch(ctx, raws) {
		result := &results[positions[i]]
		if outcome.Err != nil {
			result.Retryable, result.Code = classifyBatchReportError(outcome.Err)
		} else {
			result.Recorded = true
		}
	}
	return ctx.Result(200, map[string]any{"results": results})
}

func (s *GatewayService) processUsageReport(ctx context.Context, req reportV1) (biz.GatewayReportResult, error) {
	raw, err := gatewayRawReport(req)
	if err != nil {
		return biz.GatewayReportResult{}, err
	}
	return s.uc.ProcessUsage(ctx, raw)
}

func gatewayRawReport(req reportV1) (biz.GatewayRawReport, error) {
	if req.RequestID == "" || req.APIKeyID == 0 || strings.TrimSpace(req.Status) == "" {
		return biz.GatewayRawReport{}, &biz.GatewayReportError{
			HTTPStatus: 400, Code: "invalid_request", Message: "request_id + apikey_id + status are required",
		}
	}
	schemaVersion, deliveryStatus, err := gatewayReportStatusContract(req.SchemaVersion, req.Status, req.DeliveryStatus)
	if err != nil {
		return biz.GatewayRawReport{}, err
	}
	var providerUsage map[string]any
	if len(req.TokenDetail.Usage) > 0 && string(req.TokenDetail.Usage) != "null" {
		decodedUsage, err := decodeGatewayProviderUsage(req.TokenDetail.Usage)
		if err != nil {
			return biz.GatewayRawReport{}, &biz.GatewayReportError{
				HTTPStatus: 400, Code: "invalid_request", Message: "token_detail.usage must be a JSON object",
			}
		}
		providerUsage = decodedUsage
	}

	ts, err := gatewayUsageTimestamp(req.Ts)
	if err != nil {
		return biz.GatewayRawReport{}, err
	}
	return biz.GatewayRawReport{
		APIKeyID: req.APIKeyID, RequestID: req.RequestID,
		LyraExecutionID: req.LyraExecutionID, LyraParentRequestID: req.LyraParentRequestID,
		SupplyReservationID: req.SupplyReservationID,
		UpstreamRequestID:   req.UpstreamRequestID, Model: req.Model,
		ClientIP: req.ClientIP, IsStream: req.IsStream, RequestPath: req.RequestPath,
		RouteTrace:    req.RouteTrace,
		ToolFacts:     req.ToolFacts,
		ResponseModel: req.ResponseModel, Family: req.TokenDetail.Family,
		Usage: providerUsage, ProviderUsage: req.TokenDetail.Usage, LatencyMs: req.LatencyMs,
		FirstTokenLatencyMs: req.FirstTokenLatencyMs, Status: req.Status,
		SchemaVersion: schemaVersion, DeliveryStatus: deliveryStatus, Ts: ts,
	}, nil
}

func gatewayReportStatusContract(schemaVersion int, resourceStatus, deliveryStatus string) (int, string, error) {
	resourceStatus = strings.TrimSpace(resourceStatus)
	deliveryStatus = strings.TrimSpace(deliveryStatus)
	if schemaVersion == 0 || schemaVersion == 1 {
		if deliveryStatus != "" {
			return 0, "", &biz.GatewayReportError{
				HTTPStatus: 400, Code: "invalid_request",
				Message: "delivery_status requires schema_version=2 or schema_version=3",
			}
		}
		return 1, "", nil
	}
	if schemaVersion != 2 && schemaVersion != 3 {
		return 0, "", &biz.GatewayReportError{
			HTTPStatus: 400, Code: "invalid_request",
			Message: "unsupported usage report schema_version",
		}
	}
	if resourceStatus == "cancelled_by_client" {
		return 0, "", &biz.GatewayReportError{
			HTTPStatus: 400, Code: "invalid_request",
			Message: "v2/v3 resource status cannot be cancelled_by_client",
		}
	}
	switch deliveryStatus {
	case "completed", "cancelled_by_client", "interrupted", "unknown":
		return schemaVersion, deliveryStatus, nil
	default:
		return 0, "", &biz.GatewayReportError{
			HTTPStatus: 400, Code: "invalid_request",
			Message: "delivery_status must be completed, cancelled_by_client, interrupted, or unknown",
		}
	}
}

func gatewayUsageTimestamp(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, &biz.GatewayReportError{
			HTTPStatus: 400,
			Code:       "invalid_usage_timestamp",
			Message:    "usage report ts must be an RFC3339 timestamp",
		}
	}
	return parsed.UTC(), nil
}

func gatewayUsageError(ctx transporthttp.Context, err error) error {
	if err != nil {
		var reportErr *biz.GatewayReportError
		if errors.As(err, &reportErr) {
			return gatewayErrResponse(ctx, reportErr.HTTPStatus, reportErr.Message, reportErr.Code)
		}
		return gatewayFail(ctx, err)
	}
	return nil
}

func classifyBatchReportError(err error) (bool, string) {
	var reportErr *biz.GatewayReportError
	if errors.As(err, &reportErr) {
		return reportErr.HTTPStatus >= http.StatusInternalServerError, reportErr.Code
	}
	appErr := apierr.From(err)
	return appErr.HTTPStatus >= http.StatusInternalServerError, appErr.Code.String()
}

func decodeGatewayProviderUsage(raw json.RawMessage) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var usage map[string]any
	if err := decoder.Decode(&usage); err != nil {
		return nil, err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return nil, errors.New("token_detail.usage contains multiple JSON values")
		}
		return nil, err
	}
	return usage, nil
}

// gatewayFail maps an AppError to the OpenAI-shaped gateway error envelope.
func gatewayFail(ctx transporthttp.Context, err error) error {
	appErr := apierr.From(err)
	return gatewayErrResponse(ctx, appErr.HTTPStatus, appErr.Message, "error")
}
