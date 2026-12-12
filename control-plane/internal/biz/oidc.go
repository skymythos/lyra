package biz

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// OIDCUsecase verifies provider assertions and maps their stable subject to managed accounts.
// Native browser sessions are issued only after verification and current-account checks.
type OIDCUsecase struct {
	config      conf.Integration
	repo        IntegrationRepo
	integration *IntegrationUsecase
	auth        *AuthUsecase
	client      *http.Client
}
type OIDCStart struct {
	URL     string
	Binding string
}
type oidcTransaction struct {
	Verifier    string
	Nonce       string
	BindingHash string
}

func NewOIDCUsecase(c conf.Integration, repo IntegrationRepo, integration *IntegrationUsecase, auth *AuthUsecase) *OIDCUsecase {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{
		Transport: transport,
		Timeout:   15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("OIDC backchannel redirects are disabled")
		},
	}
	return &OIDCUsecase{config: c, repo: repo, integration: integration, auth: auth, client: client}
}
func (uc *OIDCUsecase) Enabled() bool { return uc != nil && uc.config.OIDCIssuer != "" }

func (uc *OIDCUsecase) provider(ctx context.Context) (*oidc.Provider, *oauth2.Config, context.Context, error) {
	ctx = oidc.ClientContext(ctx, uc.client)
	provider, err := oidc.NewProvider(ctx, uc.config.OIDCIssuer)
	if err != nil {
		return nil, nil, ctx, err
	}
	endpoint := provider.Endpoint()
	var document struct {
		JWKS string `json:"jwks_uri"`
	}
	if err = provider.Claims(&document); err != nil {
		return nil, nil, ctx, err
	}
	for _, value := range []string{endpoint.AuthURL, endpoint.TokenURL, document.JWKS} {
		if err = uc.config.ValidateOIDCEndpoint(value); err != nil {
			return nil, nil, ctx, err
		}
	}
	endpoint.AuthStyle = oauth2.AuthStyleInHeader
	c := &oauth2.Config{ClientID: uc.config.ClientID, ClientSecret: uc.config.ClientSecret, Endpoint: endpoint, RedirectURL: uc.config.RedirectURL, Scopes: []string{oidc.ScopeOpenID, "profile", "email"}}
	return provider, c, ctx, nil
}

// Begin keeps PKCE, nonce and browser binding server-side under a short one-use state.
// Restarting a process retains the transaction in Redis; an unbound browser cannot consume it.
func (uc *OIDCUsecase) Begin(ctx context.Context) (*OIDCStart, error) {
	if !uc.Enabled() {
		return nil, errors.New("OIDC is disabled")
	}
	_, client, _, err := uc.provider(ctx)
	if err != nil {
		return nil, err
	}
	state, err := crypto.GenerateRandomToken(32)
	if err != nil {
		return nil, err
	}
	nonce, err := crypto.GenerateRandomToken(32)
	if err != nil {
		return nil, err
	}
	binding, err := crypto.GenerateRandomToken(32)
	if err != nil {
		return nil, err
	}
	transaction := oidcTransaction{Verifier: oauth2.GenerateVerifier(), Nonce: nonce, BindingHash: oidcBindingHash(binding)}
	encoded, err := json.Marshal(transaction)
	if err != nil {
		return nil, err
	}
	if err = uc.repo.PutOIDCState(ctx, state, encoded); err != nil {
		return nil, err
	}
	return &OIDCStart{URL: client.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(transaction.Verifier)), Binding: binding}, nil
}

func oidcBindingHash(value string) string {
	hash := sha256.Sum256([]byte(value))
	return hex.EncodeToString(hash[:])
}

// Complete consumes the transaction before exchanging a code and validating its ID token.
// Wrong state/binding/nonce, replay, issuer, audience, expiry and signature fail closed.
func (uc *OIDCUsecase) Complete(ctx context.Context, state, code, binding string, metadata DeviceMetadata) (*TokenPair, error) {
	if code == "" {
		return nil, errors.New("OIDC authorization code missing")
	}
	transaction, err := uc.takeTransaction(ctx, state, binding)
	if err != nil {
		return nil, err
	}
	idToken, err := uc.verifyCode(ctx, code, transaction)
	if err != nil {
		return nil, err
	}
	input, err := verifiedOIDCMember(idToken, uc.config.ClientID)
	if err != nil {
		return nil, err
	}
	member, err := uc.integration.EnsureMember(ctx, input)
	if err != nil {
		return nil, err
	}
	return uc.auth.LoginExternal(ctx, member.UserID, metadata)
}

func (uc *OIDCUsecase) takeTransaction(ctx context.Context, state, binding string) (oidcTransaction, error) {
	var transaction oidcTransaction
	if state == "" || binding == "" {
		return transaction, errors.New("incomplete OIDC callback")
	}
	encoded, err := uc.repo.TakeOIDCState(ctx, state)
	if err != nil {
		return transaction, errors.New("OIDC transaction expired or already used")
	}
	if err = json.Unmarshal(encoded, &transaction); err != nil {
		return transaction, err
	}
	if subtle.ConstantTimeCompare([]byte(transaction.BindingHash), []byte(oidcBindingHash(binding))) != 1 {
		return transaction, errors.New("OIDC browser binding mismatch")
	}
	return transaction, nil
}

func (uc *OIDCUsecase) verifyCode(ctx context.Context, code string, transaction oidcTransaction) (*oidc.IDToken, error) {
	provider, client, ctx, err := uc.provider(ctx)
	if err != nil {
		return nil, err
	}
	token, err := client.Exchange(ctx, code, oauth2.VerifierOption(transaction.Verifier))
	if err != nil {
		return nil, errors.New("OIDC code exchange failed")
	}
	raw, ok := token.Extra("id_token").(string)
	if !ok {
		return nil, errors.New("OIDC ID token missing")
	}
	idToken, err := provider.Verifier(&oidc.Config{ClientID: client.ClientID, SupportedSigningAlgs: []string{oidc.RS256}}).Verify(ctx, raw)
	if err != nil {
		return nil, errors.New("OIDC ID token invalid")
	}
	if idToken.Nonce != transaction.Nonce {
		return nil, errors.New("OIDC nonce mismatch")
	}
	return idToken, nil
}

func verifiedOIDCMember(idToken *oidc.IDToken, clientID string) (ManagedMemberInput, error) {
	var claims struct {
		Email           string `json:"email"`
		Name            string `json:"name"`
		Role            string `json:"platform_role"`
		AuthorizedParty string `json:"azp"`
	}
	if err := idToken.Claims(&claims); err != nil {
		return ManagedMemberInput{}, err
	}
	if (claims.AuthorizedParty != "" || len(idToken.Audience) > 1) && claims.AuthorizedParty != clientID {
		return ManagedMemberInput{}, errors.New("OIDC authorized party mismatch")
	}
	return ManagedMemberInput{ExternalID: idToken.Subject, Issuer: idToken.Issuer, Subject: idToken.Subject, Email: claims.Email, Name: claims.Name, Role: claims.Role, AccessStatus: AccessActive}, nil
}
