package zaplog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

func TestNewWritesStructuredJSONLogToFile(t *testing.T) {
	logDir := t.TempDir()
	logger, _, cleanup, err := New(Config{
		Dir:        logDir,
		Filename:   "app.log",
		Level:      "info",
		MaxSizeMB:  10,
		MaxBackups: 2,
		MaxAgeDays: 14,
		Compress:   true,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer cleanup()

	ctx := context.WithValue(context.Background(), middleware.CtxTraceID, "trace-123")
	ctx = context.WithValue(ctx, middleware.CtxStripeRequestID, "req_stripe_123")
	logger = log.With(logger,
		"service.name", "platform",
		"trace.id", TraceID(),
		"stripe.req_id", StripeRequestID(),
	)
	logger = log.WithContext(ctx, logger)

	if err := logger.Log(log.LevelInfo, "msg", "hello world", "component", "test"); err != nil {
		t.Fatalf("logger.Log() error = %v", err)
	}
	cleanup()

	entry := readSingleJSONLogEntry(t, filepath.Join(logDir, "app-info.log"))
	if entry["msg"] != "hello world" {
		t.Fatalf("msg = %#v", entry["msg"])
	}
	if entry["trace.id"] != "trace-123" {
		t.Fatalf("trace.id = %#v", entry["trace.id"])
	}
	if entry["stripe.req_id"] != "req_stripe_123" {
		t.Fatalf("stripe.req_id = %#v", entry["stripe.req_id"])
	}
	if entry["service.name"] != "platform" {
		t.Fatalf("service.name = %#v", entry["service.name"])
	}
}

func TestNewWritesStructuredJSONLogToStdout(t *testing.T) {
	originalStdout := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() error = %v", err)
	}
	os.Stdout = writer
	t.Cleanup(func() {
		os.Stdout = originalStdout
		_ = reader.Close()
		_ = writer.Close()
	})

	logger, _, cleanup, err := New(Config{
		Dir:       t.TempDir(),
		Filename:  "app.log",
		Level:     "info",
		Stdout:    true,
		MaxSizeMB: 10,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if err := logger.Log(log.LevelInfo, "msg", "stdout hello", "component", "test"); err != nil {
		t.Fatalf("logger.Log() error = %v", err)
	}
	cleanup()
	if err := writer.Close(); err != nil {
		t.Fatalf("writer.Close() error = %v", err)
	}
	os.Stdout = originalStdout

	stdout, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("io.ReadAll(stdout) error = %v", err)
	}

	var entry map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(stdout))), &entry); err != nil {
		t.Fatalf("json.Unmarshal(stdout) error = %v; stdout=%q", err, stdout)
	}
	if entry["msg"] != "stdout hello" {
		t.Fatalf("msg = %#v", entry["msg"])
	}
}

func TestNewBootstrapWritesStructuredJSONToStdout(t *testing.T) {
	originalStdout := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() error = %v", err)
	}
	os.Stdout = writer
	t.Cleanup(func() {
		os.Stdout = originalStdout
		_ = reader.Close()
		_ = writer.Close()
	})

	logger, _, cleanup := NewBootstrap()
	logger.Log(log.LevelError, "msg", "bootstrap_failed", "err", "invalid config")
	cleanup()
	if err := writer.Close(); err != nil {
		t.Fatalf("writer.Close() error = %v", err)
	}
	os.Stdout = originalStdout

	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("io.ReadAll(stdout) error = %v", err)
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(output))), &entry); err != nil {
		t.Fatalf("bootstrap output is not JSON: %v; output=%q", err, output)
	}
	if entry["msg"] != "bootstrap_failed" || entry["err"] != "invalid config" {
		t.Fatalf("bootstrap entry = %#v", entry)
	}
}

