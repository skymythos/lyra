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

// App owns the HTTP listeners and background-worker lifecycle.
type App struct {
	logger  log.Logger
	servers []*transporthttp.Server
	tasks   *server.BackgroundTasks
}

func newApp(logger log.Logger, servers *server.HTTPServers, tasks *server.BackgroundTasks) *App {
	app := &App{logger: logger, tasks: tasks, servers: appHTTPServers(servers)}
	return app
}

func appHTTPServers(servers *server.HTTPServers) []*transporthttp.Server {
	result := make([]*transporthttp.Server, 0, 3)
	if servers == nil {
		return result
	}
	for _, srv := range []*transporthttp.Server{servers.Public, servers.Internal, servers.StripeWebhook} {
		if srv != nil {
			result = append(result, srv)
		}
	}
	return result
}

// Run starts workers before listeners and shuts everything down in reverse ownership order.
func (a *App) Run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if a.tasks != nil {
		if err := a.tasks.Start(ctx); err != nil {
			return err
		}
	}
	errCh := make(chan error, len(a.servers))
	listeners := make([]net.Listener, 0, len(a.servers))
	for _, srv := range a.servers {
		listener, err := srv.Listen()
		if err != nil {
			for _, opened := range listeners {
				_ = opened.Close()
			}
			if a.tasks != nil {
				_ = a.tasks.Stop(context.Background())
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
	if a.tasks != nil {
		if err := a.tasks.Stop(shutdownCtx); err != nil && runErr == nil {
			runErr = err
		}
	}
	return runErr
}
