package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/observability"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/server"
	"github.com/apigo-labs/gateway-control-plane/internal/zaplog"
	"github.com/go-kratos/kratos/v2"
	"github.com/go-kratos/kratos/v2/config"
	"github.com/go-kratos/kratos/v2/config/file"
	"github.com/go-kratos/kratos/v2/log"
	"github.com/go-kratos/kratos/v2/transport"
	"go.uber.org/automaxprocs/maxprocs"
	"go.uber.org/zap"

	_ "github.com/jackc/pgx/v5/stdlib"
)

var (
	Name     string = "gateway-control-plane"
	Version  string
	flagconf string
	id, _    = os.Hostname()

	openSystemConfigDB = sql.Open
)

func init() {
	flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
	flag.StringVar(&flagconf, "conf", "configs", "config path, eg: -conf config.yaml")
}

func newApp(logger log.Logger, httpServers *server.HTTPServers, tasks *server.BackgroundTasks) *kratos.App {
	servers := appHTTPServers(httpServers)
	return kratos.New(
		kratos.ID(id),
		kratos.Name(Name),
		kratos.Version(Version),
		kratos.Metadata(map[string]string{}),
		kratos.Logger(logger),
		kratos.BeforeStart(func(ctx context.Context) error {
			if tasks == nil {
				return nil
			}
			return tasks.Start(ctx)
		}),
		kratos.AfterStop(func(ctx context.Context) error {
			if tasks == nil {
				return nil
			}
			return tasks.Stop(ctx)
		}),
		kratos.Server(servers...),
	)
}

func appHTTPServers(httpServers *server.HTTPServers) []transport.Server {
	servers := make([]transport.Server, 0, 3)
	if httpServers != nil {
		if httpServers.Public != nil {
			servers = append(servers, httpServers.Public)
		}
		if httpServers.Internal != nil {
			servers = append(servers, httpServers.Internal)
		}
		if httpServers.StripeWebhook != nil {
			servers = append(servers, httpServers.StripeWebhook)
		}
	}
	return servers
}

func main() {
	os.Exit(execute(os.Args[1:]))
}

func execute(args []string) int {
	bootstrapLogger, _, syncBootstrapLogger := zaplog.NewBootstrap()
	defer syncBootstrapLogger()
	previousKratosLogger := log.GetLogger()
	log.SetLogger(bootstrapLogger)
	defer log.SetLogger(previousKratosLogger)
	restoreStandardLog := zaplog.RedirectStandardLog(bootstrapLogger, log.LevelInfo, "standard_library_log")
	defer restoreStandardLog()
	flag.CommandLine.SetOutput(zaplog.NewStandardLogger(bootstrapLogger, log.LevelError, "flag_parse_error").Writer())

	configured, err := run(args)
	if err != nil && !configured {
		log.NewHelper(bootstrapLogger).Errorw("msg", "platform_start_failed", "err", err)
	}
	if err != nil {
		return 1
	}
	return 0
}

