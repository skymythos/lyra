package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/observability"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/zaplog"
	"go.uber.org/automaxprocs/maxprocs"
	"go.uber.org/zap"

	_ "github.com/jackc/pgx/v5/stdlib"
)

var (
	Name    string = "gateway-control-plane"
	Version string
	id, _   = os.Hostname()

	openSystemConfigDB = sql.Open
)

func main() {
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "PG") || strings.HasPrefix(name, "OTEL_") {
			_ = os.Unsetenv(name)
		}
	}
	os.Exit(execute(os.Args[1:]))
}

func execute(args []string) int {
	bootstrapLogger, _, syncBootstrapLogger := zaplog.NewBootstrap()
	defer syncBootstrapLogger()
	previousLogger := log.GetLogger()
	log.SetLogger(bootstrapLogger)
	defer log.SetLogger(previousLogger)
	restoreStandardLog := zaplog.RedirectStandardLog(bootstrapLogger, log.LevelInfo, "standard_library_log")
	defer restoreStandardLog()
	configured, err := run(args, bootstrapLogger)
	if err != nil && !configured {
		log.NewHelper(bootstrapLogger).Errorw("msg", "platform_start_failed", "err", err)
	}
	if err != nil {
		return 1
	}
	return 0
}

func run(args []string, bootstrapLogger log.Logger) (configured bool, runErr error) {
	flags := flag.NewFlagSet("server", flag.ContinueOnError)
	flags.SetOutput(zaplog.NewStandardLogger(bootstrapLogger, log.LevelError, "flag_parse_error").Writer())
	configPath := flags.String("config", conf.DefaultFilePath, "path to the YAML configuration file")
	legacyPath := flags.String("conf", "", "legacy configuration file or directory path")
	check := flags.Bool("check-config", false, "validate configuration and exit")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return false, nil
		}
		return false, fmt.Errorf("parse flags: %w", err)
	}
	if flags.NArg() != 0 {
		return false, errors.New("positional arguments are unsupported")
	}
	var hasConfig, hasLegacy bool
	flags.Visit(func(f *flag.Flag) {
		hasConfig = hasConfig || f.Name == "config"
		hasLegacy = hasLegacy || f.Name == "conf"
	})
	if hasConfig && hasLegacy {
		return false, errors.New("--config and -conf are mutually exclusive")
	}
	if hasLegacy {
		*configPath = *legacyPath
		if info, err := os.Stat(*configPath); err == nil && info.IsDir() {
			*configPath = filepath.Join(*configPath, "config.yaml")
		}
	}
	bc, err := conf.LoadFile(*configPath)
	if err != nil {
		return false, err
	}
	dir := filepath.Dir(*configPath)
	supplyTemplates, err := conf.LoadSupplyProviderTemplates(filepath.Join(dir, "supply_provider_templates.yaml"))
	if err != nil {
		return false, fmt.Errorf("%s: invalid or unreadable supply_provider_templates.yaml", *configPath)
	}
	manufacturers, err := conf.LoadManufacturers(filepath.Join(dir, "manufacturers.yaml"))
	if err != nil {
		return false, fmt.Errorf("%s: invalid or unreadable manufacturers.yaml", *configPath)
	}
	if *check {
		log.NewHelper(bootstrapLogger).Infow("msg", "config_validated", "file", *configPath)
		return false, nil
	}

	logger, zapLogger, syncLogger, err := newLogger(bc)
	if err != nil {
		return false, fmt.Errorf("initialize zap logger: %w", err)
	}
	defer syncLogger()
	previousLogger := log.GetLogger()
	log.SetLogger(logger)
	defer log.SetLogger(previousLogger)
	restoreStandardLog := zaplog.RedirectStandardLog(logger, log.LevelInfo, "standard_library_log")
	defer restoreStandardLog()

	helper := log.NewHelper(logger)
	defer func() {
		if runErr != nil {
			helper.Errorw("msg", "platform_start_failed", "err", runErr)
		}
	}()
	shutdownTracing, traceErr := observability.Init(context.Background(), "platform", bc.Observability.OTLP.TracesEndpoint)
	if traceErr != nil {
		helper.Warnw("msg", "otel_tracing_disabled", "error_kind", "exporter_init_failed")
	} else {
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := shutdownTracing(shutdownCtx); err != nil {
				helper.Warnw("msg", "otel_shutdown_failed", "error_kind", "exporter_shutdown_failed")
			}
		}()
	}
	restoreMaxProcs, err := maxprocs.Set(maxprocs.Logger(func(format string, args ...interface{}) {
		helper.Infow("msg", "runtime_gomaxprocs_configured", "detail", fmt.Sprintf(format, args...))
	}))
	if err != nil {
		return true, fmt.Errorf("configure GOMAXPROCS: %w", err)
	}
	defer restoreMaxProcs()

	cryptMgr := configcrypt.New(bc.ConfigEncryptKey)
	liveConfig, err := buildLiveConfig(context.Background(), bc, cryptMgr, logger)
	if err != nil {
		return true, err
	}

	app, cleanup, err := buildApp(bc, bc.Server, bc.Data, bc.Auth, liveConfig, cryptMgr, logger, zapLogger, supplyTemplates, manufacturers)
	if err != nil {
		return true, err
	}
	defer cleanup()

	if err := app.Run(); err != nil {
		return true, err
	}
	return true, nil
}

