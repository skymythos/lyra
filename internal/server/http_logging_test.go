package server

import (
	"testing"

	"github.com/go-kratos/kratos/v2/log"
	kratoshttp "github.com/go-kratos/kratos/v2/transport/http"
)

type captureLogger struct {
	level   log.Level
	keyvals []any
}

func (l *captureLogger) Log(level log.Level, keyvals ...any) error {
	l.level = level
	l.keyvals = append([]any(nil), keyvals...)
	return nil
}

func TestHTTPServerErrorsUseStructuredApplicationLogger(t *testing.T) {
	logger := &captureLogger{}
	srv := kratoshttp.NewServer()
	applyHTTPTransportLimits(srv, logger, false)

	srv.Server.ErrorLog.Print("accept failed")

	if logger.level != log.LevelError {
		t.Fatalf("level = %v, want error", logger.level)
	}
	fields := make(map[any]any)
	for i := 0; i+1 < len(logger.keyvals); i += 2 {
		fields[logger.keyvals[i]] = logger.keyvals[i+1]
	}
	if fields["msg"] != "http_server_error" || fields["detail"] != "accept failed" {
		t.Fatalf("fields = %#v", fields)
	}
}
