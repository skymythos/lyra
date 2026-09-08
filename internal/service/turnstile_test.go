package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	mw "github.com/apigo-labs/gateway-control-plane/internal/middleware"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestCloudflareTurnstileVerifierUsesCanonicalSiteverifyContract(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if got := req.URL.String(); got != "https://challenges.cloudflare.com/turnstile/v0/siteverify" {
			t.Fatalf("siteverify URL = %q", got)
		}
		if got := req.Header.Get("Content-Type"); got != "application/x-www-form-urlencoded" {
			t.Fatalf("Content-Type = %q", got)
		}
		if err := req.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if got := req.Form.Get("secret"); got != "secret-from-environment" {
			t.Fatalf("secret = %q", got)
		}
		if got := req.Form.Get("response"); got != "browser-token" {
			t.Fatalf("response = %q", got)
		}
		if got := req.Form.Get("remoteip"); got != "203.0.113.18" {
			t.Fatalf("remoteip = %q", got)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"success":true,"action":"turnstile-spin-v2"}`)),
			Header:     make(http.Header),
		}, nil
	})}

	verifier := &cloudflareTurnstileVerifier{secret: "secret-from-environment", client: client}
	if err := verifier.Verify(context.Background(), "browser-token", "203.0.113.18"); err != nil {
		t.Fatalf("Verify error = %v", err)
	}
}

func TestCloudflareTurnstileVerifierFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name       string
		secret     string
		token      string
		statusCode int
		body       string
		transport  error
	}{
		{name: "secret missing", token: "token", statusCode: http.StatusOK, body: `{"success":true,"action":"turnstile-spin-v2"}`},
		{name: "token missing", secret: "secret", statusCode: http.StatusOK, body: `{"success":true,"action":"turnstile-spin-v2"}`},
		{name: "unsuccessful", secret: "secret", token: "token", statusCode: http.StatusOK, body: `{"success":false,"action":"turnstile-spin-v2"}`},
		{name: "wrong action", secret: "secret", token: "token", statusCode: http.StatusOK, body: `{"success":true,"action":"other-flow"}`},
		{name: "non 2xx", secret: "secret", token: "token", statusCode: http.StatusBadGateway, body: `{"success":true,"action":"turnstile-spin-v2"}`},
		{name: "invalid JSON", secret: "secret", token: "token", statusCode: http.StatusOK, body: `{`},
		{name: "trailing garbage", secret: "secret", token: "token", statusCode: http.StatusOK, body: `{"success":true}garbage`},
		{name: "network error", secret: "secret", token: "token", transport: errors.New("offline")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				if tc.transport != nil {
					return nil, tc.transport
				}
				return &http.Response{
					StatusCode: tc.statusCode,
					Body:       io.NopCloser(strings.NewReader(tc.body)),
					Header:     make(http.Header),
				}, nil
			})}
			verifier := &cloudflareTurnstileVerifier{secret: tc.secret, client: client}
			if err := verifier.Verify(context.Background(), tc.token, "203.0.113.18"); err == nil {
				t.Fatal("Verify error = nil")
			}
		})
	}
}

type rejectingTurnstileVerifier struct {
	calls []turnstileVerification
}

type turnstileVerification struct {
	token    string
	remoteIP string
}

func (v *rejectingTurnstileVerifier) Verify(_ context.Context, token, remoteIP string) error {
	v.calls = append(v.calls, turnstileVerification{token: token, remoteIP: remoteIP})
	return errors.New("rejected")
}

func TestPublicCodeDeliveryOAuthAndEnterpriseApplyRequireTurnstileBeforeBusinessLogic(t *testing.T) {
	verifier := &rejectingTurnstileVerifier{}
	svc := &AuthService{uc: &biz.AuthUsecase{}, turnstile: verifier}
	enterpriseSvc := &EnterpriseService{uc: &biz.EnterpriseUsecase{}, turnstile: verifier}
	srv := transporthttp.NewServer(transporthttp.Filter(mw.RequestMetadataFilter()))
	routes := srv.Route("/api/v1")
	routes.POST("/auth/register/send_code", svc.SendRegisterCode)
	routes.POST("/auth/oauth/start", svc.OAuthStart)
	routes.POST("/auth/enterprise/apply", enterpriseSvc.Apply)

	requests := []struct {
		path  string
		body  string
		token string
	}{
		{path: "/api/v1/auth/register/send_code", body: `{"email":"user@example.com","cf-turnstile-response":"send-token"}`, token: "send-token"},
		{path: "/api/v1/auth/oauth/start", body: `{"provider":"google","redirect":"/console/overview","cf-turnstile-response":"oauth-token"}`, token: "oauth-token"},
		{path: "/api/v1/auth/enterprise/apply", body: `{"email":"owner@example.com","company_name":"Example","cf-turnstile-response":"enterprise-token"}`, token: "enterprise-token"},
	}
	for _, tc := range requests {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.RemoteAddr = "127.0.0.1:43210"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Real-IP", "203.0.113.18")
		res := httptest.NewRecorder()
		srv.ServeHTTP(res, req)
		if res.Code != http.StatusForbidden {
			t.Fatalf("%s status = %d, want 403; body=%s", tc.path, res.Code, res.Body.String())
		}
	}

	if len(verifier.calls) != len(requests) {
		t.Fatalf("Turnstile calls = %d, want %d", len(verifier.calls), len(requests))
	}
	for i, call := range verifier.calls {
		if call.token != requests[i].token || call.remoteIP != "203.0.113.18" {
			t.Fatalf("Turnstile call %d = %#v", i, call)
		}
	}
}

func TestRegisterReachesEmailCodeValidationWithoutASecondTurnstile(t *testing.T) {
	verifier := &rejectingTurnstileVerifier{}
	svc := &AuthService{uc: &biz.AuthUsecase{}, turnstile: verifier}
	srv := transporthttp.NewServer(transporthttp.Filter(mw.RequestMetadataFilter()))
	srv.Route("/api/v1").POST("/auth/register", svc.Register)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", strings.NewReader(
		`{"email":"user@example.com","password":"password123","code":"123456","agree_terms":true}`,
	))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	srv.ServeHTTP(res, req)

	if res.Code == http.StatusForbidden {
		t.Fatalf("register unexpectedly required a second Turnstile; body=%s", res.Body.String())
	}
	if len(verifier.calls) != 0 {
		t.Fatalf("register Turnstile calls = %d, want 0", len(verifier.calls))
	}
}
