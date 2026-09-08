package service

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// fail maps any error to the standard error envelope. An *apierr.AppError is
// rendered with its stable business code and (optional) details; any other
// error is treated as an internal error.
func fail(ctx transporthttp.Context, err error) error {
	appErr := apierr.From(err)
	resp := map[string]interface{}{
		"code":    int(appErr.Code),
		"message": appErr.Message,
		"data":    nil,
	}
	if len(appErr.Details) > 0 {
		resp["details"] = appErr.Details
	}
	return ctx.Result(appErr.HTTPStatus, resp)
}

// notImplemented is the placeholder handler for P1/P2 endpoints not yet built
// in this milestone. It returns a stable NOT_IMPLEMENTED envelope.
// bindJSON binds the request JSON body into v, returning a VALIDATION_FAILED
// AppError on malformed input.
func bindJSON(ctx transporthttp.Context, v interface{}) error {
	if err := ctx.Bind(v); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return apierr.New(apierr.PayloadTooLarge, "request body too large").WithCause(err)
		}
		return apierr.New(apierr.ValidationFailed, "invalid request body").WithCause(err)
	}
	return nil
}

// mustMarshal is a helper for idempotency storage; errors are swallowed since
// the value always comes from our own response structs.
// atoiDefault parses s as an int, returning def on empty/invalid input.
func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}
