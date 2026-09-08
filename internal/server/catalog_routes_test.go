package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/service"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type catalogRouteRepo struct{}

func (catalogRouteRepo) List(context.Context, biz.ModelFilter) ([]*biz.CatalogModel, error) {
	return []*biz.CatalogModel{{Slug: "claude-test", Family: "Anthropic", Status: "live"}}, nil
}
func (catalogRouteRepo) Get(context.Context, string) (*biz.CatalogModel, error) {
	return &biz.CatalogModel{Slug: "claude-test", Family: "Anthropic", Status: "live"}, nil
}
func (catalogRouteRepo) Top(context.Context, string, int) ([]*biz.CatalogModel, error) {
	return nil, nil
}

func TestCatalogRoutesExposeFamiliesAndRetireVendors(t *testing.T) {
	uc := biz.NewCatalogUsecase(catalogRouteRepo{}, nil, log.DefaultLogger)
	svc := service.NewCatalogService(uc, nil, nil, nil, nil, nil, nil)
	srv := transporthttp.NewServer()
	route := srv.Route("/api/v1")
	registerPublicCatalogRoutes(route, route, svc)

	for _, tc := range []struct {
		path string
		want int
	}{
		{path: "/api/v1/models/summary", want: http.StatusOK},
		{path: "/api/v1/models/families", want: http.StatusOK},
		{path: "/api/v1/models/performance?slug=claude-test", want: http.StatusOK},
		{path: "/api/v1/models/performance/summary?slug=claude-test&range=7d", want: http.StatusOK},
		{path: "/api/v1/models/performance/tokens?slug=claude-test&range=7d", want: http.StatusOK},
		{path: "/api/v1/models/performance/trends?slug=claude-test&range=7d", want: http.StatusOK},
		{path: "/api/v1/models/vendors", want: http.StatusNotFound},
	} {
		res := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		srv.ServeHTTP(res, req)
		if res.Code != tc.want {
			t.Fatalf("%s status = %d, want %d; body=%s", tc.path, res.Code, tc.want, res.Body.String())
		}
		if tc.path == "/api/v1/models/families" {
			if !strings.Contains(res.Body.String(), `"family":"Anthropic"`) {
				t.Fatalf("families response missing canonical family: %s", res.Body.String())
			}
			if strings.Contains(res.Body.String(), `"vendor"`) {
				t.Fatalf("families response still exposes vendor: %s", res.Body.String())
			}
		}
	}
}
