package service

import (
	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type PlatformService struct {
	identity *biz.IdentityUsecase
	platform *biz.PlatformUsecase
}

func NewPlatformService(identity *biz.IdentityUsecase, platform *biz.PlatformUsecase) *PlatformService {
	return &PlatformService{identity: identity, platform: platform}
}

func (s *PlatformService) Context(ctx transporthttp.Context) error {
	userID, err := userIDFromCtx(ctx)
	if err != nil {
		return fail(ctx, err)
	}
	identity, err := s.identity.Resolve(ctx, userID)
	if err != nil {
		return fail(ctx, err)
	}
	return success(ctx, map[string]any{
		"user_id":  idcodec.Encode(idcodec.PrefixUser, identity.UserID),
		"role":     identity.Role,
		"is_admin": identity.IsAdmin(),
	})
}