// buildLiveConfig opens a short-lived sql.DB, reads every system_configs row,
// applies online policy to a Snapshot seeded from the configuration file,
// and returns the *live.Live wrapping it. Once a primary DSN is
// configured, loading is fail-closed: an unreadable or invalid system_configs
// snapshot must not be mistaken for an explicitly empty login allowlist or a
// empty configuration.
func buildLiveConfig(ctx context.Context, bc *conf.Bootstrap, crypt *configcrypt.Manager, logger log.Logger) (*live.Live, error) {
	helper := log.NewHelper(logger)
	snap := live.SnapshotFromBootstrap(bc)

	dsn := ""
	if bc.Data != nil && bc.Data.Database != nil {
		dsn = bc.Data.Database.PrimaryDSN
	}
	if dsn == "" {
		helper.Warnw("msg", "system_config_preload_skipped", "reason", "primary_dsn_missing")
		return live.New(snap), nil
	}

	db, err := openSystemConfigDB("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("preload system_configs: open db: %w", err)
	}
	defer db.Close()

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pingSystemConfigDB(ctx, db); err != nil {
		return nil, fmt.Errorf("preload system_configs: ping: %w", err)
	}

	records, err := querySystemConfigRecords(ctx, db,
		`SELECT config_key, value, updated_at, version FROM system_configs`)
	if err != nil {
		return nil, fmt.Errorf("preload system_configs: %w", err)
	}

	if len(records) > 0 {
		if err := biz.ApplyDBOverlay(snap, records, crypt); err != nil {
			return nil, fmt.Errorf("preload system_configs: overlay: %w", err)
		}
		helper.Infow("msg", "system_config_preload_applied", "rows", len(records))
	}

	return live.New(snap), nil
}

func pingSystemConfigDB(ctx context.Context, db *sql.DB) error {
	for delay := 100 * time.Millisecond; ; delay = min(2*delay, time.Second) {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := db.PingContext(ctx)
		if !retryableSystemConfigPing(err) {
			return err
		}

		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return errors.Join(ctx.Err(), err)
		case <-timer.C:
		}
	}
}

func retryableSystemConfigPing(err error) bool {
	switch wrapped := err.(type) {
	case interface{ Unwrap() []error }:
		causes := wrapped.Unwrap()
		for _, cause := range causes {
			if !retryableSystemConfigPing(cause) {
				return false
			}
		}
		return len(causes) > 0
	case interface{ Unwrap() error }:
		return retryableSystemConfigPing(wrapped.Unwrap())
	default:
		return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET)
	}
}

func querySystemConfigRecords(ctx context.Context, db *sql.DB, query string, args ...any) ([]biz.SystemConfig, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	defer rows.Close()

	records := make([]biz.SystemConfig, 0)
	for rows.Next() {
		var (
			key     string
			raw     []byte
			updated time.Time
			version int
		)
		if err := rows.Scan(&key, &raw, &updated, &version); err != nil {
			return nil, fmt.Errorf("preload system_configs: scan: %w", err)
		}
		records = append(records, biz.SystemConfig{
			Key:       key,
			Value:     json.RawMessage(raw),
			UpdatedAt: updated,
			Version:   version,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate: %w", err)
	}
	return records, nil
}

func newLogger(bc *conf.Bootstrap) (log.Logger, *zap.Logger, func(), error) {
	baseLogger, zapLogger, cleanup, err := zaplog.New(zaplog.Config{
		Dir:        bc.Log.Dir,
		Filename:   bc.Log.Filename,
		Level:      bc.Log.Level,
		MaxSizeMB:  bc.Log.MaxSizeMB,
		MaxBackups: bc.Log.MaxBackups,
		MaxAgeDays: bc.Log.MaxAgeDays,
		Compress:   bc.Log.Compress,
		Stdout:     bc.Log.Stdout,
	})
	if err != nil {
		return nil, nil, nil, err
	}

	logger := log.With(baseLogger,
		"service.id", id,
		"service.name", Name,
		"service.version", Version,
		"trace.id", zaplog.TraceID(),
	)

	return logger, zapLogger, cleanup, nil
}
