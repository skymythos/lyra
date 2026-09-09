package zaplog

import (
	"context"
	"errors"
	"fmt"
	stdlog "log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/natefinch/lumberjack"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	gormlogger "gorm.io/gorm/logger"
	"gorm.io/gorm/utils"
)

// NewBootstrap creates a stdout-only JSON logger for the startup window before
// the configured file/stdout sinks are available.
func NewBootstrap() (log.Logger, *zap.Logger, func()) {
	encoderCfg := productionEncoderConfig()
	core := zapcore.NewCore(
		zapcore.NewJSONEncoder(encoderCfg),
		zapcore.Lock(os.Stdout),
		zapcore.InfoLevel,
	)
	base := zap.New(core, zap.AddCaller())
	return &zapLoggerAdapter{base: base}, base, func() {
		_ = base.Sync()
	}
}

type Config struct {
	Dir        string
	Filename   string
	Level      string
	MaxSizeMB  int
	MaxBackups int
	MaxAgeDays int
	Compress   bool
	Stdout     bool
}

func New(cfg Config) (log.Logger, *zap.Logger, func(), error) {
	if cfg.Dir == "" {
		cfg.Dir = "logs"
	}
	if cfg.Filename == "" {
		cfg.Filename = "platform.log"
	}
	if cfg.Level == "" {
		cfg.Level = "info"
	}
	if cfg.MaxSizeMB <= 0 {
		cfg.MaxSizeMB = 100
	}
	if cfg.MaxBackups <= 0 {
		cfg.MaxBackups = 14
	}
	if cfg.MaxAgeDays <= 0 {
		cfg.MaxAgeDays = 14
	}

	if err := os.MkdirAll(cfg.Dir, 0o755); err != nil {
		return nil, nil, nil, err
	}

	level := zap.NewAtomicLevel()
	if err := level.UnmarshalText([]byte(strings.ToLower(strings.TrimSpace(cfg.Level)))); err != nil {
		return nil, nil, nil, err
	}

	encoderCfg := productionEncoderConfig()
	encoder := zapcore.NewJSONEncoder(encoderCfg)

	// Build per-level log file name: platform.log → platform-info.log, platform-warn.log, platform-error.log
	ext := filepath.Ext(cfg.Filename)
	base := strings.TrimSuffix(cfg.Filename, ext)

	newRotator := func(levelName string) *lumberjack.Logger {
		return &lumberjack.Logger{
			Filename:   filepath.Join(cfg.Dir, base+"-"+levelName+ext),
			MaxSize:    cfg.MaxSizeMB,
			MaxBackups: cfg.MaxBackups,
			MaxAge:     cfg.MaxAgeDays,
			Compress:   cfg.Compress,
			LocalTime:  true,
		}
	}

	// Info core: debug + info (everything below warn)
	infoCore := zapcore.NewCore(encoder, zapcore.AddSync(newRotator("info")),
		zap.LevelEnablerFunc(func(lvl zapcore.Level) bool {
			return lvl >= level.Level() && lvl < zapcore.WarnLevel
		}),
	)
	// Warn core: warn only
	warnCore := zapcore.NewCore(encoder, zapcore.AddSync(newRotator("warn")),
		zap.LevelEnablerFunc(func(lvl zapcore.Level) bool {
			return lvl >= zapcore.WarnLevel && lvl < zapcore.ErrorLevel
		}),
	)
	// Error core: error + fatal
	errorCore := zapcore.NewCore(encoder, zapcore.AddSync(newRotator("error")),
		zap.LevelEnablerFunc(func(lvl zapcore.Level) bool {
			return lvl >= zapcore.ErrorLevel
		}),
	)

	cores := []zapcore.Core{infoCore, warnCore, errorCore}
	if cfg.Stdout {
		cores = append(cores, zapcore.NewCore(
			zapcore.NewJSONEncoder(encoderCfg),
			zapcore.Lock(os.Stdout),
			level,
		))
	}
	core := zapcore.NewTee(cores...)
	zapBase := zap.New(core, zap.AddCaller(), zap.AddCallerSkip(1))

	return &zapLoggerAdapter{base: zapBase}, zapBase, func() {
		_ = zapBase.Sync()
	}, nil
}

func productionEncoderConfig() zapcore.EncoderConfig {
	return zapcore.EncoderConfig{
		TimeKey:        "ts",
		LevelKey:       "level",
		NameKey:        "logger",
		CallerKey:      "caller",
		MessageKey:     "msg",
		StacktraceKey:  "stacktrace",
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapcore.LowercaseLevelEncoder,
		EncodeTime:     zapcore.ISO8601TimeEncoder,
		EncodeDuration: zapcore.MillisDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
	}
}

func TraceID() log.Valuer {
	return func(ctx context.Context) any {
		return strings.TrimSpace(middleware.TraceIDFromContext(ctx))
	}
}

func StripeRequestID() log.Valuer {
	return func(ctx context.Context) any {
		return strings.TrimSpace(middleware.StripeRequestIDFromContext(ctx))
	}
}

type zapLoggerAdapter struct {
	base *zap.Logger
}

// NewStandardLogger adapts standard-library and net/http diagnostic output to
// the same zap-backed application logger. The event name remains stable while the
// original line is stored in detail.
func NewStandardLogger(logger log.Logger, level log.Level, event string) *stdlog.Logger {
	return stdlog.New(&standardLogWriter{
		logger: log.NewHelper(logger),
		level:  level,
		event:  event,
	}, "", 0)
}

