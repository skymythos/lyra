package service

import (
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

func analyticsScopeFromQuery(get func(string) string) (biz.AnalyticsScopeInput, error) {
	scope := biz.AnalyticsScopeInput{Scope: get("scope")}
	if encoded := get("user_id"); encoded != "" {
		id, err := idcodec.Decode(idcodec.PrefixUser, encoded)
		if err != nil {
			return biz.AnalyticsScopeInput{}, apierr.New(apierr.ValidationFailed, "invalid user_id")
		}
		scope.UserID = &id
	}
	return scope, nil
}