func run(args []string) (configured bool, runErr error) {
	if err := flag.CommandLine.Parse(args); err != nil {
		return false, fmt.Errorf("parse flags: %w", err)
	}
	loadDotEnvFiles(flagconf)
	bc, err := loadBootstrapConfig(flagconf)
	if err != nil {
		return false, err
	}

	bc.Normalize()
	if err := applyPlatformBootstrapSecret(context.Background(), &bc, selectedDotEnvEnv()); err != nil {
		return false, err
	}

	warnings, err := conf.Validate(&bc, selectedDotEnvEnv())
	if err != nil {
		return false, err
	}

	logger, zapLogger, syncLogger, err := newLogger(&bc)
	if err != nil {
		return false, fmt.Errorf("initialize zap logger: %w", err)
	}
	defer syncLogger()
	previousKratosLogger := log.GetLogger()
	log.SetLogger(logger)
	defer log.SetLogger(previousKratosLogger)
	restoreStandardLog := zaplog.RedirectStandardLog(logger, log.LevelInfo, "standard_library_log")
	defer restoreStandardLog()

	helper := log.NewHelper(logger)
	defer func() {
		if runErr != nil {
			helper.Errorw("msg", "platform_start_failed", "err", runErr)
		}
	}()
	shutdownTracing, traceErr := observability.Init(context.Background(), "platform")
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

	if len(warnings) > 0 {
		for _, w := range warnings {
			helper.Warnw("msg", "config_validation_warning", "detail", w)
		}
	}

	// Runtime configuration (Stripe / Mail / OAuth / LLM Gateway / Model
	// Catalog) lives in the `system_configs` PG table. Load it now — before
	// wiring the app — so adapters see the DB overlay merged onto env defaults
	// from the first request. See internal/conf/live and internal/biz/system_config.go.
	cryptMgr := configcrypt.New(bc.ConfigEncryptKey)
	if !cryptMgr.Enabled() {
		helper.Warnw("msg", "config_encrypt_key_missing", "detail", "DB-stored secrets cannot be decrypted and admin updates will fail")
	}
	liveConfig, err := buildLiveConfig(context.Background(), &bc, cryptMgr, logger)
	if err != nil {
		return true, err
	}

	app, cleanup, err := wireApp(&bc, bc.Server, bc.Data, bc.Auth, bc.Stripe, bc.Mail, liveConfig, cryptMgr, logger, zapLogger)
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
// applies the DB overlay onto a Snapshot seeded from bootstrap (env/yaml
// defaults), and returns the *live.Live wrapping it. Once a primary DSN is
// configured, loading is fail-closed: an unreadable or invalid system_configs
// snapshot must not be mistaken for an explicitly empty login allowlist or a
// disabled startup-only billing consumer.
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
	if err := db.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("preload system_configs: ping: %w", err)
	}

	records, err := querySystemConfigRecords(ctx, db,
		`SELECT config_key, value, updated_at, version FROM system_configs`)
	if err != nil {
		return nil, fmt.Errorf("preload system_configs: %w", err)
	}

	if len(records) > 0 {
		if err := biz.ApplyStartupDBOverlay(bc, records, crypt); err != nil {
			return nil, fmt.Errorf("preload startup system_configs: %w", err)
		}
		if err := biz.ApplyDBOverlay(snap, records, crypt); err != nil {
			return nil, fmt.Errorf("preload system_configs: overlay: %w", err)
		}
		applyOverlayToBootstrap(bc, snap)
		helper.Infow("msg", "system_config_preload_applied", "rows", len(records))
	}

	return live.New(snap), nil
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

// applyOverlayToBootstrap copies the merged Snapshot back into the *conf.Bootstrap
// pointers so any adapter still reading conf.X (before its live refactor)
// sees the DB-overlaid values on first construction.
func applyOverlayToBootstrap(bc *conf.Bootstrap, snap *live.Snapshot) {
	if bc == nil || snap == nil {
		return
	}
	if bc.Stripe == nil {
		bc.Stripe = &conf.Stripe{}
	}
	*bc.Stripe = snap.Stripe
	if bc.Mail == nil {
		bc.Mail = &conf.Mail{}
	}
	*bc.Mail = snap.Mail
	if bc.Auth != nil {
		if bc.Auth.OAuth == nil {
			bc.Auth.OAuth = &conf.OAuth{}
		}
		*bc.Auth.OAuth = snap.OAuth
	}
	if bc.Data != nil {
		if bc.Data.LLMGateway == nil {
			bc.Data.LLMGateway = &conf.LLMGateway{}
		}
		*bc.Data.LLMGateway = snap.LLMGateway
		if bc.Data.GatewayInternal == nil {
			bc.Data.GatewayInternal = &conf.GatewayInternal{}
		}
		bc.Data.GatewayInternal.BaseURL = snap.GatewayInternalBaseURL
		if bc.Data.ModelCatalog == nil {
			bc.Data.ModelCatalog = &conf.ModelCatalog{}
		}
		*bc.Data.ModelCatalog = snap.ModelCatalog
	}
}

func loadDotEnvFiles(confPath string) {
	paths := candidateDotEnvPaths(confPath, selectedDotEnvEnv())
	for _, path := range paths {
		loadDotEnvFile(path)
	}
}

func loadBootstrapConfig(confPath string) (conf.Bootstrap, error) {
	configFile, err := resolveConfigFilePath(confPath)
	if err != nil {
		return conf.Bootstrap{}, err
	}

	content, err := os.ReadFile(configFile)
	if err != nil {
		return conf.Bootstrap{}, err
	}

	rendered, err := renderConfigEnvTemplate(content)
	if err != nil {
		return conf.Bootstrap{}, fmt.Errorf("render config env template: %w", err)
	}

	tempFile, err := os.CreateTemp("", "platform-config-*.yaml")
	if err != nil {
		return conf.Bootstrap{}, err
	}
	tempPath := tempFile.Name()
	defer os.Remove(tempPath)
	if _, err := tempFile.Write(rendered); err != nil {
		tempFile.Close()
		return conf.Bootstrap{}, err
	}
	if err := tempFile.Close(); err != nil {
		return conf.Bootstrap{}, err
	}

	c := config.New(
		config.WithSource(
			file.NewSource(tempPath),
		),
	)
	defer c.Close()
	if err := c.Load(); err != nil {
		return conf.Bootstrap{}, err
	}

	var bc conf.Bootstrap
	if err := c.Scan(&bc); err != nil {
		return conf.Bootstrap{}, fmt.Errorf("scan config: %w", err)
	}
	return bc, nil
}

