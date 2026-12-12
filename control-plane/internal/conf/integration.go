package conf

import (
	"errors"
	"strings"
)

// Integration is a deliberately separate credential boundary from model keys and internal APIs.
// A configured installation can manage only identities asserted by its exact issuer.
type Integration struct {
	InstallationID string `yaml:"installation_id"`
	Issuer         string `yaml:"issuer"`
	Token          string `yaml:"-"`
	TokenFile      string `yaml:"token_file"`
	OIDCIssuer     string `yaml:"-"`
	ClientID       string `yaml:"-"`
	ClientSecret   string `yaml:"-"`
	RedirectURL    string `yaml:"-"`
	AllowHTTP      bool   `yaml:"-"`
}

type OIDC struct {
	Issuer           string `yaml:"issuer"`
	ClientID         string `yaml:"client_id"`
	ClientSecretFile string `yaml:"client_secret_file"`
	RedirectURL      string `yaml:"redirect_url"`
	AllowHTTP        bool   `yaml:"allow_http"`
}

func (b *Bootstrap) validateIntegration(local bool) error {
	c, oidc := &b.Integration, b.OIDC
	if oidc.AllowHTTP && !local {
		return errors.New("oidc.allow_http requires a local environment")
	}
	c.AllowHTTP = oidc.AllowHTTP
	c.OIDCIssuer, c.ClientID, c.RedirectURL = oidc.Issuer, oidc.ClientID, oidc.RedirectURL
	if *c == (Integration{AllowHTTP: oidc.AllowHTTP}) && oidc.ClientSecretFile == "" {
		return nil
	}
	if strings.TrimSpace(c.InstallationID) == "" || c.Issuer == "" || c.TokenFile == "" {
		return errors.New("integration.installation_id, integration.issuer, and integration.token_file are required")
	}
	if err := integrationURL(c.Issuer, c.AllowHTTP); err != nil {
		return errors.New("integration.issuer requires HTTPS or explicitly enabled loopback HTTP")
	}
	if oidc == (OIDC{AllowHTTP: oidc.AllowHTTP}) {
		return nil
	}
	if c.OIDCIssuer != c.Issuer || strings.TrimSpace(c.ClientID) == "" || oidc.ClientSecretFile == "" {
		return errors.New("oidc requires matching issuer, client_id, and client_secret_file")
	}
	if err := integrationURL(c.RedirectURL, c.AllowHTTP); err != nil {
		return errors.New("oidc.redirect_url requires HTTPS or explicitly enabled loopback HTTP")
	}
	return nil
}

// ValidateOIDCEndpoint rejects discovery documents that downgrade secure backchannels.
func (c Integration) ValidateOIDCEndpoint(value string) error {
	return integrationURL(value, c.AllowHTTP)
}

func integrationURL(value string, allowHTTP bool) error {
	u, err := parseHTTPURL(value)
	if err != nil {
		return errors.New("invalid integration URL")
	}
	if u.Scheme == "https" || (allowHTTP && isLoopback(u.Hostname())) {
		return nil
	}
	return errors.New("integration URLs require HTTPS; loopback HTTP requires explicit local configuration")
}
