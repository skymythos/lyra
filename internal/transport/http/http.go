// Package http adapts the control plane's handler contract to Gin.
package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	nethttp "net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/gin-gonic/gin"
)

type FilterFunc func(nethttp.Handler) nethttp.Handler
type HandlerFunc func(Context) error
type RouteInfo struct{ Path, Method string }
type ServerOption func(*Server)

type Server struct {
	*nethttp.Server
	Engine  *gin.Engine
	network string
	address string
	timeout time.Duration
	filters []FilterFunc
	routes  []RouteInfo
	logger  log.Logger
}

func NewServer(opts ...ServerOption) *Server {
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	s := &Server{Engine: engine, network: "tcp", address: ":0", timeout: time.Second, logger: log.GetLogger()}
	for _, opt := range opts {
		opt(s)
	}
	engine.Use(func(c *gin.Context) {
		started := time.Now()
		c.Next()
		_ = s.logger.Log(log.LevelInfo, "msg", "http_request", "method", c.Request.Method, "path", c.Request.URL.Path, "status", c.Writer.Status(), "duration_ms", time.Since(started).Milliseconds())
	})
	engine.Use(gin.CustomRecovery(func(c *gin.Context, recovered any) {
		_ = s.logger.Log(log.LevelError, "msg", "http_request_panic", "panic", recovered)
		c.AbortWithStatusJSON(nethttp.StatusInternalServerError, gin.H{"code": nethttp.StatusInternalServerError, "message": "internal server error", "data": nil})
	}))
	var handler nethttp.Handler = chain(s.filters...)(engine)
	if s.timeout > 0 {
		next := handler
		handler = nethttp.HandlerFunc(func(w nethttp.ResponseWriter, req *nethttp.Request) {
			ctx, cancel := context.WithTimeout(req.Context(), s.timeout)
			defer cancel()
			next.ServeHTTP(w, req.WithContext(ctx))
		})
	}
	s.Server = &nethttp.Server{Addr: s.address, Handler: handler}
	return s
}
func Network(v string) ServerOption        { return func(s *Server) { s.network = v } }
func Address(v string) ServerOption        { return func(s *Server) { s.address = v } }
func Timeout(v time.Duration) ServerOption { return func(s *Server) { s.timeout = v } }
func Filter(v ...FilterFunc) ServerOption {
	return func(s *Server) { s.filters = append(s.filters, v...) }
}
func Logger(v log.Logger) ServerOption {
	return func(s *Server) {
		if v != nil {
			s.logger = v
		}
	}
}
func NotFoundHandler(h nethttp.Handler) ServerOption {
	return func(s *Server) { s.Engine.NoRoute(gin.WrapH(h)) }
}
func (s *Server) Route(prefix string, filters ...FilterFunc) *Router {
	return &Router{prefix: prefix, server: s, filters: filters}
}
func (s *Server) ServeHTTP(w nethttp.ResponseWriter, r *nethttp.Request) { s.Handler.ServeHTTP(w, r) }
func (s *Server) WalkRoute(fn func(RouteInfo) error) error {
	for _, r := range s.routes {
		if err := fn(r); err != nil {
			return err
		}
	}
	return nil
}
func (s *Server) Start(context.Context) error {
	listener, err := s.Listen()
	if err != nil {
		return err
	}
	return s.Serve(listener)
}
func (s *Server) Listen() (net.Listener, error)  { return net.Listen(s.network, s.address) }
func (s *Server) Stop(ctx context.Context) error { return s.Shutdown(ctx) }

type Router struct {
	prefix  string
	server  *Server
	filters []FilterFunc
}

