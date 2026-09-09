package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	mw "github.com/apigo-labs/gateway-control-plane/internal/middleware"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
	transporthttp "github.com/apigo-labs/gateway-control-plane/internal/transport/http"
)

const (
	turnstileSiteverifyURL  = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
	turnstileExpectedAction = "turnstile-spin-v2"
)

var errTurnstileRejected = errors.New("turnstile verification rejected")

type turnstileVerifier interface {
	Verify(context.Context, string, string) error
}

type cloudflareTurnstileVerifier struct {
	secret string
	client *http.Client
}

func newTurnstileVerifier(secret string) turnstileVerifier {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		transport = &http.Transport{}
	} else {
		transport = transport.Clone()
	}
	transport.Proxy = nil
	return &cloudflareTurnstileVerifier{
		secret: strings.TrimSpace(secret),
		client: &http.Client{Timeout: 5 * time.Second, Transport: transport},
	}
}

func (v *cloudflareTurnstileVerifier) Verify(ctx context.Context, token, remoteIP string) error {
	if v == nil || strings.TrimSpace(v.secret) == "" || strings.TrimSpace(token) == "" || v.client == nil {
		return errTurnstileRejected
	}

	form := url.Values{
		"secret":   {v.secret},
		"response": {strings.TrimSpace(token)},
		"remoteip": {strings.TrimSpace(remoteIP)},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, turnstileSiteverifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return errTurnstileRejected
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := v.client.Do(req)
	if err != nil {
		return errTurnstileRejected
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return errTurnstileRejected
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, (64<<10)+1))
	if err != nil || len(body) > 64<<10 {
		return errTurnstileRejected
	}
	var result struct {
		Success bool   `json:"success"`
		Action  string `json:"action"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("%w: invalid response", errTurnstileRejected)
	}
	if !result.Success || result.Action != turnstileExpectedAction {
		return errTurnstileRejected
	}
	return nil
}

func verifyTurnstileRequest(ctx transporthttp.Context, verifier turnstileVerifier, token string) error {
	if verifier == nil {
		return turnstileForbidden()
	}
	if err := verifier.Verify(ctx, token, mw.ClientIPFromContext(ctx)); err != nil {
		return turnstileForbidden()
	}
	return nil
}

func turnstileForbidden() error {
	err := apierr.New(apierr.PermissionDenied, "human verification failed")
	err.HTTPStatus = http.StatusForbidden
	return err
}
