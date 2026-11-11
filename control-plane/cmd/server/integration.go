package main

import (
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/data"
	"github.com/apigo-labs/gateway-control-plane/internal/server"
	"github.com/apigo-labs/gateway-control-plane/internal/service"
)

// composeIntegration is optional and performs no provisioning during startup.
func composeIntegration(d *data.Data, cache *data.APIKeyCacheWriter, auth *biz.AuthUsecase) (server.HTTPServersOption, error) {
	config, err := conf.LoadIntegration()
	if err != nil {
		return nil, err
	}
	repo := data.NewIntegrationRepo(d, cache)
	uc := biz.NewIntegrationUsecase(repo, config)
	oidc := biz.NewOIDCUsecase(config, repo, uc, auth)
	return server.WithIntegration(service.NewIntegrationService(uc, oidc, config)), nil
}
