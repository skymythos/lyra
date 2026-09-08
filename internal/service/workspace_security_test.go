package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	pkgjwt "github.com/apigo-labs/gateway-control-plane/pkg/jwt"
)

type accessSessionValidatorFunc func(context.Context, *pkgjwt.Claims) error

func (fn accessSessionValidatorFunc) ValidateAccessSession(ctx context.Context, claims *pkgjwt.Claims) error {
	return fn(ctx, claims)
}

func TestInviteBearerAuthenticationRequiresActiveServerSession(t *testing.T) {
	const secret = "invite-session-test-secret"
	token, _, err := pkgjwt.GenerateSessionAccessToken(
		secret,
		idcodec.Encode(idcodec.PrefixUser, 42),
		idcodec.Encode(idcodec.PrefixWorkspace, 7),
		"member",
		"free",
		"99",
		time.Minute,
	)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name          string
		header        string
		validationErr error
		wantUserID    int64
		wantErr       bool
	}{
		{name: "no bearer remains anonymous", wantUserID: 0},
		{name: "active session", header: "Bearer " + token, wantUserID: 42},
		{name: "revoked or stale session", header: "Bearer " + token, validationErr: errors.New("session inactive"), wantErr: true},
		{name: "malformed supplied credential", header: "Basic credentials", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &WorkspaceService{
				jwtSecret: secret,
				accessSessions: accessSessionValidatorFunc(func(context.Context, *pkgjwt.Claims) error {
					return tc.validationErr
				}),
			}
			userID, err := svc.resolveBearerUser(context.Background(), tc.header)
			if (err != nil) != tc.wantErr {
				t.Fatalf("resolveBearerUser error = %v, wantErr %v", err, tc.wantErr)
			}
			if userID != tc.wantUserID {
				t.Fatalf("resolveBearerUser userID = %d, want %d", userID, tc.wantUserID)
			}
		})
	}
}
