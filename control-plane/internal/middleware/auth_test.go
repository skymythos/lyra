package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestInternalAPITokenFilter(t *testing.T) {
	filter := InternalAPITokenFilter("inner-token")
	handler := filter(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/test", nil)
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("status without token = %d, want 401", res.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/inner/api/v1/test", nil)
	req.Header.Set(InternalAPIAuthHeader, "inner-token")
	res = httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusNoContent {
		t.Fatalf("status with valid token = %d, want 204", res.Code)
	}
}
