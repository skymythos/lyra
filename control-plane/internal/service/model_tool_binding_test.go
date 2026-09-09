package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type modelToolBindingServiceRepo struct{ enabled bool }

func (*modelToolBindingServiceRepo) List(context.Context) ([]biz.ModelToolBinding, error) {
	return nil, nil
}
func (r *modelToolBindingServiceRepo) IsEnabled(context.Context, string, string) (bool, error) {
	return r.enabled, nil
}
func (r *modelToolBindingServiceRepo) SetEnabled(_ context.Context, _, _ string, enabled bool) error {
	r.enabled = enabled
	return nil
}

type modelToolBindingServiceCatalog struct{ model *biz.CatalogModel }

func (c *modelToolBindingServiceCatalog) List(context.Context, biz.ModelFilter) ([]*biz.CatalogModel, error) {
	return []*biz.CatalogModel{c.model}, nil
}
func (c *modelToolBindingServiceCatalog) Get(context.Context, string) (*biz.CatalogModel, error) {
	return c.model, nil
}
func (*modelToolBindingServiceCatalog) Top(context.Context, string, int) ([]*biz.CatalogModel, error) {
	return nil, nil
}

type modelToolBindingServiceCache struct{}

func (*modelToolBindingServiceCache) OnAPIKeyChange(context.Context, int64)         {}
func (*modelToolBindingServiceCache) OnWorkspaceChange(context.Context, int64)      {}
func (*modelToolBindingServiceCache) RefreshWorkspace(context.Context, int64) error { return nil }
func (*modelToolBindingServiceCache) HydrateBySecretHash(context.Context, string) (int64, bool, error) {
	return 0, false, nil
}
func (*modelToolBindingServiceCache) DeleteByHashes(context.Context, int64, []string) {}
func (*modelToolBindingServiceCache) HydrateAll(context.Context) (int, error)         { return 1, nil }

func TestModelToolBindingServiceAdminContract(t *testing.T) {
	repo := &modelToolBindingServiceRepo{}
	model := &biz.CatalogModel{
		Slug: "gpt-bound", Family: "OpenAI", Status: "live",
		APIProtocols:   []string{biz.APIProtocolOpenAIChatCompletions},
		ModalityOutput: []string{"text"}, BillingUnit: "per_1m_tokens",
	}
	uc := biz.NewModelToolBindingUsecase(repo, &modelToolBindingServiceCatalog{model: model}, &modelToolBindingServiceCache{})
	svc := NewModelToolBindingService(uc)
	srv := transporthttp.NewServer()
	route := srv.Route("/inner/api/v1/admin/model_tool_bindings")
	route.POST("/list", svc.List)
	route.POST("/set", svc.Set)

	list := postModelToolBinding(t, srv, "/list", `{}`)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"enabled":false`) {
		t.Fatalf("list status=%d body=%s", list.Code, list.Body.String())
	}
	set := postModelToolBinding(t, srv, "/set", `{"model_slug":"gpt-bound","tool_type":"web_search","enabled":true}`)
	if set.Code != http.StatusOK || !strings.Contains(set.Body.String(), `"enabled":true`) {
		t.Fatalf("set status=%d body=%s", set.Code, set.Body.String())
	}
}

func postModelToolBinding(t *testing.T, srv *transporthttp.Server, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/admin/model_tool_bindings"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)
	return res
}
