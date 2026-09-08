package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	"github.com/go-kratos/kratos/v2/log"
	kratoshttp "github.com/go-kratos/kratos/v2/transport/http"
)

func TestStripeWebhookServerExposesOnlyWebhookRoute(t *testing.T) {
	paymentSvc := service.NewPaymentService(nil, nil, live.New(nil), log.DefaultLogger)
	srv := NewStripeWebhookHTTPServer(&conf.Server{
		StripeWebhookHTTP: &conf.HTTP{Addr: "127.0.0.1:18890"},
	}, paymentSvc, log.DefaultLogger)
	if srv == nil {
		t.Fatal("Stripe webhook server is nil")
	}

	var routes []string
	if err := srv.WalkRoute(func(info kratoshttp.RouteInfo) error {
		routes = append(routes, info.Method+" "+info.Path)
		return nil
	}); err != nil {
		t.Fatalf("WalkRoute() error = %v", err)
	}
	if got, want := strings.Join(routes, ","), "GET /healthz,POST /inner/api/v1/payment/webhooks/stripe"; got != want {
		t.Fatalf("Stripe webhook routes = %q, want %q", got, want)
	}

	health := httptest.NewRecorder()
	srv.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if health.Code != http.StatusOK || health.Body.String() != "{\"status\":\"ok\"}" {
		t.Fatalf("health status = %d body=%q, want 200 status ok", health.Code, health.Body.String())
	}

	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/payment/webhooks/stripe", strings.NewReader(`{"object":"event"}`))
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("webhook status = %d, want %d; body=%s", res.Code, http.StatusServiceUnavailable, res.Body.String())
	}

	res = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/inner/api/v1/admin/system_configs/list", nil)
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusNotFound {
		t.Fatalf("admin route status = %d, want %d", res.Code, http.StatusNotFound)
	}
}

func TestStripeWebhookServerIsDisabledWhenDedicatedAddressMissing(t *testing.T) {
	paymentSvc := service.NewPaymentService(nil, nil, live.New(nil), log.DefaultLogger)
	if srv := NewStripeWebhookHTTPServer(&conf.Server{
		StripeWebhookHTTP: &conf.HTTP{},
	}, paymentSvc, log.DefaultLogger); srv != nil {
		t.Fatal("Stripe webhook server is enabled without a dedicated address")
	}
}

func TestInternalHTTPServerDoesNotExposeStripeWebhookRoute(t *testing.T) {
	paymentSvc := service.NewPaymentService(nil, nil, live.New(nil), log.DefaultLogger)
	srv := newInternalHTTPServerForStripeRouteTest(
		&conf.Server{
			InternalHTTP:      &conf.HTTP{},
			StripeWebhookHTTP: &conf.HTTP{Addr: "127.0.0.1:18890"},
		},
		paymentSvc,
	)
	if srv == nil {
		t.Fatal("Internal HTTP server is nil")
	}

	if err := srv.WalkRoute(func(info kratoshttp.RouteInfo) error {
		if info.Method == http.MethodPost && info.Path == "/inner/api/v1/payment/webhooks/stripe" {
			t.Fatalf("internal listener still exposes Stripe webhook route")
		}
		return nil
	}); err != nil {
		t.Fatalf("WalkRoute() error = %v", err)
	}

	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/payment/webhooks/stripe", strings.NewReader(`{"object":"event"}`))
	srv.ServeHTTP(res, req)
	if res.Code != http.StatusNotFound {
		t.Fatalf("webhook status = %d, want %d; body=%s", res.Code, http.StatusNotFound, res.Body.String())
	}
}

func TestStripeWebhookFallsBackToInternalListenerWhenDedicatedAddressMissing(t *testing.T) {
	for _, stripeHTTP := range []*conf.HTTP{nil, {}, {Addr: "   "}} {
		paymentSvc := service.NewPaymentService(nil, nil, live.New(nil), log.DefaultLogger)
		serverConf := &conf.Server{
			InternalHTTP:      &conf.HTTP{},
			StripeWebhookHTTP: stripeHTTP,
		}
		if dedicated := NewStripeWebhookHTTPServer(serverConf, paymentSvc, log.DefaultLogger); dedicated != nil {
			t.Fatalf("Stripe HTTP config %#v created a dedicated listener", stripeHTTP)
		}
		internal := newInternalHTTPServerForStripeRouteTest(serverConf, paymentSvc)
		if internal == nil {
			t.Fatal("Internal HTTP server is nil")
		}

		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/payment/webhooks/stripe", strings.NewReader(`{"object":"event"}`))
		internal.ServeHTTP(res, req)
		if res.Code != http.StatusServiceUnavailable {
			t.Fatalf("Stripe HTTP config %#v returned %d, want %d; body=%s", stripeHTTP, res.Code, http.StatusServiceUnavailable, res.Body.String())
		}
	}
}

func newInternalHTTPServerForStripeRouteTest(serverConf *conf.Server, paymentSvc *service.PaymentService) *kratoshttp.Server {
	return NewInternalHTTPServer(
		serverConf,
		nil, // authConf
		nil, // dataConf
		nil, // metrics
		nil, // gatewaySvc
		nil, // enterpriseSvc
		nil, // workspaceSvc
		nil, // apiKeySvc
		nil, // billingSvc
		nil, // discountSvc
		nil, // providerUpstreamSvc
		nil, // apikeyHydrateSvc
		nil, // modelToolBindingSvc
		nil, // systemConfigSvc
		nil, // chatSvc
		nil, // notificationSvc
		nil, // announcementSvc
		nil, // newsSvc
		nil, // legalDocumentSvc
		nil, // legalNotificationSvc
		paymentSvc,
		log.DefaultLogger,
	)
}