// RedirectStandardLog routes the process-wide standard logger through zap and
// returns a restore function for tests and orderly shutdown.
func RedirectStandardLog(logger log.Logger, level log.Level, event string) func() {
	previousWriter := stdlog.Writer()
	previousFlags := stdlog.Flags()
	previousPrefix := stdlog.Prefix()
	stdlog.SetOutput(NewStandardLogger(logger, level, event).Writer())
	stdlog.SetFlags(0)
	stdlog.SetPrefix("")
	return func() {
		stdlog.SetOutput(previousWriter)
		stdlog.SetFlags(previousFlags)
		stdlog.SetPrefix(previousPrefix)
	}
}

type standardLogWriter struct {
	logger *log.Helper
	level  log.Level
	event  string
}

func (w *standardLogWriter) Write(payload []byte) (int, error) {
	detail := strings.TrimSpace(string(payload))
	switch w.level {
	case log.LevelError, log.LevelFatal:
		w.logger.Errorw("msg", w.event, "detail", detail)
	case log.LevelWarn:
		w.logger.Warnw("msg", w.event, "detail", detail)
	case log.LevelDebug:
		w.logger.Debugw("msg", w.event, "detail", detail)
	default:
		w.logger.Infow("msg", w.event, "detail", detail)
	}
	return len(payload), nil
}

func (l *zapLoggerAdapter) Log(level log.Level, keyvals ...any) error {
	fields := make([]zap.Field, 0, len(keyvals)/2)
	msg := ""

	for i := 0; i < len(keyvals); i += 2 {
		key := stringifyKey(keyvals[i])
		if i+1 >= len(keyvals) {
			fields = append(fields, zap.Any(key, nil))
			continue
		}
		value := keyvals[i+1]
		if key == "msg" {
			msg = stringifyValue(value)
			continue
		}
		if shouldSkipField(value) {
			continue
		}
		fields = append(fields, zap.Any(key, value))
	}

	if msg == "" {
		msg = "log"
	}

	switch level {
	case log.LevelDebug:
		l.base.Debug(msg, fields...)
	case log.LevelInfo:
		l.base.Info(msg, fields...)
	case log.LevelWarn:
		l.base.Warn(msg, fields...)
	case log.LevelError:
		l.base.Error(msg, fields...)
	case log.LevelFatal:
		l.base.Fatal(msg, fields...)
	default:
		l.base.Info(msg, fields...)
	}
	return nil
}

func NewGORMLogger(base *zap.Logger) gormlogger.Interface {
	return &gormZapLogger{
		base: base,
		config: gormlogger.Config{
			LogLevel:                  gormlogger.Error,
			SlowThreshold:             0,
			IgnoreRecordNotFoundError: true,
			ParameterizedQueries:      true,
		},
	}
}

type gormZapLogger struct {
	base   *zap.Logger
	config gormlogger.Config
}

func (l *gormZapLogger) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	cloned := *l
	cloned.config.LogLevel = level
	return &cloned
}

func (l *gormZapLogger) ParamsFilter(_ context.Context, sql string, params ...interface{}) (string, []interface{}) {
	if l.config.ParameterizedQueries {
		return sql, nil
	}
	return sql, params
}

func (l *gormZapLogger) Info(ctx context.Context, msg string, data ...interface{}) {
	if l.config.LogLevel < gormlogger.Info {
		return
	}
	fields := append(contextFields(ctx), zap.String("component", "gorm"))
	fields = append(fields, zap.String("msg_template", msg), zap.Any("args", data))
	l.base.Info("gorm_info", fields...)
}

func (l *gormZapLogger) Warn(ctx context.Context, msg string, data ...interface{}) {
	if l.config.LogLevel < gormlogger.Warn {
		return
	}
	fields := append(contextFields(ctx), zap.String("component", "gorm"))
	fields = append(fields, zap.String("msg_template", msg), zap.Any("args", data))
	l.base.Warn("gorm_warn", fields...)
}

func (l *gormZapLogger) Error(ctx context.Context, msg string, data ...interface{}) {
	if l.config.LogLevel < gormlogger.Error {
		return
	}
	fields := append(contextFields(ctx), zap.String("component", "gorm"))
	fields = append(fields, zap.String("msg_template", msg), zap.Any("args", data))
	l.base.Error("gorm_error", fields...)
}

func (l *gormZapLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	if l.config.LogLevel < gormlogger.Error || err == nil {
		return
	}
	if l.config.IgnoreRecordNotFoundError && errors.Is(err, gormlogger.ErrRecordNotFound) {
		return
	}

	sql, rows := fc()
	fields := append(contextFields(ctx),
		zap.String("component", "gorm"),
		zap.String("sql", sql),
		zap.Int64("rows_affected", rows),
		zap.Float64("elapsed_ms", float64(time.Since(begin).Nanoseconds())/1e6),
		zap.String("source", utils.FileWithLineNum()),
		zap.Error(err),
	)
	l.base.Error("gorm_sql_error", fields...)
}

func contextFields(ctx context.Context) []zap.Field {
	fields := make([]zap.Field, 0, 2)
	if traceID := strings.TrimSpace(middleware.TraceIDFromContext(ctx)); traceID != "" {
		fields = append(fields, zap.String("trace.id", traceID))
	}
	if stripeReqID := strings.TrimSpace(middleware.StripeRequestIDFromContext(ctx)); stripeReqID != "" {
		fields = append(fields, zap.String("stripe.req_id", stripeReqID))
	}
	return fields
}

func stringifyKey(key any) string {
	if text := strings.TrimSpace(stringifyValue(key)); text != "" {
		return text
	}
	return "field"
}

func stringifyValue(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case []byte:
		return string(v)
	default:
		return fmt.Sprint(v)
	}
}

func shouldSkipField(value any) bool {
	if value == nil {
		return true
	}
	if text, ok := value.(string); ok {
		return strings.TrimSpace(text) == ""
	}
	return false
}
