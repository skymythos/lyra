package data

import (
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idempotency"
)

// NewIdempotencyStore builds the Redis-backed §0.6 idempotency store.
func NewIdempotencyStore(data *Data) *idempotency.Store {
	return idempotency.NewStore(data.rdb)
}
