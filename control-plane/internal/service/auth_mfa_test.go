package service

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestAuthenticationResponseForMFAChallengeOmitsTokens(t *testing.T) {
	resp := authenticationResponse(&biz.AuthenticationResult{
		AuthenticationState: "mfa_required",
		ChallengeToken:      "mfa_public",
		ChallengeExpiresIn:  300,
	}, true)
	if resp["authentication_state"] != "mfa_required" || resp["challenge_token"] != "mfa_public" {
		t.Fatalf("response = %#v", resp)
	}
	if _, ok := resp["access_token"]; ok {
		t.Fatalf("MFA challenge leaked access_token: %#v", resp)
	}
	if _, ok := resp["refresh_token"]; ok {
		t.Fatalf("MFA challenge leaked refresh_token: %#v", resp)
	}
}

func TestAuthenticationResponseForAuthenticatedSessionIncludesState(t *testing.T) {
	resp := authenticationResponse(&biz.AuthenticationResult{
		AuthenticationState: "authenticated",
		TokenPair: &biz.TokenPair{
			AccessToken: "access", RefreshToken: "refresh", ExpiresIn: 1800,
		},
	}, false)
	if resp["authentication_state"] != "authenticated" || resp["access_token"] != "access" || resp["refresh_token"] != "refresh" {
		t.Fatalf("response = %#v", resp)
	}
}