func TestNewStandardLoggerWritesThroughZapAsJSON(t *testing.T) {
	logDir := t.TempDir()
	logger, _, cleanup, err := New(Config{
		Dir:       logDir,
		Filename:  "stdlib.log",
		Level:     "info",
		MaxSizeMB: 10,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer cleanup()

	NewStandardLogger(logger, log.LevelError, "http_server_error").Printf("accept failed: %s", "closed")
	cleanup()

	entry := readSingleJSONLogEntry(t, filepath.Join(logDir, "stdlib-error.log"))
	if entry["msg"] != "http_server_error" {
		t.Fatalf("msg = %#v", entry["msg"])
	}
	if entry["detail"] != "accept failed: closed" {
		t.Fatalf("detail = %#v", entry["detail"])
	}
}

func TestNewGORMLoggerOnlyLogsErrors(t *testing.T) {
	logDir := t.TempDir()
	_, zapLogger, cleanup, err := New(Config{
		Dir:        logDir,
		Filename:   "gorm.log",
		Level:      "info",
		MaxSizeMB:  10,
		MaxBackups: 2,
		MaxAgeDays: 14,
		Compress:   true,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer cleanup()

	gormLogger := NewGORMLogger(zapLogger)
	ctx := context.WithValue(context.Background(), middleware.CtxTraceID, "trace-gorm")

	gormLogger.Trace(ctx, time.Now().Add(-20*time.Millisecond), func() (string, int64) {
		return "SELECT * FROM users WHERE id = 1", 1
	}, nil)
	cleanup()

	logPath := filepath.Join(logDir, "gorm-error.log")
	if content := readOptionalLogFile(t, logPath); strings.TrimSpace(content) != "" {
		t.Fatalf("gorm log should be empty for successful SQL, got %q", content)
	}

	gormLogger.Trace(ctx, time.Now().Add(-20*time.Millisecond), func() (string, int64) {
		return "SELECT * FROM users WHERE id = 1", 1
	}, errors.New("db failed"))
	cleanup()

	entry := readSingleJSONLogEntry(t, logPath)
	if entry["msg"] != "gorm_sql_error" {
		t.Fatalf("msg = %#v", entry["msg"])
	}
	if entry["trace.id"] != "trace-gorm" {
		t.Fatalf("trace.id = %#v", entry["trace.id"])
	}
	if entry["sql"] != "SELECT * FROM users WHERE id = 1" {
		t.Fatalf("sql = %#v", entry["sql"])
	}
}

func TestNewGORMLoggerIgnoresRecordNotFound(t *testing.T) {
	logDir := t.TempDir()
	_, zapLogger, cleanup, err := New(Config{
		Dir:        logDir,
		Filename:   "gorm.log",
		Level:      "info",
		MaxSizeMB:  10,
		MaxBackups: 2,
		MaxAgeDays: 14,
		Compress:   true,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer cleanup()

	gormLogger := NewGORMLogger(zapLogger)
	ctx := context.WithValue(context.Background(), middleware.CtxTraceID, "trace-gorm-not-found")

	gormLogger.Trace(ctx, time.Now().Add(-20*time.Millisecond), func() (string, int64) {
		return "SELECT * FROM users WHERE id = 404", 0
	}, fmt.Errorf("wrapped: %w", gormlogger.ErrRecordNotFound))
	cleanup()

	logPath := filepath.Join(logDir, "gorm-error.log")
	if content := readOptionalLogFile(t, logPath); strings.TrimSpace(content) != "" {
		t.Fatalf("gorm log should be empty for record not found, got %q", content)
	}
}

func TestNewGORMLoggerFiltersSQLParameters(t *testing.T) {
	gormLogger := NewGORMLogger(nil)
	filter, ok := gormLogger.(gorm.ParamsFilter)
	if !ok {
		t.Fatal("NewGORMLogger() must implement gorm.ParamsFilter")
	}

	const query = `INSERT INTO user_mfa_factors (secret_ciphertext) VALUES ($1)`
	filteredQuery, filteredParams := filter.ParamsFilter(context.Background(), query, "mfa:v1:encrypted-secret")
	if filteredQuery != query {
		t.Fatalf("filtered query = %q, want parameterized query unchanged", filteredQuery)
	}
	if len(filteredParams) != 0 {
		t.Fatalf("filtered params = %#v, want no values available for interpolation", filteredParams)
	}
}

func readSingleJSONLogEntry(t *testing.T, path string) map[string]any {
	t.Helper()

	content := strings.TrimSpace(readLogFile(t, path))
	lines := strings.Split(content, "\n")
	lastLine := lines[len(lines)-1]

	var entry map[string]any
	if err := json.Unmarshal([]byte(lastLine), &entry); err != nil {
		t.Fatalf("json.Unmarshal(%q) error = %v", lastLine, err)
	}
	return entry
}

func readLogFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s) error = %v", path, err)
	}
	return string(data)
}

func readOptionalLogFile(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)
	if err == nil {
		return string(data)
	}
	if os.IsNotExist(err) {
		return ""
	}
	t.Fatalf("ReadFile(%s) error = %v", path, err)
	return ""
}
