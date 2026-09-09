package biz

import (
	"strings"

	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// LoginAccessPolicy reads the current immutable live snapshot on every
// authentication attempt so system-config reloads take effect immediately.
type LoginAccessPolicy struct {
	live *live.Live
}

func NewLoginAccessPolicy(l *live.Live) *LoginAccessPolicy {
	return &LoginAccessPolicy{live: l}
}

// AssertAllowed permits everyone when the list is empty. Otherwise it performs
// an exact comparison after the same email normalization used by accounts.
func (p *LoginAccessPolicy) AssertAllowed(email string) error {
	if p == nil || p.live == nil {
		return nil
	}
	configured := p.live.Snapshot().LoginAllowlist.Emails
	if len(configured) == 0 {
		return nil
	}
	email = NormalizeEmail(email)
	for _, candidate := range configured {
		if NormalizeEmail(candidate) == email {
			return nil
		}
	}
	return apierr.New(apierr.PermissionDenied, "login is not available for this email")
}

func normalizeLoginAllowlist(emails []string) []string {
	seen := make(map[string]struct{}, len(emails))
	normalized := make([]string, 0, len(emails))
	for _, email := range emails {
		email = NormalizeEmail(email)
		if email == "" {
			continue
		}
		if _, exists := seen[email]; exists {
			continue
		}
		seen[email] = struct{}{}
		normalized = append(normalized, strings.ToLower(email))
	}
	return normalized
}
