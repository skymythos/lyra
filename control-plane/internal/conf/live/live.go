// Package live holds runtime-mutable platform configuration.
package live

import (
	"strings"
	"sync/atomic"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
)

// Snapshot is an immutable value-copy of every runtime-mutable sub-tree.
// Generation increments on each Swap so dependent caches can invalidate cheaply.
type Snapshot struct {
	Generation int64
	LLMGateway conf.LLMGateway
	// GatewayInternalBaseURL is the runtime-mutable Platform -> tclaw-gateway
	// origin. Callback credentials and stream timeouts remain bootstrap-owned.
	GatewayInternalBaseURL string
	ModelCatalog           conf.ModelCatalog
	Chat                   conf.Chat
	LoginAllowlist         conf.LoginAllowlist
	WebSecurity            conf.WebSecurity
}

// Live is the atomic snapshot holder. Read via Snapshot(); write via Swap().
// Safe for concurrent use.
type Live struct {
	p atomic.Pointer[Snapshot]
}

// New builds a Live seeded with initial (may be nil → empty Snapshot).
func New(initial *Snapshot) *Live {
	l := &Live{}
	if initial == nil {
		initial = &Snapshot{}
	}
	l.p.Store(initial)
	return l
}

// Snapshot returns the current snapshot. Never nil after New().
func (l *Live) Snapshot() *Snapshot {
	if l == nil {
		return &Snapshot{}
	}
	return l.p.Load()
}

// Swap atomically replaces the snapshot; generation on next is prior+1.
// Returns the new generation.
func (l *Live) Swap(next *Snapshot) int64 {
	if l == nil || next == nil {
		return 0
	}
	prev := l.p.Load()
	if prev != nil {
		next.Generation = prev.Generation + 1
	} else if next.Generation == 0 {
		next.Generation = 1
	}
	l.p.Store(next)
	return next.Generation
}

// SnapshotFromBootstrap builds an initial Snapshot from bootstrap defaults
// (values from configs/config.yaml + env). Used at process boot before the
// DB-sourced overlay is merged in.
func SnapshotFromBootstrap(b *conf.Bootstrap) *Snapshot {
	s := &Snapshot{Generation: 1}
	if b == nil {
		return s
	}
	if b.Data != nil && b.Data.LLMGateway != nil {
		s.LLMGateway = *b.Data.LLMGateway
	}
	if b.Data != nil && b.Data.GatewayInternal != nil {
		s.GatewayInternalBaseURL = b.Data.GatewayInternal.BaseURL
	}
	if b.Data != nil && b.Data.ModelCatalog != nil {
		s.ModelCatalog = *b.Data.ModelCatalog
	}
	if b.Server != nil && b.Server.PublicHTTP != nil {
		for _, origin := range strings.Split(b.Server.PublicHTTP.CORSAllowedOrigins, ",") {
			if origin = strings.TrimSpace(origin); origin != "" {
				s.WebSecurity.AllowedOrigins = append(s.WebSecurity.AllowedOrigins, origin)
			}
		}
	}
	return s
}
