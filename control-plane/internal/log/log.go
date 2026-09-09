// Package log provides the small structured logging contract used by the control plane.
package log

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
)

type Level int8

const (
	LevelDebug Level = iota - 1
	LevelInfo
	LevelWarn
	LevelError
	LevelFatal
)

func (l Level) String() string {
	switch l {
	case LevelDebug:
		return "DEBUG"
	case LevelInfo:
		return "INFO"
	case LevelWarn:
		return "WARN"
	case LevelError:
		return "ERROR"
	case LevelFatal:
		return "FATAL"
	default:
		return ""
	}
}

type Logger interface {
	Log(level Level, keyvals ...any) error
}
type Valuer func(context.Context) any

type stdLogger struct {
	writer io.Writer
	mu     sync.Mutex
}

func NewStdLogger(w io.Writer) Logger {
	if w == nil {
		w = io.Discard
	}
	return &stdLogger{writer: w}
}
func (l *stdLogger) Log(level Level, keyvals ...any) error {
	if len(keyvals)%2 != 0 {
		keyvals = append(keyvals, "KEYVALS UNPAIRED")
	}
	var line strings.Builder
	line.WriteString(level.String())
	for i := 0; i < len(keyvals); i += 2 {
		_, _ = fmt.Fprintf(&line, " %v=%v", keyvals[i], keyvals[i+1])
	}
	line.WriteByte('\n')
	l.mu.Lock()
	defer l.mu.Unlock()
	_, err := io.WriteString(l.writer, line.String())
	return err
}

var (
	globalMu      sync.RWMutex
	DefaultLogger Logger = NewStdLogger(io.Discard)
)

func SetLogger(l Logger) {
	globalMu.Lock()
	defer globalMu.Unlock()
	if l != nil {
		DefaultLogger = l
	}
}
func GetLogger() Logger { globalMu.RLock(); defer globalMu.RUnlock(); return DefaultLogger }

type contextLogger struct {
	base   Logger
	fields []any
	ctx    context.Context
}

func (l *contextLogger) Log(level Level, keyvals ...any) error {
	all := append(append([]any(nil), l.fields...), keyvals...)
	for i, value := range all {
		if v, ok := value.(Valuer); ok {
			all[i] = v(l.ctx)
		}
	}
	return l.base.Log(level, all...)
}
func With(l Logger, fields ...any) Logger {
	if l == nil {
		l = GetLogger()
	}
	return &contextLogger{base: l, fields: append([]any(nil), fields...), ctx: context.Background()}
}
func WithContext(ctx context.Context, l Logger) Logger {
	if existing, ok := l.(*contextLogger); ok {
		clone := *existing
		clone.ctx = ctx
		return &clone
	}
	return &contextLogger{base: l, ctx: ctx}
}

type Helper struct{ logger Logger }

func NewHelper(l Logger, _ ...any) *Helper {
	if l == nil {
		l = GetLogger()
	}
	return &Helper{logger: l}
}
func (h *Helper) Logger() Logger { return h.logger }
func (h *Helper) WithContext(ctx context.Context) *Helper {
	return NewHelper(WithContext(ctx, h.logger))
}
func (h *Helper) Log(level Level, keyvals ...any) { _ = h.logger.Log(level, keyvals...) }
func (h *Helper) Debug(a ...any)                  { h.Log(LevelDebug, "msg", fmt.Sprint(a...)) }
func (h *Helper) Info(a ...any)                   { h.Log(LevelInfo, "msg", fmt.Sprint(a...)) }
func (h *Helper) Warn(a ...any)                   { h.Log(LevelWarn, "msg", fmt.Sprint(a...)) }
func (h *Helper) Error(a ...any)                  { h.Log(LevelError, "msg", fmt.Sprint(a...)) }
func (h *Helper) Debugf(f string, a ...any)       { h.Debug(fmt.Sprintf(f, a...)) }
func (h *Helper) Infof(f string, a ...any)        { h.Info(fmt.Sprintf(f, a...)) }
func (h *Helper) Warnf(f string, a ...any)        { h.Warn(fmt.Sprintf(f, a...)) }
func (h *Helper) Errorf(f string, a ...any)       { h.Error(fmt.Sprintf(f, a...)) }
func (h *Helper) Debugw(kv ...any)                { h.Log(LevelDebug, kv...) }
func (h *Helper) Infow(kv ...any)                 { h.Log(LevelInfo, kv...) }
func (h *Helper) Warnw(kv ...any)                 { h.Log(LevelWarn, kv...) }
func (h *Helper) Errorw(kv ...any)                { h.Log(LevelError, kv...) }
