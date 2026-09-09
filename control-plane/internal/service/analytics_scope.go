package service

import (
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

func analyticsScopeFromQuery(get func(string) string) (biz.AnalyticsScopeInput, error) {
	scope := biz.AnalyticsScopeInput{Scope: get("scope")}
	if encoded := get("member_id"); encoded != "" {
		id, err := idcodec.Decode(idcodec.PrefixMember, encoded)
		if err != nil {
			return biz.AnalyticsScopeInput{}, apierr.New(apierr.ValidationFailed, "invalid member_id")
		}
		scope.MemberID = &id
	}
	return scope, nil
}