func resolveConfigFilePath(confPath string) (string, error) {
	if strings.TrimSpace(confPath) == "" {
		return "", fmt.Errorf("config path is required")
	}

	info, err := os.Stat(confPath)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return filepath.Join(confPath, "config.yaml"), nil
	}
	return confPath, nil
}

// renderConfigEnvTemplate expands ${VAR:default} placeholders against the
// environment. Blank env values are treated as unset (default wins).
func renderConfigEnvTemplate(content []byte) ([]byte, error) {
	input := string(content)
	var out strings.Builder
	out.Grow(len(input))

	for i := 0; i < len(input); {
		if input[i] != '$' || i+1 >= len(input) || input[i+1] != '{' {
			out.WriteByte(input[i])
			i++
			continue
		}

		relEnd := strings.IndexByte(input[i+2:], '}')
		if relEnd < 0 {
			return nil, fmt.Errorf("unclosed env placeholder starting at byte %d", i)
		}
		end := i + 2 + relEnd

		value, err := expandEnvPlaceholder(input[i+2 : end])
		if err != nil {
			return nil, err
		}
		out.WriteString(value)
		i = end + 1
	}

	return []byte(out.String()), nil
}

func expandEnvPlaceholder(expr string) (string, error) {
	key := expr
	def := ""
	if idx := strings.IndexByte(expr, ':'); idx >= 0 {
		key = expr[:idx]
		def = expr[idx+1:]
	}

	key = strings.TrimSpace(key)
	if key == "" {
		return "", fmt.Errorf("empty env key in placeholder %q", expr)
	}

	if value, ok := os.LookupEnv(key); ok && strings.TrimSpace(value) != "" {
		return value, nil
	}
	return def, nil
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
		"stripe.req_id", zaplog.StripeRequestID(),
	)

	return logger, zapLogger, cleanup, nil
}

func candidateDotEnvPaths(confPath string, envName string) []string {
	seen := make(map[string]struct{})
	var paths []string

	addPath := func(path string) {
		if path == "" {
			return
		}
		cleaned := filepath.Clean(path)
		if _, ok := seen[cleaned]; ok {
			return
		}
		seen[cleaned] = struct{}{}
		paths = append(paths, cleaned)
	}

	addVariants := func(baseDir string) {
		if baseDir == "" {
			return
		}
		addPath(filepath.Join(baseDir, ".env-"+envName))
		addPath(filepath.Join(baseDir, ".env-"+envName+".local"))
	}

	if cwd, err := os.Getwd(); err == nil {
		addVariants(cwd)
	}

	if confPath != "" {
		confDir := filepath.Clean(confPath)
		info, err := os.Stat(confDir)
		if err == nil && !info.IsDir() {
			confDir = filepath.Dir(confDir)
		}
		addVariants(confDir)
	}

	return paths
}

func selectedDotEnvEnv() string {
	switch normalizePlatformEnv(os.Getenv("PLATFORM_ENV")) {
	case "", "dev", "development", "local", "test":
		return "dev"
	case "pro", "prod", "production":
		return "pro"
	default:
		return normalizePlatformEnv(os.Getenv("PLATFORM_ENV"))
	}
}

func loadDotEnvFile(path string) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}

		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}

		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}

		if unquoted, err := strconvUnquoteEnv(value); err == nil {
			value = unquoted
		}

		_ = os.Setenv(key, value)
	}
}

func strconvUnquoteEnv(value string) (string, error) {
	if len(value) < 2 {
		return value, fmt.Errorf("too short")
	}
	if (strings.HasPrefix(value, "\"") && strings.HasSuffix(value, "\"")) ||
		(strings.HasPrefix(value, "'") && strings.HasSuffix(value, "'")) {
		return value[1 : len(value)-1], nil
	}
	return value, fmt.Errorf("not quoted")
}

func normalizePlatformEnv(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}
