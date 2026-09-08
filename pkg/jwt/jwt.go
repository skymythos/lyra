package jwt

import (
	"fmt"
	"time"

	jwtv5 "github.com/golang-jwt/jwt/v5"
)

type Claims struct {
	UserID string `json:"sub"`
	OrgID  string `json:"org_id"`
	Role   string `json:"role"`
	Plan   string `json:"plan"`
	jwtv5.RegisteredClaims
}

// GenerateSessionAccessToken signs a short-lived access token bound to a
// persisted login session through the standard jti claim.
func GenerateSessionAccessToken(secret, userID, orgID, role, plan, sessionID string, ttl time.Duration) (string, int64, error) {
	if sessionID == "" {
		return "", 0, fmt.Errorf("session id is required")
	}
	if ttl <= 0 {
		return "", 0, fmt.Errorf("access token ttl must be positive")
	}
	return generateAccessToken(secret, userID, orgID, role, plan, sessionID, ttl)
}

func generateAccessToken(secret, userID, orgID, role, plan, sessionID string, ttl time.Duration) (string, int64, error) {
	now := time.Now()
	accessExp := now.Add(ttl)
	claims := &Claims{
		UserID: userID,
		OrgID:  orgID,
		Role:   role,
		Plan:   plan,
		RegisteredClaims: jwtv5.RegisteredClaims{
			ID:        sessionID,
			ExpiresAt: jwtv5.NewNumericDate(accessExp),
			IssuedAt:  jwtv5.NewNumericDate(now),
		},
	}
	token := jwtv5.NewWithClaims(jwtv5.SigningMethodHS256, claims)
	signed, err := token.SignedString([]byte(secret))
	if err != nil {
		return "", 0, err
	}
	return signed, int64(time.Until(accessExp).Seconds()), nil
}

func ParseToken(secret, tokenStr string) (*Claims, error) {
	token, err := jwtv5.ParseWithClaims(tokenStr, &Claims{}, func(t *jwtv5.Token) (interface{}, error) {
		if t.Method != jwtv5.SigningMethodHS256 {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return []byte(secret), nil
	}, jwtv5.WithValidMethods([]string{jwtv5.SigningMethodHS256.Alg()}))
	if err != nil {
		return nil, err
	}
	claims, ok := token.Claims.(*Claims)
	if !ok || !token.Valid {
		return nil, jwtv5.ErrSignatureInvalid
	}
	return claims, nil
}
