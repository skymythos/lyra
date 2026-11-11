package biz

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
)

type oidcTestRepo struct {
	IntegrationRepo
	mu      sync.Mutex
	states  map[string][]byte
	ensures int
}

func (r *oidcTestRepo) PutOIDCState(_ context.Context, key string, value []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.states[key] = value
	return nil
}
func (r *oidcTestRepo) TakeOIDCState(_ context.Context, key string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	value, ok := r.states[key]
	delete(r.states, key)
	if !ok {
		return nil, errors.New("missing state")
	}
	return value, nil
}
func (r *oidcTestRepo) EnsureMember(_ context.Context, _ string, in ManagedMemberInput) (*ManagedMember, error) {
	r.ensures++
	return &ManagedMember{UserID: 123, ExternalID: in.ExternalID, Role: in.Role}, nil
}

type oidcFixture struct {
	server       *httptest.Server
	private      *rsa.PrivateKey
	nonce        string
	codeVerifier string
	mutation     func(jwt.MapClaims)
	tokens       int
}

func newOIDCFixture(t *testing.T) *oidcFixture {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &oidcFixture{private: key}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{"issuer": f.server.URL, "authorization_endpoint": f.server.URL + "/authorize", "token_endpoint": f.server.URL + "/token", "jwks_uri": f.server.URL + "/keys", "id_token_signing_alg_values_supported": []string{"RS256"}})
		case "/keys":
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &f.private.PublicKey, KeyID: "test-key", Algorithm: "RS256", Use: "sig"}}})
		case "/token":
			f.token(t, w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.server.Close)
	return f
}
func (f *oidcFixture) token(t *testing.T, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	f.tokens++
	_ = r.ParseForm()
	id, secret, ok := r.BasicAuth()
	if !ok || id != "maas" || secret != "test-secret" || r.Form.Get("code_verifier") != f.codeVerifier {
		http.Error(w, "bad exchange", http.StatusUnauthorized)
		return
	}
	claims := jwt.MapClaims{"iss": f.server.URL, "sub": "stable-user", "aud": "maas", "exp": time.Now().Add(time.Minute).Unix(), "iat": time.Now().Unix(), "nonce": f.nonce, "email": "member@example.test", "name": "Member", "platform_role": "member"}
	if f.mutation != nil {
		f.mutation(claims)
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = "test-key"
	raw, err := token.SignedString(f.private)
	if err != nil {
		t.Fatal(err)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access", "token_type": "Bearer", "expires_in": 60, "id_token": raw})
}

func startOIDCFixture(t *testing.T, f *oidcFixture) (*OIDCUsecase, *oidcTestRepo, *OIDCStart, string) {
	t.Helper()
	repo := &oidcTestRepo{states: map[string][]byte{}}
	config := conf.Integration{InstallationID: "installation", Issuer: f.server.URL, OIDCIssuer: f.server.URL, ClientID: "maas", ClientSecret: "test-secret", RedirectURL: "http://127.0.0.1/callback", AllowHTTP: true}
	auth, users, _ := newTestAuthUsecase()
	users.byID[123] = &User{ID: 123, Email: "member@example.test", Name: "Member", Status: "active", AccessStatus: AccessActive, Role: RoleMember}
	uc := NewOIDCUsecase(config, repo, NewIntegrationUsecase(repo, config), auth)
	start, err := uc.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(start.URL)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	state := query.Get("state")
	if query.Get("code_challenge_method") != "S256" || query.Get("code_challenge") == "" || query.Get("nonce") == "" {
		t.Fatal("missing PKCE or nonce")
	}
	var transaction oidcTransaction
	if err = json.Unmarshal(repo.states[state], &transaction); err != nil {
		t.Fatal(err)
	}
	f.nonce, f.codeVerifier = transaction.Nonce, transaction.Verifier
	return uc, repo, start, state
}

func TestOIDCVerifiedCodeCreatesNativeSessionAndRejectsReplay(t *testing.T) {
	fixture := newOIDCFixture(t)
	uc, repo, start, state := startOIDCFixture(t, fixture)
	pair, err := uc.Complete(context.Background(), state, "code", start.Binding, DeviceMetadata{})
	if err != nil || pair == nil || pair.AccessToken == "" || pair.RefreshToken == "" {
		t.Fatalf("native session missing: %v", err)
	}
	if repo.ensures != 1 {
		t.Fatalf("member ensure count=%d", repo.ensures)
	}
	if _, err = uc.Complete(context.Background(), state, "code", start.Binding, DeviceMetadata{}); err == nil {
		t.Fatal("authorization replay accepted")
	}
	if fixture.tokens != 1 {
		t.Fatal("replay exchanged the authorization code")
	}
}

func TestOIDCRejectsUnboundBrowserBeforeCodeExchange(t *testing.T) {
	fixture := newOIDCFixture(t)
	uc, repo, _, state := startOIDCFixture(t, fixture)
	if _, err := uc.Complete(context.Background(), state, "code", "other-browser", DeviceMetadata{}); err == nil {
		t.Fatal("unbound browser accepted")
	}
	if fixture.tokens != 0 || repo.ensures != 0 {
		t.Fatal("unbound browser caused external side effects")
	}
}

func TestOIDCRejectsInvalidIdentityAssertions(t *testing.T) {
	cases := map[string]func(jwt.MapClaims){"nonce": func(c jwt.MapClaims) { c["nonce"] = "wrong" }, "issuer": func(c jwt.MapClaims) { c["iss"] = "https://other.example.test" }, "audience": func(c jwt.MapClaims) { c["aud"] = "other-client" }, "expiry": func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() }, "subject": func(c jwt.MapClaims) { c["sub"] = "" }, "role": func(c jwt.MapClaims) { c["platform_role"] = "workspace-admin" }}
	for name, mutation := range cases {
		t.Run(name, func(t *testing.T) {
			fixture := newOIDCFixture(t)
			fixture.mutation = mutation
			uc, repo, start, state := startOIDCFixture(t, fixture)
			if _, err := uc.Complete(context.Background(), state, "code", start.Binding, DeviceMetadata{}); err == nil {
				t.Fatal("invalid assertion accepted")
			}
			if repo.ensures != 0 {
				t.Fatal("invalid assertion provisioned an account")
			}
		})
	}
}
