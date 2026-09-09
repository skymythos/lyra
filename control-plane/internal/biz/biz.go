package biz

import (
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
)

// newID returns a fresh snowflake ID for a new aggregate row.
func newID() int64 { return idcodec.New() }
