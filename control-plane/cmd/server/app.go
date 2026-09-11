package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/server"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// App owns the HTTP listeners lifecycle.
type App struct {
	logger  log.Logger
	servers []*transporthttp.Server
}

func newApp(logger log.Logger, servers *server.HTTPServers) *App {
	app := &App{logger: logger, servers: appHTTPServers(servers)}
	return app
}

func appHTTPServers(servers *server.HTTPServers) []*transporthttp.Server {
	result := make([]*transporthttp.Server, 0, 3)
	if servers == nil {
		return result
	}
	for _, srv := range []*transporthttp.Server{servers.Public, servers.Internal} {
		if srv != nil {
			result = append(result, srv)
		}
	}
	return result
}

// Run serves HTTP requests and closes listeners during graceful shutdown.
func (a *App) Run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, len(a.servers))
	listeners := make([]net.Listener, 0, len(a.servers))
	for _, srv := range a.servers {
		listener, err := srv.Listen()
		if err != nil {
			for _, opened := range listeners {
				_ = opened.Close()
			}
			return err
		}
		listeners = append(listeners, listener)
	}
	for i, srv := range a.servers {
		srv := srv
		listener := listeners[i]
		go func() {
			if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errCh <- err
			}
		}()
	}
	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-errCh:
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for i := len(a.servers) - 1; i >= 0; i-- {
		if err := a.servers[i].Stop(shutdownCtx); err != nil && runErr == nil {
			runErr = err
		}
	}
	return runErr
}
