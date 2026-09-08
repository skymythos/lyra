package http

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

func TestHandlerErrorIsLoggedWithoutLeakingDetails(t *testing.T) {
	var output bytes.Buffer
	server := NewServer(Logger(log.NewStdLogger(&output)))
	server.Route("").GET("/failure", func(Context) error { return errors.New("private database detail") })
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/failure", nil))
	if recorder.Code != http.StatusInternalServerError || strings.Contains(recorder.Body.String(), "private database detail") {
		t.Fatalf("response = %d %q", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(output.String(), "private database detail") {
		t.Fatalf("server log does not contain diagnostic detail: %q", output.String())
	}
}

func TestRecoveryReturnsGenericJSON(t *testing.T) {
	server := NewServer(Logger(log.NewStdLogger(&bytes.Buffer{})))
	server.Route("").GET("/panic", func(Context) error { panic("private panic detail") })
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/panic", nil))
	if recorder.Code != http.StatusInternalServerError || strings.Contains(recorder.Body.String(), "private panic detail") {
		t.Fatalf("response = %d %q", recorder.Code, recorder.Body.String())
	}
}
