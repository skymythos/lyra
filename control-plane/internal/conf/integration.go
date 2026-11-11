package conf

import (
	"errors"
	"net/url"
	"os"
	"strings"
)

// Integration is a deliberately separate credential boundary from model keys and internal APIs.
// A configured installation can manage only identities asserted by its exact issuer.
type Integration struct {
	InstallationID string
	Issuer         string
	Token          string
	OIDCIssuer     string
	ClientID       string
	ClientSecret   string
	RedirectURL    string
	AllowHTTP      bool
}

// LoadIntegration reads optional deployment configuration without contacting an identity provider.
// Partial configuration is rejected so a typo cannot silently expose an unprotected endpoint.
func LoadIntegration() (Integration, error) {
	c := Integration{InstallationID: os.Getenv("PLATFORM_INTEGRATION_INSTALLATION_ID"), Issuer: os.Getenv("PLATFORM_INTEGRATION_ISSUER"), OIDCIssuer: os.Getenv("PLATFORM_OIDC_ISSUER"), ClientID: os.Getenv("PLATFORM_OIDC_CLIENT_ID"), RedirectURL: os.Getenv("PLATFORM_OIDC_REDIRECT_URL"), AllowHTTP: os.Getenv("PLATFORM_OIDC_ALLOW_HTTP") == "true"}
	var err error
	if c.Token, err = integrationSecret("PLATFORM_INTEGRATION_TOKEN"); err != nil {
		return c, err
	}
	if c.ClientSecret, err = integrationSecret("PLATFORM_OIDC_CLIENT_SECRET"); err != nil {
		return c, err
	}
	if c.InstallationID == "" && c.Issuer == "" && c.Token == "" && c.OIDCIssuer == "" && c.ClientID == "" && c.ClientSecret == "" && c.RedirectURL == "" {
		return c, nil
	}
	if c.InstallationID == "" || c.Issuer == "" || len(c.Token) < 32 {
		return c, errors.New("integration installation, issuer and a token of at least 32 bytes are required")
	}
	if err = integrationURL(c.Issuer, c.AllowHTTP); err != nil {
		return c, err
	}
	if c.OIDCIssuer == "" {
		return c, nil
	}
	if c.OIDCIssuer != c.Issuer || c.ClientID == "" || len(c.ClientSecret) < 32 {
		return c, errors.New("OIDC requires matching integration issuer, client ID and client secret")
	}
	if err = integrationURL(c.RedirectURL, c.AllowHTTP); err != nil {
		return c, err
	}
	return c, nil
}

func integrationSecret(name string) (string, error) {
	value, file := os.Getenv(name), os.Getenv(name+"_FILE")
	if value != "" && file != "" {
		return "", errors.New(name + " and its file are mutually exclusive")
	}
	if file == "" {
		return value, nil
	}
	content, err := os.ReadFile(file)
	return strings.TrimSpace(string(content)), err
}

// ValidateOIDCEndpoint rejects discovery documents that downgrade secure backchannels.
func (c Integration) ValidateOIDCEndpoint(value string) error {
	return integrationURL(value, c.AllowHTTP)
}

func integrationURL(value string, allowHTTP bool) error {
	u, err := url.Parse(value)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("invalid integration URL")
	}
	if u.Scheme == "https" {
		return nil
	}
	if allowHTTP && u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1") {
		return nil
	}
	return errors.New("integration URLs require HTTPS; loopback HTTP requires explicit local configuration")
}
