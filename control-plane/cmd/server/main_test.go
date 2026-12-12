package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/server"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestExecuteFormatsFlagFailureAsJSON(t *testing.T) {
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

	if code := execute([]string{"--unknown-platform-flag"}); code != 1 {
		t.Fatalf("execute() code = %d, want 1", code)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("writer.Close() error = %v", err)
	}
	os.Stdout = originalStdout
	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("io.ReadAll(stdout) error = %v", err)
	}
	lines := bytes.Split(bytes.TrimSpace(output), []byte("\n"))
	if len(lines) < 2 {
		t.Fatalf("startup output lines = %d, want flag and terminal JSON logs; output=%q", len(lines), output)
	}
	for _, line := range lines {
		var entry map[string]any
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatalf("startup output contains non-JSON line %q: %v", line, err)
		}
	}
}

func TestBuildLiveConfigFailsClosedWhenSystemConfigsCannotBeRead(t *testing.T) {
	mock := mockSystemConfigDB(t)

	mock.ExpectPing()
	mock.ExpectQuery(`SELECT config_key, value, updated_at, version FROM system_configs`).
		WillReturnError(errors.New("system config store unavailable"))

	bootstrap := &conf.Bootstrap{Data: &conf.Data{Database: &conf.Database{
		PrimaryDSN: "postgres://configured",
	}}}
	_, err := buildLiveConfig(context.Background(), bootstrap,
		configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
		log.DefaultLogger)
	if err == nil {
		t.Fatal("buildLiveConfig() error = nil, want startup failure instead of public fail-open")
	}
}

func TestBuildLiveConfigRetriesTransientPingAndLoadsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mock := mockSystemConfigDB(t)
		mock.ExpectPing().WillReturnError(fmt.Errorf("dial: %w", syscall.ECONNREFUSED))
		mock.ExpectPing().WillReturnError(errors.Join(syscall.ECONNREFUSED, fmt.Errorf("read: %w", syscall.ECONNRESET)))
		mock.ExpectPing()
		mock.ExpectQuery(`SELECT config_key, value, updated_at, version FROM system_configs`).
			WillReturnRows(sqlmock.NewRows([]string{"config_key", "value", "updated_at", "version"}).
				AddRow("login_allowlist", `{"emails":["admin@example.test"]}`, time.Now(), 1))

		bootstrap := &conf.Bootstrap{Data: &conf.Data{Database: &conf.Database{PrimaryDSN: "postgres://configured"}}}
		liveConfig, err := buildLiveConfig(context.Background(), bootstrap, &configcrypt.Manager{}, log.DefaultLogger)
		if err != nil {
			t.Fatal(err)
		}
		emails := liveConfig.Snapshot().LoginAllowlist.Emails
		if len(emails) != 1 || emails[0] != "admin@example.test" {
			t.Fatalf("expected stored allowlist, got %v", emails)
		}
	})
}

func TestBuildLiveConfigRejectsNonTransientPing(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"authentication", &pgconn.PgError{Code: "28P01", Message: "invalid password"}},
		{"database", &pgconn.PgError{Code: "3D000", Message: "unknown database"}},
		{"mixed hosts", errors.Join(syscall.ECONNREFUSED, &pgconn.PgError{Code: "28P01", Message: "invalid password"})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mock := mockSystemConfigDB(t)
			mock.ExpectPing().WillReturnError(tc.err)

			bootstrap := &conf.Bootstrap{Data: &conf.Data{Database: &conf.Database{PrimaryDSN: "postgres://configured"}}}
			liveConfig, err := buildLiveConfig(context.Background(), bootstrap, &configcrypt.Manager{}, log.DefaultLogger)
			if liveConfig != nil || !errors.Is(err, tc.err) {
				t.Fatalf("expected original PostgreSQL error, got %v", err)
			}
		})
	}
}

