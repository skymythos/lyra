package apierr

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
)

func TestHTTPStatusMapping(t *testing.T) {
	cases := map[Code]int{
		Unauthenticated:    http.StatusUnauthorized,
		InvalidToken:       http.StatusUnauthorized,
		InvalidCredentials: http.StatusUnauthorized,
		RateLimited:        http.StatusTooManyRequests,
		InternalError:      http.StatusInternalServerError,
		UpstreamError:      http.StatusBadGateway,
		// business errors stay 200
		ValidationFailed:    http.StatusOK,
		InsufficientBalance: http.StatusOK,
		WorkspaceForbidden:  http.StatusOK,
		KeyNameTaken:        http.StatusOK,
	}
	for code, want := range cases {
		if got := New(code, "x").HTTPStatus; got != want {
			t.Fatalf("code %d HTTPStatus = %d, want %d", code, got, want)
		}
	}
}

func TestInsufficientBalanceStableName(t *testing.T) {
	if got := InsufficientBalance.String(); got != "INSUFFICIENT_BALANCE" {
		t.Fatalf("InsufficientBalance.String() = %q, want INSUFFICIENT_BALANCE", got)
	}
}

func TestFromExtractsAppError(t *testing.T) {
	orig := New(KeyNameTaken, "name taken")
	wrapped := fmt.Errorf("wrap: %w", orig)
	got := From(wrapped)
	if got.Code != KeyNameTaken {
		t.Fatalf("From did not extract AppError: got code %d", got.Code)
	}
}

func TestFromWrapsPlainError(t *testing.T) {
	got := From(errors.New("boom"))
	if got.Code != InternalError {
		t.Fatalf("From plain error: got code %d, want InternalError", got.Code)
	}
	if got.Unwrap() == nil {
		t.Fatalf("expected cause to be preserved")
	}
}

func TestWithDetails(t *testing.T) {
	e := New(WeakPassword, "weak").WithDetails(map[string]any{"failed_rules": []string{"length"}})
	if e.Details["failed_rules"] == nil {
		t.Fatalf("details not attached")
	}
}
