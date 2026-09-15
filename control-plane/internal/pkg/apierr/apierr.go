// Package apierr defines the platform's stable error-code catalog (API Spec v2
// §0.3) and a typed AppError that biz/service layers return. The transport layer
// maps an AppError to the response envelope; the numeric business code is stable
// and drives frontend i18n, while HTTPStatus stays 200 for business errors
// (only auth / rate-limit / unavailable use 401/429/5xx per §0.2).
package apierr

import (
	"errors"
	"fmt"
	"net/http"
)

// Code is a stable business error code (the integer emitted to clients).
type Code int

// Error-code catalog (§0.3). The names mirror the spec's enum labels.
const (
	Unauthenticated    Code = 40001
	InvalidToken       Code = 40002
	InvalidCredentials Code = 40003
	WeakPassword       Code = 40005

	PermissionDenied Code = 40301
	// AccountClosed: the account is permanently closed; login is rejected.
	AccountClosed Code = 40303
	// AccountSuspended: the account is suspended; login is rejected until an
	// administrator restores access.
	AccountSuspended Code = 40304

	ResourceNotFound  Code = 40401
	KeyNotFound       Code = 40402
	MemberNotFound    Code = 40403
	InvoiceNotFound   Code = 40404
	LogNotFound       Code = 40405
	RuleNotFound      Code = 40406
	ModelNotAvailable Code = 40407

	Conflict               Code = 40901
	MemberAlreadyJoined    Code = 40903
	KeyNameTaken           Code = 40904
	RoutingWeightsInvalid  Code = 40905
	RoutingModeLocked      Code = 40906
	RoutingFallbackInvalid Code = 40908
	// PlatformCreatorProtected: the platform creator's access cannot be
	// suspended or demoted.
	PlatformCreatorProtected Code = 40907
	// KeyOwnerInactive: an API key cannot be enabled while its owning member
	// or project is disabled.
	KeyOwnerInactive Code = 40909
	// BootstrapCompleted: one-time administrator bootstrap already ran.
	BootstrapCompleted Code = 40910
	// RequestInProgress: a request with the same Idempotency-Key is still
	// being processed.
	RequestInProgress Code = 40911
	// EmailTaken: the email address is already used by another account.
	EmailTaken Code = 40912
	// ProjectKeyExists: the project already has an API key.
	ProjectKeyExists Code = 40913
	// UserKeyExists: the member already has a personal API key.
	UserKeyExists Code = 40916
	// IdempotencyPayloadMismatch: the Idempotency-Key was already used with a
	// different request payload.
	IdempotencyPayloadMismatch Code = 40914
	// SelfSuspensionForbidden: the signed-in administrator cannot suspend its
	// own account.
	SelfSuspensionForbidden Code = 40915

	ValidationFailed      Code = 42201
	LimitExceedsBudget    Code = 42202
	ExportTypeUnsupported Code = 42203
	PayloadTooLarge       Code = 41301
	// ProviderHasOffers: the provider cannot be deleted while model offers
	// still reference it.
	ProviderHasOffers Code = 42204
	// ProviderHasLedger: the provider cannot be deleted because fund ledger
	// records exist.
	ProviderHasLedger Code = 42206
	// ModelHasOffers: the model cannot be deleted while offers reference it.
	ModelHasOffers Code = 42207
	// OfferHasRecords: the offer cannot be deleted because reservation or
	// settlement records exist; disable it instead.
	OfferHasRecords Code = 42208
	// ProviderProtocolInUse: a provider protocol cannot be removed while
	// model bindings still use it.
	ProviderProtocolInUse Code = 42209
	// ModelProtocolUnsupported: the model protocol is not supported by the
	// provider it is being bound to.
	ModelProtocolUnsupported Code = 42210

	RateLimited        Code = 42901
	ExportLimitReached Code = 42902

	InsufficientBalance  Code = 40202
	StripeCheckoutFailed Code = 40203
	// APIKeyRequired: an API-key-backed action cannot use the selected key
	// because it is missing, inactive, or not recoverable.
	APIKeyRequired Code = 40204
	// APIKeyInactive: the selected API key is disabled; reactivate it first.
	APIKeyInactive Code = 40205

	InternalError Code = 50001
	UpstreamError Code = 50201
)

