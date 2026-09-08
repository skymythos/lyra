package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type systemConfigWebSearchRepo struct {
	row *biz.SystemConfig
}

func (r *systemConfigWebSearchRepo) Get(_ context.Context, key string) (*biz.SystemConfig, error) {
	if r.row == nil || r.row.Key != key {
		return nil, nil
	}
	copy := *r.row
	copy.Value = append(json.RawMessage(nil), r.row.Value...)
	return &copy, nil
}

func (r *systemConfigWebSearchRepo) List(context.Context) ([]biz.SystemConfig, error) {
	if r.row == nil {
		return nil, nil
	}
	return []biz.SystemConfig{*r.row}, nil
}

func (r *systemConfigWebSearchRepo) Upsert(_ context.Context, key string, value json.RawMessage, _ *int64) error {
	r.row = &biz.SystemConfig{Key: key, Value: append(json.RawMessage(nil), value...)}
	return nil
}

type systemConfigWebSearchProjector struct {
	calls    int
	registry biz.WebSearchRegistry
}

func (p *systemConfigWebSearchProjector) ProjectWebSearchRegistry(_ context.Context, registry biz.WebSearchRegistry) (int64, error) {
	p.calls++
	p.registry = registry
	return int64(p.calls), nil
}

func TestSystemConfigSetImmediatelyProjectsWebSearchRegistry(t *testing.T) {
	repo := &systemConfigWebSearchRepo{}
	crypt := configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	projector := &systemConfigWebSearchProjector{}
	systemUC := biz.NewSystemConfigUsecase(repo, crypt, live.New(nil), nil, nil, log.DefaultLogger)
	registryUC := biz.NewWebSearchRegistryUsecase(repo, crypt, projector)
	svc := NewSystemConfigService(systemUC, registryUC, nil)
	srv := transporthttp.NewServer()
	srv.Route("/inner/api/v1/admin/system_configs").POST("/set", svc.Set)

	body := `{"key":"web_search","value":{"schema_version":2,"providers":{` +
		`"firecrawl":{"enabled":true,"base_url":"https://api.firecrawl.dev","api_key":"fire-secret","timeout_ms":10000,"priority":10},` +
		`"exa":{"enabled":false,"base_url":"https://api.exa.ai","api_key":"exa-secret","timeout_ms":11000,"priority":20},` +
		`"perplexity":{"enabled":true,"base_url":"https://api.perplexity.ai","api_key":"perplexity-secret","timeout_ms":12000,"priority":30},` +
		`"aliyun_websearch":{"enabled":true,"base_url":"https://cloud-iqs.aliyuncs.com","api_key":"aliyun-secret","timeout_ms":13000,"priority":40,"engine_type":"LiteAdvanced"}` +
		`}}}`
	req := httptest.NewRequest(http.MethodPost, "/inner/api/v1/admin/system_configs/set", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)

	if res.Code != http.StatusOK || projector.calls != 1 {
		t.Fatalf("status=%d body=%s projection_calls=%d", res.Code, res.Body.String(), projector.calls)
	}
	providers := projector.registry.RuntimeProviders()
	if len(providers) != 3 || providers[0].Kind != biz.WebSearchProviderFirecrawl || providers[0].APIKey != "fire-secret" {
		t.Fatalf("projected providers=%#v", providers)
	}
	if providers[2].Kind != biz.WebSearchProviderAliyunWebSearch || providers[2].EngineType != "LiteAdvanced" {
		t.Fatalf("aliyun runtime provider=%#v", providers[2])
	}
	if repo.row == nil || strings.Contains(string(repo.row.Value), "fire-secret") || !strings.Contains(string(repo.row.Value), configcrypt.EncMarker) {
		t.Fatalf("stored value was not encrypted: %s", repo.row.Value)
	}
}