func (r *Router) Group(prefix string, filters ...FilterFunc) *Router {
	return &Router{prefix: path.Join(r.prefix, prefix), server: r.server, filters: append(append([]FilterFunc{}, r.filters...), filters...)}
}
func (r *Router) Handle(method, relative string, handler HandlerFunc, filters ...FilterFunc) {
	full := path.Join(r.prefix, relative)
	if full == "." {
		full = "/"
	}
	r.server.routes = append(r.server.routes, RouteInfo{Path: full, Method: method})
	base := nethttp.HandlerFunc(func(w nethttp.ResponseWriter, req *nethttp.Request) {
		ctx := &wrapper{req: req, res: w}
		if err := handler(ctx); err != nil && !ctx.wrote {
			_ = r.server.logger.Log(log.LevelError, "msg", "http_handler_failed", "method", req.Method, "path", req.URL.Path, "err", err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(nethttp.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": nethttp.StatusInternalServerError, "message": "internal server error", "data": nil})
		}
	})
	h := chain(append(append([]FilterFunc{}, r.filters...), filters...)...)(base)
	r.server.Engine.Handle(method, full, gin.WrapH(h))
}
func (r *Router) GET(p string, h HandlerFunc, f ...FilterFunc) {
	r.Handle(nethttp.MethodGet, p, h, f...)
}
func (r *Router) HEAD(p string, h HandlerFunc, f ...FilterFunc) {
	r.Handle(nethttp.MethodHead, p, h, f...)
}
func (r *Router) POST(p string, h HandlerFunc, f ...FilterFunc) {
	r.Handle(nethttp.MethodPost, p, h, f...)
}
func (r *Router) PUT(p string, h HandlerFunc, f ...FilterFunc) {
	r.Handle(nethttp.MethodPut, p, h, f...)
}
func (r *Router) PATCH(p string, h HandlerFunc, f ...FilterFunc) {
	r.Handle(nethttp.MethodPatch, p, h, f...)
}
func (r *Router) DELETE(p string, h HandlerFunc, f ...FilterFunc) {
	r.Handle(nethttp.MethodDelete, p, h, f...)
}
func chain(filters ...FilterFunc) FilterFunc {
	return func(final nethttp.Handler) nethttp.Handler {
		for i := len(filters) - 1; i >= 0; i-- {
			final = filters[i](final)
		}
		return final
	}
}

// GinMiddleware adapts an existing net/http filter to a Gin route group.
func GinMiddleware(filter FilterFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		called := false
		next := nethttp.HandlerFunc(func(w nethttp.ResponseWriter, req *nethttp.Request) {
			called = true
			c.Request = req
			c.Next()
		})
		filter(next).ServeHTTP(c.Writer, c.Request)
		if !called {
			c.Abort()
		}
	}
}

type Context interface {
	context.Context
	Query() url.Values
	Request() *nethttp.Request
	Response() nethttp.ResponseWriter
	Bind(any) error
	Result(int, any) error
	Blob(int, string, []byte) error
	Reset(nethttp.ResponseWriter, *nethttp.Request)
}
type wrapper struct {
	req   *nethttp.Request
	res   nethttp.ResponseWriter
	wrote bool
}

func (c *wrapper) Deadline() (time.Time, bool)      { return c.req.Context().Deadline() }
func (c *wrapper) Done() <-chan struct{}            { return c.req.Context().Done() }
func (c *wrapper) Err() error                       { return c.req.Context().Err() }
func (c *wrapper) Value(k any) any                  { return c.req.Context().Value(k) }
func (c *wrapper) Query() url.Values                { return c.req.URL.Query() }
func (c *wrapper) Request() *nethttp.Request        { return c.req }
func (c *wrapper) Response() nethttp.ResponseWriter { return c.res }
func (c *wrapper) Bind(v any) error {
	mediaType, _, err := mime.ParseMediaType(c.req.Header.Get("Content-Type"))
	if err != nil || (mediaType != "application/json" && !strings.HasSuffix(mediaType, "+json")) {
		return errors.New("unregistered request content type")
	}
	data, err := io.ReadAll(c.req.Body)
	if err != nil {
		return err
	}
	c.req.Body = io.NopCloser(bytes.NewReader(data))
	if len(data) == 0 {
		return nil
	}
	return json.Unmarshal(data, v)
}
func (c *wrapper) Result(code int, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.res.Header().Set("Content-Type", "application/json")
	c.res.WriteHeader(code)
	c.wrote = true
	_, err = c.res.Write(data)
	return err
}
func (c *wrapper) Blob(code int, ct string, b []byte) error {
	c.res.Header().Set("Content-Type", ct)
	c.res.WriteHeader(code)
	c.wrote = true
	_, e := c.res.Write(b)
	return e
}
func (c *wrapper) Reset(w nethttp.ResponseWriter, r *nethttp.Request) {
	c.res = w
	c.req = r
	c.wrote = false
}
