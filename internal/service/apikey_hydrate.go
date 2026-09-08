package service

import (
	"net/http"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

// APIKeyHydrateService exposes the internal cold-start fallback:
// POST /inner/api/v1/apikey/hydrate — resolves an apikey by sha256(sk) and
// writes its :cfg + by_hash to Redis. Called by tclaw-gateway on cache miss
// (Discussion #36 §4 hydrate + Q5).
type APIKeyHydrateService struct {
	writer biz.APIKeyCacheWriter
}

// NewAPIKeyHydrateService constructs the hydrate service.
func NewAPIKeyHydrateService(writer biz.APIKeyCacheWriter) *APIKeyHydrateService {
	return &APIKeyHydrateService{writer: writer}
}

type apikeyHydrateRequest struct {
	APIKeySHA256 string `json:"apikey_sha256"`
}

// Hydrate handles POST /inner/api/v1/apikey/hydrate.
// Returns HTTP 404 when the sha256 is unknown so tclaw-gateway can
// distinguish "key doesn't exist" from a transient platform error.
func (s *APIKeyHydrateService) Hydrate(ctx transporthttp.Context) error {
	var req apikeyHydrateRequest
	if err := bindJSON(ctx, &req); err != nil {
		return fail(ctx, err)
	}
	if req.APIKeySHA256 == "" {
		return fail(ctx, apierr.New(apierr.ValidationFailed, "apikey_sha256 is required"))
	}
	id, ok, err := s.writer.HydrateBySecretHash(ctx, req.APIKeySHA256)
	if err != nil {
		return fail(ctx, apierr.New(apierr.InternalError, "hydrate failed").WithCause(err))
	}
	if !ok {
		return ctx.Result(http.StatusNotFound, map[string]any{
			"code":    apierr.KeyNotFound,
			"message": "apikey not found",
		})
	}
	return success(ctx, map[string]any{"apikey_id": id, "hydrated": true})
}
