// Package live holds the runtime-mutable slice of platform configuration
// (Stripe / Mail / OAuth / LLMGateway / ModelCatalog / Chat / BillingExportS3 /
// LoginAllowlist / AuthRateLimits / WebSecurity). Bootstrap layer
// (server addrs, PG DSN, Redis addr, log, JWT secret, internal API token)
// stays in env/yaml and is NOT part of this snapshot.
//
// A single *Live instance is shared by explicit application composition; adapters (Stripe client factory, mailer,
// oauth client wrapper, etc.) read Snapshot() on each call so that a call to
// Swap() from the /admin/system_configs/reload endpoint takes effect
// immediately, without a process restart.
package live

import (
	"strings"
	"sync/atomic"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
)

// Snapshot is an immutable value-copy of every runtime-mutable sub-tree.
// Generation increments on each Swap so caches (e.g. StripeClientFactory)
// can invalidate cheaply.
type Snapshot struct {
	Generation int64
	Stripe     conf.Stripe
	Mail       conf.Mail
	OAuth      conf.OAuth
	LLMGateway conf.LLMGateway
	// GatewayInternalBaseURL is the runtime-mutable Platform -> tclaw-gateway
	// origin. Callback credentials and stream timeouts remain bootstrap-owned.
	GatewayInternalBaseURL string
	ModelCatalog           conf.ModelCatalog
	Chat                   conf.Chat
	BillingExportS3        conf.BillingExportS3
	LoginAllowlist         conf.LoginAllowlist
	AuthRateLimits         conf.AuthRateLimits
	WebSecurity            conf.WebSecurity
	// AuthRateLimitsVersion is the shared PostgreSQL row version. It is part of
	// auth limiter bucket namespaces so every saved policy starts a fresh,
	// replica-consistent window without coupling to local snapshot generation.
	AuthRateLimitsVersion int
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
		initial = &Snapshot{AuthRateLimits: conf.DefaultAuthRateLimits()}
	} else if initial.AuthRateLimits.RegisterCode.EmailLimit < 1 ||
		initial.AuthRateLimits.RegisterCode.IPLimit < 1 ||
		initial.AuthRateLimits.RegisterCode.WindowSeconds < 1 {
		initial.AuthRateLimits = conf.DefaultAuthRateLimits()
	}
	initial.AuthRateLimits = conf.NormalizeAuthRateLimits(initial.AuthRateLimits)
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
	s := &Snapshot{Generation: 1, AuthRateLimits: conf.DefaultAuthRateLimits()}
	if b == nil {
		return s
	}
	if b.Stripe != nil {
		s.Stripe = *b.Stripe
	}
	if b.Mail != nil {
		s.Mail = *b.Mail
	}
	if b.Auth != nil && b.Auth.OAuth != nil {
		s.OAuth = *b.Auth.OAuth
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
