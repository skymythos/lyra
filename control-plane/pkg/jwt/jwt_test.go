package jwt

import (
	"testing"
	"time"

	jwtv5 "github.com/golang-jwt/jwt/v5"
)

func TestParseTokenAcceptsOnlyHS256(t *testing.T) {
	claims := &Claims{
		UserID: "u_1",
		RegisteredClaims: jwtv5.RegisteredClaims{
			ExpiresAt: jwtv5.NewNumericDate(time.Now().Add(time.Hour)),
		},
	}
	token := jwtv5.NewWithClaims(jwtv5.SigningMethodHS384, claims)
	signed, err := token.SignedString([]byte("secret"))
	if err != nil {
		t.Fatalf("SignedString error = %v", err)
	}
	if _, err := ParseToken("secret", signed); err == nil {
		t.Fatal("ParseToken accepted HS384 token, want HS256 only")
	}
}

func TestGenerateSessionAccessTokenRequiresJTI(t *testing.T) {
	if _, _, err := GenerateSessionAccessToken("secret", "u_1", "ws_1", "owner", "", "", time.Minute); err == nil {
		t.Fatal("GenerateSessionAccessToken accepted empty session id")
	}
}
