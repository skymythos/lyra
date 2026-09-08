package service

import (
	"net/http"
	"strings"

	kratoshttp "github.com/go-kratos/kratos/v2/transport/http"
	"github.com/google/wire"
)

// ProviderSet is the service-layer dependency injection set.
// Domain services are registered here as they are implemented.
// See docs/context-kg for the architecture reference (API Spec v2).
var ProviderSet = wire.NewSet(
	NewAuthService,
	NewEnterpriseService,
	NewWorkspaceService,
	NewAPIKeyService,
	NewCatalogService,
	NewDiscountService,
	NewProviderUpstreamService,
	NewAPIKeyHydrateService,
	NewSystemConfigService,
	NewLegalDocumentService,
	NewLegalNotificationService,
	NewBillingService,
	NewBillingExportService,
	NewTopupStatementService,
	NewGatewayService,
	ProvidePaymentService,
	NewUsageService,
	NewLLMHealthService,
	NewLogsService,
	NewChatService,
	NewModelToolBindingService,
	NewPrivacyService,
	NewRoutingService,
	NewNotificationService,
	NewAnnouncementService,
	NewNewsService,
	NewAuditService,
	NewIdempotencyGate,
)

// success writes the standard success envelope: { code: 0, message: "success", data }.
func success(ctx kratoshttp.Context, data interface{}) error {
	return ctx.Result(http.StatusOK, map[string]interface{}{
		"code":    0,
		"message": "success",
		"data":    data,
	})
}

// successMsg writes a success envelope with a custom message and no data payload.
// errResponse writes an error envelope. Per API Spec v2, HTTP status stays 200
// for business errors; only auth / rate-limit / unavailable use 401/429/5xx.
// errResponseWithCode writes an error envelope carrying a stable error_code enum.
// gatewayErrResponse returns an OpenAI-compatible error response for gateway endpoints.
func gatewayErrResponse(ctx kratoshttp.Context, status int, message, errCode string) error {
	return gatewayErrResponseWithRequestID(ctx, status, message, errCode, "")
}

// gatewayErrResponseWithRequestID returns an OpenAI-compatible error response for gateway endpoints.
func gatewayErrResponseWithRequestID(ctx kratoshttp.Context, status int, message, errCode, requestID string) error {
	errType := gatewayDefaultErrorType(status)
	resp := map[string]interface{}{
		"message": message,
		"type":    errType,
	}
	if errCode != "" {
		resp["code"] = errCode
	}
	if strings.TrimSpace(requestID) != "" {
		resp["request_id"] = requestID
	}
	return ctx.Result(status, map[string]interface{}{
		"error": resp,
	})
}

func gatewayDefaultErrorType(status int) string {
	switch {
	case status == 401:
		return "authentication_error"
	case status == 402:
		return "insufficient_quota"
	case status == 429:
		return "rate_limit_error"
	case status == 400:
		return "invalid_request_error"
	case status >= 500:
		return "server_error"
	default:
		return "invalid_request_error"
	}
}
