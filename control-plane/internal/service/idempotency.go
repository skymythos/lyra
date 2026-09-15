package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	mw "github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idempotency"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// IdempotencyGate wraps a handler with §0.6 Idempotency-Key semantics. When
// the client sends the header, the first successful response is stored for
// 24h; subsequent calls with the same (user, endpoint, key) receive the
// cached body with an `Idempotent-Replay: true` header.
//
// Handlers that produce non-JSON output (SSE streams) MUST NOT be wrapped —
// the buffer would only see the initial frame.
type IdempotencyGate struct {
	store *idempotency.Store
}

// NewIdempotencyGate builds the gate.
func NewIdempotencyGate(store *idempotency.Store) *IdempotencyGate {
	return &IdempotencyGate{store: store}
}

// Wrap returns a handler that replays cached responses on Idempotency-Key hit
// and persists new responses on miss.
func (g *IdempotencyGate) Wrap(next func(transporthttp.Context) error) func(transporthttp.Context) error {
	return func(ctx transporthttp.Context) error {
		if g == nil || g.store == nil {
			return next(ctx)
		}
		clientKey := strings.TrimSpace(ctx.Request().Header.Get("Idempotency-Key"))
		if clientKey == "" {
			return next(ctx)
		}
		userEnc := mw.UserIDFromContext(ctx)
		if userEnc == "" {
			return next(ctx)
		}
		userID, derr := idcodec.Decode(idcodec.PrefixUser, userEnc)
		if derr != nil {
			return next(ctx)
		}
		endpoint := ctx.Request().Method + " " + ctx.Request().URL.Path

		// Atomically elect one first executor. A second replica must not pass a
		// cache miss while the first handler is still producing side effects.
		rec, claim, err := g.store.Begin(ctx, userID, endpoint, clientKey)
		if errors.Is(err, idempotency.ErrInProgress) {
			return apierr.New(apierr.RequestInProgress, "request with this Idempotency-Key is still in progress")
		}
		if err != nil && !errors.Is(err, idempotency.ErrNotFound) {
			return apierr.New(apierr.InternalError, "idempotency store unavailable").WithCause(err)
		}
		if rec != nil {
			w := ctx.Response()
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Idempotent-Replay", "true")
			w.WriteHeader(rec.Status)
			_, _ = w.Write(rec.Body)
			return nil
		}

		// Miss: capture response, run handler, persist on success.
		capture := &capturingResponseWriter{ResponseWriter: ctx.Response(), status: http.StatusOK}
		originalW := ctx.Response()
		defer swapResponseWriter(ctx, originalW)
		swapResponseWriter(ctx, capture)

		if err := next(ctx); err != nil {
			_ = g.store.Abort(ctx, claim)
			return err
		}
		body := capture.buf.Bytes()
		if len(body) > 0 && capture.status < 500 {
			if err := g.store.Complete(ctx, claim, capture.status, json.RawMessage(body)); err != nil {
				return apierr.New(apierr.InternalError, "persist idempotent response").WithCause(err)
			}
		} else {
			_ = g.store.Abort(ctx, claim)
		}
		return capture.Flush()
	}
}

// capturingResponseWriter buffers response bytes until the replay record is
// durable, then Flush publishes them to the underlying writer.
type capturingResponseWriter struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (w *capturingResponseWriter) WriteHeader(code int) {
	w.status = code
}

func (w *capturingResponseWriter) Write(p []byte) (int, error) {
	return w.buf.Write(p)
}

// Flush publishes the captured response only after the idempotency completion
// record is durable. This avoids returning a successful mutation whose replay
// claim was lost before Redis acknowledged it.
func (w *capturingResponseWriter) Flush() error {
	w.ResponseWriter.WriteHeader(w.status)
	_, err := w.ResponseWriter.Write(w.buf.Bytes())
	return err
}

// swapResponseWriter replaces the http.ResponseWriter on a HTTP context.
// HTTP context exposes Reset(w, r) to rebind the transport; we call it with the
// existing request so downstream handlers see our capturing wrapper.
func swapResponseWriter(ctx transporthttp.Context, w http.ResponseWriter) {
	ctx.Reset(w, ctx.Request())
}