// String returns the constant name for this error code (e.g. "WORKSPACE_FORBIDDEN").
// Used for SSE error events and API documentation.
func (c Code) String() string {
	switch c {
	case Unauthenticated:
		return "UNAUTHENTICATED"
	case InvalidToken:
		return "INVALID_TOKEN"
	case InvalidCredentials:
		return "INVALID_CREDENTIALS"
	case WeakPassword:
		return "WEAK_PASSWORD"
	case PermissionDenied:
		return "PERMISSION_DENIED"
	case AccountClosed:
		return "ACCOUNT_CLOSED"
	case AccountSuspended:
		return "ACCOUNT_SUSPENDED"
	case ResourceNotFound:
		return "RESOURCE_NOT_FOUND"
	case KeyNotFound:
		return "KEY_NOT_FOUND"
	case MemberNotFound:
		return "MEMBER_NOT_FOUND"
	case InvoiceNotFound:
		return "INVOICE_NOT_FOUND"
	case LogNotFound:
		return "LOG_NOT_FOUND"
	case RuleNotFound:
		return "RULE_NOT_FOUND"
	case ModelNotAvailable:
		return "MODEL_NOT_AVAILABLE"
	case Conflict:
		return "CONFLICT"
	case MemberAlreadyJoined:
		return "MEMBER_ALREADY_JOINED"
	case KeyNameTaken:
		return "KEY_NAME_TAKEN"
	case RoutingWeightsInvalid:
		return "ROUTING_WEIGHTS_INVALID"
	case RoutingModeLocked:
		return "ROUTING_MODE_LOCKED"
	case RoutingFallbackInvalid:
		return "ROUTING_FALLBACK_INVALID"
	case PlatformCreatorProtected:
		return "PLATFORM_CREATOR_PROTECTED"
	case KeyOwnerInactive:
		return "KEY_OWNER_INACTIVE"
	case BootstrapCompleted:
		return "BOOTSTRAP_COMPLETED"
	case RequestInProgress:
		return "REQUEST_IN_PROGRESS"
	case EmailTaken:
		return "EMAIL_TAKEN"
	case ProjectKeyExists:
		return "PROJECT_KEY_EXISTS"
	case UserKeyExists:
		return "USER_KEY_EXISTS"
	case IdempotencyPayloadMismatch:
		return "IDEMPOTENCY_PAYLOAD_MISMATCH"
	case SelfSuspensionForbidden:
		return "SELF_SUSPENSION_FORBIDDEN"
	case ValidationFailed:
		return "VALIDATION_FAILED"
	case LimitExceedsBudget:
		return "LIMIT_EXCEEDS_BUDGET"
	case ExportTypeUnsupported:
		return "EXPORT_TYPE_UNSUPPORTED"
	case ProviderHasOffers:
		return "PROVIDER_HAS_OFFERS"
	case ProviderHasLedger:
		return "PROVIDER_HAS_LEDGER"
	case ModelHasOffers:
		return "MODEL_HAS_OFFERS"
	case OfferHasRecords:
		return "OFFER_HAS_RECORDS"
	case ProviderProtocolInUse:
		return "PROVIDER_PROTOCOL_IN_USE"
	case ModelProtocolUnsupported:
		return "MODEL_PROTOCOL_UNSUPPORTED"
	case PayloadTooLarge:
		return "PAYLOAD_TOO_LARGE"
	case RateLimited:
		return "RATE_LIMITED"
	case ExportLimitReached:
		return "EXPORT_LIMIT_REACHED"
	case InsufficientBalance:
		return "INSUFFICIENT_BALANCE"
	case StripeCheckoutFailed:
		return "STRIPE_CHECKOUT_FAILED"
	case APIKeyRequired:
		return "API_KEY_REQUIRED"
	case APIKeyInactive:
		return "API_KEY_INACTIVE"
	case InternalError:
		return "INTERNAL_ERROR"
	case UpstreamError:
		return "UPSTREAM_ERROR"
	default:
		return fmt.Sprintf("UNKNOWN_ERROR_%d", c)
	}
}

// httpStatus returns the HTTP status to emit for a code. Business errors return
// 200 (envelope carries the real code); only auth, rate-limit, and server/
// upstream failures escalate the HTTP status.
func (c Code) httpStatus() int {
	switch c {
	case Unauthenticated, InvalidToken, InvalidCredentials:
		return http.StatusUnauthorized
	case RateLimited:
		return http.StatusTooManyRequests
	case PayloadTooLarge:
		return http.StatusRequestEntityTooLarge
	case InternalError:
		return http.StatusInternalServerError
	case UpstreamError:
		return http.StatusBadGateway
	default:
		return http.StatusOK
	}
}

// AppError is a typed business error carrying a stable code, a debug message
// (English), an optional details payload, and the HTTP status to emit.
type AppError struct {
	Code       Code
	Message    string
	HTTPStatus int
	Details    map[string]any
	cause      error
}

func (e *AppError) Error() string {
	if e == nil {
		return ""
	}
	if e.cause != nil {
		return fmt.Sprintf("%d: %s: %v", e.Code, e.Message, e.cause)
	}
	return fmt.Sprintf("%d: %s", e.Code, e.Message)
}

func (e *AppError) Unwrap() error { return e.cause }

// New builds an AppError with the code's default HTTP status.
func New(code Code, message string) *AppError {
	return &AppError{Code: code, Message: message, HTTPStatus: code.httpStatus()}
}

// WithDetails attaches a details map (e.g. failed password rules, min amount).
func (e *AppError) WithDetails(details map[string]any) *AppError {
	e.Details = details
	return e
}

// WithCause wraps an underlying error for logging (not exposed to clients).
func (e *AppError) WithCause(cause error) *AppError {
	e.cause = cause
	return e
}

// From extracts an *AppError from err, or wraps it as an InternalError.
func From(err error) *AppError {
	if err == nil {
		return nil
	}
	var appErr *AppError
	if errors.As(err, &appErr) {
		return appErr
	}
	return New(InternalError, "internal error").WithCause(err)
}
