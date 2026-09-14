package server

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

func TestPublicServerUsesAdministratorAccountProvisioningRoutes(t *testing.T) {
	bootstrap := &conf.Bootstrap{Server: &conf.Server{PublicHTTP: &conf.HTTP{}}}
	srv := NewPublicHTTPServer(
		bootstrap.Server, live.New(live.SnapshotFromBootstrap(bootstrap)), &conf.Auth{},
		nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil,
		service.NewIdempotencyGate(nil), log.DefaultLogger)
	routes := map[string]bool{}
	if err := srv.WalkRoute(func(info transporthttp.RouteInfo) error {
		routes[info.Method+" "+info.Path] = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{
		"POST /api/v1/auth/register",
		"POST /api/v1/auth/register/send_code",
		"POST /api/v1/member/accept_invite",
		"POST /api/v1/member/invite",
		"POST /api/v1/member/resend_invite",
		"POST /api/v1/auth/password/forgot",
		"POST /api/v1/auth/password/reset",
		"POST /api/v1/account/close",
		"POST /api/v1/account/oauth/link/start",
		"POST /api/v1/account/mfa/enroll/start",
	} {
		if routes[route] {
			t.Fatalf("disabled account-creation bypass is still registered: %s", route)
		}
	}
	for _, route := range []string{
		"GET /api/v1/auth/bootstrap/status",
		"POST /api/v1/auth/bootstrap",
		"POST /api/v1/auth/login",
		"POST /api/v1/member/create",
		"POST /api/v1/account/password/change",
		"GET /api/v1/account/me",
		"POST /api/v1/account/update",
	} {
		if !routes[route] {
			t.Fatalf("required account route is missing: %s", route)
		}
	}
}
