// Package outboundurl provides a fail-closed HTTP transport for admin-managed
// outbound URLs. It prevents loopback/private/link-local destinations and DNS
// rebinding by resolving and selecting the dial target itself.
package outboundurl

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

type lookupIPAddrFunc func(context.Context, string) ([]net.IPAddr, error)

func ValidatePublicHTTPS(raw string) (*url.URL, error) {
	return validatePublicHTTPS(raw, net.DefaultResolver.LookupIPAddr)
}

func validatePublicHTTPS(raw string, lookup lookupIPAddrFunc) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("URL must be a public https origin without credentials, query, or fragment")
	}
	if err := validateHost(context.Background(), u.Hostname(), lookup); err != nil {
		return nil, err
	}
	return u, nil
}

func ValidateAllowedPublicHTTPS(raw, allowedHosts string) (*url.URL, error) {
	u, err := ValidatePublicHTTPS(raw)
	if err != nil {
		return nil, err
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	for _, allowed := range strings.Split(allowedHosts, ",") {
		if strings.ToLower(strings.TrimSuffix(strings.TrimSpace(allowed), ".")) == host {
			return u, nil
		}
	}
	return nil, fmt.Errorf("outbound host is not in the deployment allow-list")
}

// ValidateGatewayBaseURL accepts HTTP(S) origins. HTTP hostnames are allowed so
// operators can use deployment-managed service discovery such as Kubernetes
// Service DNS; IP literals remain limited to unicast IPv4 addresses.
func ValidateGatewayBaseURL(raw string) (*url.URL, error) {
	return validateManagedBaseURL(raw, false, true)
}

// ValidateModelCatalogBaseURL accepts public HTTPS destinations and direct
// unicast IPv4 destinations over HTTP or HTTPS while preserving an optional
// Resource Center base path. The caller appends /open/third/models to that path.
func ValidateModelCatalogBaseURL(raw string) (*url.URL, error) {
	return validateManagedBaseURL(raw, true, false)
}

func validateManagedBaseURL(raw string, allowPath, allowHTTPHostname bool) (*url.URL, error) {
	return validateManagedBaseURLWithLookup(raw, allowPath, allowHTTPHostname, net.DefaultResolver.LookupIPAddr)
}

func validateManagedBaseURLWithLookup(raw string, allowPath, allowHTTPHostname bool, lookup lookupIPAddrFunc) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Opaque != "" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		strings.HasSuffix(u.Host, ":") {
		return nil, fmt.Errorf("URL must use HTTP(S) without credentials, query, or fragment")
	}
	if !allowPath && u.Path != "" && u.Path != "/" {
		return nil, fmt.Errorf("URL must be an HTTP(S) origin without a path")
	}
	if port := u.Port(); port != "" {
		number, portErr := strconv.Atoi(port)
		if portErr != nil || number < 1 || number > 65535 {
			return nil, fmt.Errorf("URL must use a valid port")
		}
	}
	scheme := strings.ToLower(u.Scheme)
	host := u.Hostname()
	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("URL must use HTTP or HTTPS")
	}
	if addr, parseErr := netip.ParseAddr(host); parseErr == nil {
		if !addr.Is4() || !addr.IsGlobalUnicast() {
			return nil, fmt.Errorf("IP literal must be a unicast IPv4 address")
		}
		return u, nil
	}
	if scheme == "https" {
		return validatePublicHTTPS(raw, lookup)
	}
	if allowHTTPHostname {
		return u, nil
	}
	return nil, fmt.Errorf("plain HTTP is only allowed for a unicast IPv4 literal")
}

// NewModelCatalogClient validates every request against the Model Catalog URL
// policy, dials direct IPv4 literals without DNS, and keeps hostname resolution
// pinned to public addresses. Redirects may not change origin.
func NewModelCatalogClient(timeoutClient *http.Client) *http.Client {
	client := &http.Client{}
	if timeoutClient != nil {
		*client = *timeoutClient
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = modelCatalogDialContext
	client.Transport = &modelCatalogTransport{base: transport}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("too many redirects")
		}
		if _, err := ValidateModelCatalogBaseURL(req.URL.String()); err != nil {
			return err
		}
		if len(via) > 0 && (!strings.EqualFold(req.URL.Scheme, via[0].URL.Scheme) || !strings.EqualFold(req.URL.Host, via[0].URL.Host)) {
			return fmt.Errorf("cross-origin redirect is not allowed")
		}
		return nil
	}
	return client
}

type modelCatalogTransport struct {
	base http.RoundTripper
}

func (t *modelCatalogTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if _, err := ValidateModelCatalogBaseURL(req.URL.String()); err != nil {
		return nil, err
	}
	return t.base.RoundTrip(req)
}

func modelCatalogDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if addr, parseErr := netip.ParseAddr(host); parseErr == nil {
		if !addr.Is4() || !addr.IsGlobalUnicast() {
			return nil, fmt.Errorf("IP literal must be a unicast IPv4 address")
		}
		dialer := &net.Dialer{}
		return dialer.DialContext(ctx, network, net.JoinHostPort(addr.String(), port))
	}
	return PublicDialContext(ctx, network, address)
}

func PublicDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve outbound host: %w", err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("resolve outbound host: no addresses")
	}
	for _, addr := range addrs {
		if !isPublic(addr.IP) {
			return nil, fmt.Errorf("outbound host resolves to a non-public address")
		}
	}
	dialer := &net.Dialer{}
	return dialer.DialContext(ctx, network, net.JoinHostPort(addrs[0].IP.String(), port))
}

func validateHost(ctx context.Context, host string, lookup lookupIPAddrFunc) error {
	addrs, err := lookup(ctx, host)
	if err != nil {
		return fmt.Errorf("resolve outbound host: %w", err)
	}
	if len(addrs) == 0 {
		return fmt.Errorf("resolve outbound host: no addresses")
	}
	for _, addr := range addrs {
		if !isPublic(addr.IP) {
			return fmt.Errorf("outbound host resolves to a non-public address")
		}
	}
	return nil
}

func isPublic(ip net.IP) bool {
	return ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate()
}
