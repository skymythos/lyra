package data

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	jwtv5 "github.com/golang-jwt/jwt/v5"
)

// inviteTokenSigner mints and parses the signed invite JWT (§3.6). The token
// carries member_id + workspace_id and a short TTL. HS256 with the platform's
// jwt secret; the token prefix "inv_" distinguishes it from access tokens.
type inviteTokenSigner struct {
	secret []byte
}

// NewInviteTokenSigner builds the invite-token signer using the platform's
// JWT secret from conf.Auth.
func NewInviteTokenSigner(authConf *conf.Auth) biz.InviteTokenSigner {
	sec := ""
	if authConf != nil {
		sec = authConf.JWTSecret
	}
	return &inviteTokenSigner{secret: []byte(sec)}
}

type inviteClaims struct {
	MemberID    int64 `json:"m"`
	WorkspaceID int64 `json:"w"`
	jwtv5.RegisteredClaims
}

const invitePrefix = "inv_"

func (s *inviteTokenSigner) Sign(memberID, workspaceID int64, expiresAt time.Time) (string, error) {
	if len(s.secret) == 0 {
		return "", errors.New("invite signer: empty secret")
	}
	claims := &inviteClaims{
		MemberID:    memberID,
		WorkspaceID: workspaceID,
		RegisteredClaims: jwtv5.RegisteredClaims{
			ExpiresAt: jwtv5.NewNumericDate(expiresAt),
			IssuedAt:  jwtv5.NewNumericDate(time.Now()),
			Subject:   strconv.FormatInt(memberID, 10),
		},
	}
	token := jwtv5.NewWithClaims(jwtv5.SigningMethodHS256, claims)
	signed, err := token.SignedString(s.secret)
	if err != nil {
		return "", err
	}
	return invitePrefix + signed, nil
}

func (s *inviteTokenSigner) Parse(token string) (int64, int64, error) {
	if len(s.secret) == 0 {
		return 0, 0, errors.New("invite signer: empty secret")
	}
	if len(token) <= len(invitePrefix) || token[:len(invitePrefix)] != invitePrefix {
		return 0, 0, fmt.Errorf("invite: bad prefix")
	}
	raw := token[len(invitePrefix):]
	parsed, err := jwtv5.ParseWithClaims(raw, &inviteClaims{}, func(t *jwtv5.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwtv5.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("invite: unexpected signing method")
		}
		return s.secret, nil
	})
	if err != nil {
		return 0, 0, err
	}
	c, ok := parsed.Claims.(*inviteClaims)
	if !ok || !parsed.Valid {
		return 0, 0, fmt.Errorf("invite: invalid claims")
	}
	return c.MemberID, c.WorkspaceID, nil
}

// --- InviteMailer ---------------------------------------------------------
// Platform publishes encrypted invite intents through mail_outbox.go;
// tclaw-admin owns rendering and every external transport.
