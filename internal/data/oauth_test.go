package data

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/conf/live"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	jwtv5 "github.com/golang-jwt/jwt/v5"
)

func TestOAuthStateTokenDoesNotExposeInternalUserOrSession(t *testing.T) {
	signer := NewOAuthStateSigner(&conf.Auth{JWTSecret: "state-secret"})
	state := biz.OAuthState{
		Nonce: "opaque-nonce", Intent: biz.OAuthIntentLink, Provider: biz.OAuthGoogle,
		Redirect: "/console", UserID: 123456, SessionID: 789012, ExpiresAt: time.Now().Add(time.Minute),
	}
	token, err := signer.Sign(state)
	if err != nil {
		t.Fatalf("Sign() error = %v", err)
	}
	claims := jwtv5.MapClaims{}
	if _, _, err := jwtv5.NewParser().ParseUnverified(strings.TrimPrefix(token, statePrefix), claims); err != nil {
		t.Fatalf("ParseUnverified() error = %v", err)
	}
	for _, forbidden := range []string{"u", "s", "p", "r", "i"} {
		if _, ok := claims[forbidden]; ok {
			t.Fatalf("state JWT unexpectedly exposes claim %q: %+v", forbidden, claims)
		}
	}
	if claims["n"] != state.Nonce {
		t.Fatalf("nonce claim = %v, want %q", claims["n"], state.Nonce)
	}
}

func TestGoogleExchangeRejectsUnverifiedEmail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_, _ = w.Write([]byte(`{"access_token":"token"}`))
		case "/oauth2/v3/userinfo":
			_, _ = w.Write([]byte(`{"sub":"subject","email":"victim@example.com","email_verified":false,"name":"Victim"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := oauthClientForTest(biz.OAuthGoogle, &conf.OAuthProvider{ClientID: "id", ClientSecret: "secret", BaseURL: server.URL, TokenURL: server.URL + "/token", APIBaseURL: server.URL})
	if _, err := client.Exchange(context.Background(), "code"); err == nil {
		t.Fatal("Exchange() error = nil, want unverified Google email rejection")
	}
}

func TestGoogleEndpointsKeepAuthorizationAndTokenOriginsSeparate(t *testing.T) {
	p := &conf.OAuthProvider{BaseURL: "https://accounts.google.com"}

	authorizationBase, tokenURL, _, _, authorizationPath := endpointsForProvider(biz.OAuthGoogle, p)

	if got := authorizationBase + authorizationPath; got != "https://accounts.google.com/o/oauth2/v2/auth" {
		t.Fatalf("authorization URL = %q", got)
	}
	if tokenURL != "https://oauth2.googleapis.com/token" {
		t.Fatalf("token URL = %q, want Google token endpoint", tokenURL)
	}
}

func TestGitHubExchangeUsesVerifiedPrimaryEmailEndpoint(t *testing.T) {
	paths := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths[r.URL.Path]++
		switch r.URL.Path {
		case "/login/oauth/access_token":
			_, _ = w.Write([]byte(`{"access_token":"token"}`))
		case "/user":
			_, _ = w.Write([]byte(`{"id":42,"email":"public-untrusted@example.com","name":"Octo","login":"octo"}`))
		case "/user/emails":
			_, _ = w.Write([]byte(`[
				{"email":"secondary@example.com","primary":false,"verified":true},
				{"email":"primary@example.com","primary":true,"verified":true}
			]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := oauthClientForTest(biz.OAuthGitHub, &conf.OAuthProvider{ClientID: "id", ClientSecret: "secret", BaseURL: server.URL, APIBaseURL: server.URL})
	identity, err := client.Exchange(context.Background(), "code")
	if err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}
	if identity.UID != "42" || identity.Email != "primary@example.com" || !identity.EmailVerified {
		t.Fatalf("identity = %+v, want verified primary email and stable GitHub ID", identity)
	}
	if paths["/user/emails"] != 1 {
		t.Fatalf("/user/emails calls = %d, want 1", paths["/user/emails"])
	}
}

func TestGitHubExchangeRejectsMissingVerifiedPrimaryEmail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			_, _ = w.Write([]byte(`{"access_token":"token"}`))
		case "/user":
			_, _ = w.Write([]byte(`{"id":42,"email":"public@example.com","login":"octo"}`))
		case "/user/emails":
			_, _ = w.Write([]byte(`[{"email":"public@example.com","primary":true,"verified":false}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := oauthClientForTest(biz.OAuthGitHub, &conf.OAuthProvider{ClientID: "id", ClientSecret: "secret", BaseURL: server.URL, APIBaseURL: server.URL})
	if _, err := client.Exchange(context.Background(), "code"); err == nil {
		t.Fatal("Exchange() error = nil, want missing verified primary email rejection")
	}
}

func oauthClientForTest(provider string, config *conf.OAuthProvider) *liveOAuthClient {
	snapshot := &live.Snapshot{}
	if provider == biz.OAuthGoogle {
		snapshot.OAuth.Google = config
	} else {
		snapshot.OAuth.GitHub = config
	}
	return &liveOAuthClient{
		provider: provider,
		live:     live.New(snapshot),
		http:     http.DefaultClient,
		log:      log.NewHelper(log.NewStdLogger(io.Discard)),
	}
}
