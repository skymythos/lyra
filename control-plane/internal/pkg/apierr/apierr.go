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
	Unauthenticated     Code = 40001
	InvalidToken        Code = 40002
	InvalidCredentials  Code = 40003
	EmailAlreadyExists  Code = 40004
	WeakPassword        Code = 40005
	ConfirmTokenInvalid Code = 40006
	MFAChallengeInvalid Code = 40007
	MFACodeInvalid      Code = 40008

	PermissionDenied   Code = 40301
	WorkspaceForbidden Code = 40302

	ResourceNotFound     Code = 40401
	KeyNotFound          Code = 40402
	MemberNotFound       Code = 40403
	InvoiceNotFound      Code = 40404
	LogNotFound          Code = 40405
	RuleNotFound         Code = 40406
	ModelNotAvailable    Code = 40407
	NotificationNotFound Code = 40408

	Conflict               Code = 40901
	EmailAlreadyInvited    Code = 40902
	MemberAlreadyJoined    Code = 40903
	KeyNameTaken           Code = 40904
	RoutingWeightsInvalid  Code = 40905
	RoutingModeLocked      Code = 40906
	OAuthLinkRequired      Code = 40907
	RoutingFallbackInvalid Code = 40908
	OAuthIdentityLinked    Code = 40909
	OAuthProviderLinked    Code = 40910
	LastLoginMethod        Code = 40911
	MFAAlreadyEnabled      Code = 40912
	MFANotEnabled          Code = 40913

	ValidationFailed        Code = 42201
	LimitExceedsBudget      Code = 42202
	ExportTypeUnsupported   Code = 42203
	InviteTokenInvalid      Code = 42204
	RedirectUnsafe          Code = 42205
	VerificationCodeInvalid Code = 42206
	EnterpriseInviteInvalid Code = 42207
	PayloadTooLarge         Code = 41301

	RateLimited        Code = 42901
	ExportLimitReached Code = 42902

	InsufficientBalance  Code = 40202
	StripeCheckoutFailed Code = 40203
	// APIKeyRequired: an API-key-backed action cannot use the selected key
	// because it is missing, inactive, or not recoverable.
	APIKeyRequired Code = 40204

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
	case EmailAlreadyExists:
		return "EMAIL_ALREADY_EXISTS"
	case WeakPassword:
		return "WEAK_PASSWORD"
	case ConfirmTokenInvalid:
		return "CONFIRM_TOKEN_INVALID"
	case MFAChallengeInvalid:
		return "MFA_CHALLENGE_INVALID"
	case MFACodeInvalid:
		return "MFA_CODE_INVALID"
	case PermissionDenied:
		return "PERMISSION_DENIED"
	case WorkspaceForbidden:
		return "WORKSPACE_FORBIDDEN"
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
	case NotificationNotFound:
		return "NOTIFICATION_NOT_FOUND"
	case Conflict:
		return "CONFLICT"
	case EmailAlreadyInvited:
		return "EMAIL_ALREADY_INVITED"
	case MemberAlreadyJoined:
		return "MEMBER_ALREADY_JOINED"
	case KeyNameTaken:
		return "KEY_NAME_TAKEN"
	case RoutingWeightsInvalid:
		return "ROUTING_WEIGHTS_INVALID"
	case RoutingModeLocked:
		return "ROUTING_MODE_LOCKED"
	case OAuthLinkRequired:
		return "OAUTH_LINK_REQUIRED"
	case RoutingFallbackInvalid:
		return "ROUTING_FALLBACK_INVALID"
	case OAuthIdentityLinked:
		return "OAUTH_IDENTITY_ALREADY_LINKED"
	case OAuthProviderLinked:
		return "OAUTH_PROVIDER_ALREADY_LINKED"
	case LastLoginMethod:
		return "LAST_LOGIN_METHOD"
	case MFAAlreadyEnabled:
		return "MFA_ALREADY_ENABLED"
	case MFANotEnabled:
		return "MFA_NOT_ENABLED"
	case ValidationFailed:
		return "VALIDATION_FAILED"
	case LimitExceedsBudget:
		return "LIMIT_EXCEEDS_BUDGET"
	case ExportTypeUnsupported:
		return "EXPORT_TYPE_UNSUPPORTED"
	case InviteTokenInvalid:
		return "INVITE_TOKEN_INVALID"
	case RedirectUnsafe:
		return "REDIRECT_UNSAFE"
	case VerificationCodeInvalid:
		return "VERIFICATION_CODE_INVALID"
	case EnterpriseInviteInvalid:
		return "ENTERPRISE_INVITE_INVALID"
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