func TestBuildLiveConfigStopsRetryingOnCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mock := mockSystemConfigDB(t)
		mock.ExpectPing().WillReturnError(syscall.ECONNREFUSED)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			time.Sleep(50 * time.Millisecond)
			cancel()
		}()

		bootstrap := &conf.Bootstrap{Data: &conf.Data{Database: &conf.Database{PrimaryDSN: "postgres://configured"}}}
		liveConfig, err := buildLiveConfig(ctx, bootstrap, &configcrypt.Manager{}, log.DefaultLogger)
		if liveConfig != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation during backoff, got %v", err)
		}
	})
}

func TestBuildLiveConfigStopsRetryingAtStartupDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		mock := mockSystemConfigDB(t)
		for range 8 {
			mock.ExpectPing().WillReturnError(syscall.ECONNREFUSED)
		}

		bootstrap := &conf.Bootstrap{Data: &conf.Data{Database: &conf.Database{PrimaryDSN: "postgres://configured"}}}
		start := time.Now()
		liveConfig, err := buildLiveConfig(context.Background(), bootstrap, &configcrypt.Manager{}, log.DefaultLogger)
		if liveConfig != nil || !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, syscall.ECONNREFUSED) {
			t.Fatalf("expected deadline and connection error, got %v", err)
		}
		if elapsed := time.Since(start); elapsed != 5*time.Second {
			t.Fatalf("startup ended after %v, want 5s", elapsed)
		}
	})
}

func mockSystemConfigDB(t *testing.T) sqlmock.Sqlmock {
	t.Helper()
	db, mock, err := sqlmock.New(sqlmock.MonitorPingsOption(true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	originalOpen := openSystemConfigDB
	openSystemConfigDB = func(string, string) (*sql.DB, error) {
		return db, nil
	}
	t.Cleanup(func() { openSystemConfigDB = originalOpen })

	t.Cleanup(func() {
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}
	})
	return mock
}

func TestNormalizeAllocatesNilSubstructsWithoutSettingValues(t *testing.T) {
	bc := conf.Bootstrap{}
	bc.Normalize()

	// Nil-guard: every sub-struct downstream code dereferences must be non-nil.
	if bc.Server == nil || bc.Server.PublicHTTP == nil || bc.Server.InternalHTTP == nil {
		t.Fatalf("Server sub-structs not allocated: %+v", bc.Server)
	}
	if bc.Data == nil || bc.Data.Database == nil || bc.Data.Redis == nil || bc.Data.LLMGateway == nil || bc.Data.GatewayInternal == nil {
		t.Fatalf("Data sub-structs not allocated: %+v", bc.Data)
	}
	if bc.Auth == nil {
		t.Fatalf("Auth sub-structs not allocated: %+v", bc.Auth)
	}
	if bc.Log == nil {
		t.Fatal("log configuration not allocated")
	}

	// Single source of truth: Normalize must NOT fabricate any default value.
	if bc.Server.InternalHTTP.Addr != "" {
		t.Fatalf("Normalize set InternalHTTP.Addr = %q, want empty (yaml owns defaults)", bc.Server.InternalHTTP.Addr)
	}
	if bc.Log.Dir != "" || bc.Log.Level != "" || bc.Log.MaxSizeMB != 0 {
		t.Fatalf("Normalize set Log defaults: %+v", bc.Log)
	}
}

func TestAppHTTPServersIncludesBothListenersAndSkipsNil(t *testing.T) {
	public := transporthttp.NewServer()
	internal := transporthttp.NewServer()
	got := appHTTPServers(&server.HTTPServers{
		Public:   public,
		Internal: internal,
	})
	if len(got) != 2 {
		t.Fatalf("appHTTPServers() len = %d, want 2", len(got))
	}
	if got[0] != public || got[1] != internal {
		t.Fatalf("appHTTPServers() order = %#v", got)
	}

	got = appHTTPServers(&server.HTTPServers{
		Public:   public,
		Internal: internal,
	})
	if len(got) != 2 {
		t.Fatalf("appHTTPServers() without dedicated webhook len = %d, want 2", len(got))
	}
	if got[0] != public || got[1] != internal {
		t.Fatalf("appHTTPServers() fallback order = %#v", got)
	}
}
