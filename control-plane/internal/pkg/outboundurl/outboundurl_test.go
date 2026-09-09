package outboundurl

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

func TestValidatePublicHTTPSRejectsPrivateDestinations(t *testing.T) {
	for _, raw := range []string{
		"http://example.com",
		"https://127.0.0.1",
		"https://0.0.0.0",
		"https://10.0.0.1",
		"https://169.254.169.254/latest/meta-data",
		"https://224.0.0.1",
		"https://[::1]",
		"https://[ff02::1]",
		"https://user:pass@example.com",
		"https://1.1.1.1/path?api_key=secret",
		"https://1.1.1.1/path#fragment",
	} {
		if _, err := ValidatePublicHTTPS(raw); err == nil {
			t.Fatalf("ValidatePublicHTTPS(%q) expected error", raw)
		}
	}
}

func TestValidatePublicHTTPSAcceptsPublicOriginWithoutAllowlist(t *testing.T) {
	if _, err := ValidatePublicHTTPS("https://1.1.1.1/v1"); err != nil {
		t.Fatalf("public origin rejected: %v", err)
	}
}

func TestIsPublicRejectsLimitedBroadcast(t *testing.T) {
	if isPublic(net.ParseIP("255.255.255.255")) {
		t.Fatal("limited broadcast address was classified as public")
	}
}

func TestValidateAllowedPublicHTTPSRequiresExactHost(t *testing.T) {
	if _, err := ValidateAllowedPublicHTTPS("https://1.1.1.1/v1", "1.1.1.1,example.com"); err != nil {
		t.Fatalf("allowed host rejected: %v", err)
	}
	if _, err := ValidateAllowedPublicHTTPS("https://1.1.1.1.evil.example", "1.1.1.1"); err == nil {
		t.Fatal("suffix-confusion host was allowed")
	}
}

func TestValidateGatewayBaseURLAcceptsHTTPHostnameAndIPv4Literal(t *testing.T) {
	for _, raw := range []string{
		"http://llm-gateway.apigo-oversea-test.svc.cluster.local:8080",
		"http://gateway.internal",
		"http://10.0.0.1:8080",
		"http://172.16.1.2",
		"http://192.168.100.20",
		"http://100.64.0.10:8080",
		"http://198.18.0.10",
		"http://8.8.8.8",
		"https://10.0.0.1:8443",
		"https://1.1.1.1",
	} {
		if _, err := ValidateGatewayBaseURL(raw); err != nil {
			t.Fatalf("ValidateGatewayBaseURL(%q) error = %v", raw, err)
		}
	}
}

func TestValidateGatewayBaseURLRejectsUnsafeHTTPDestinations(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1:8080",
		"http://169.254.169.254",
		"http://0.0.0.0",
		"http://224.0.0.1",
		"http://255.255.255.255",
		"http://[::ffff:10.0.0.1]:8080",
		"https://255.255.255.255",
		"https://[2001:4860:4860::8888]",
		"ftp://10.0.0.1",
		"http://user:secret@10.0.0.1",
		"http://10.0.0.1?token=secret",
		"http://10.0.0.1#fragment",
		"http://10.0.0.1/v1",
		"http://10.0.0.1:",
		"http://10.0.0.1:65536",
	} {
		if _, err := ValidateGatewayBaseURL(raw); err == nil {
			t.Fatalf("ValidateGatewayBaseURL(%q) expected error", raw)
		}
	}
}

func TestValidateModelCatalogBaseURLAcceptsHTTPIPv4LiteralAndPath(t *testing.T) {
	lookup := func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host != "catalog.example.com" {
			t.Fatalf("lookup host = %q, want catalog.example.com", host)
		}
		return []net.IPAddr{{IP: net.ParseIP("203.0.113.10")}}, nil
	}
	for _, raw := range []string{
		"http://35.74.1.245:80",
		"http://10.0.0.1:8080/resource-center",
		"http://100.64.0.10/v1",
		"http://198.18.0.10",
		"https://35.74.1.245:8443/v1",
		"https://catalog.example.com/v1",
	} {
		if _, err := validateManagedBaseURLWithLookup(raw, true, false, lookup); err != nil {
			t.Fatalf("ValidateModelCatalogBaseURL(%q) error = %v", raw, err)
		}
	}
}

func TestValidateModelCatalogBaseURLRejectsUnsafeDestinations(t *testing.T) {
	for _, raw := range []string{
		"http://catalog.example.com",
		"http://127.0.0.1",
		"http://169.254.169.254",
		"http://0.0.0.0",
		"http://224.0.0.1",
		"http://255.255.255.255",
		"http://[::ffff:35.74.1.245]",
		"https://[2001:4860:4860::8888]",
		"ftp://35.74.1.245",
		"http://user:secret@35.74.1.245",
		"http://35.74.1.245?token=secret",
		"http://35.74.1.245#fragment",
		"http://35.74.1.245:",
		"http://35.74.1.245:0",
		"http://35.74.1.245:65536",
	} {
		if _, err := ValidateModelCatalogBaseURL(raw); err == nil {
			t.Fatalf("ValidateModelCatalogBaseURL(%q) expected error", raw)
		}
	}
}

func TestNewModelCatalogClientValidatesInitialRequest(t *testing.T) {
	client := NewModelCatalogClient(&http.Client{})
	transport, ok := client.Transport.(*modelCatalogTransport)
	if !ok {
		t.Fatalf("Transport = %T, want *modelCatalogTransport", client.Transport)
	}
	called := false
	transport.base = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		called = true
		return &http.Response{
			StatusCode: http.StatusNoContent,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    req,
		}, nil
	})

	resp, err := client.Get("http://35.74.1.245:80/open/third/models")
	if err != nil {
		t.Fatalf("Get() error = %v", err)
	}
	_ = resp.Body.Close()
	if !called {
		t.Fatal("validated request did not reach the base transport")
	}

	called = false
	if _, err := client.Get("http://catalog.example.com/open/third/models"); err == nil {
		t.Fatal("HTTP hostname request was accepted")
	}
	if called {
		t.Fatal("rejected request reached the base transport")
	}
}

func TestNewModelCatalogClientDoesNotUseEnvironmentProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:3128")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:3128")
	client := NewModelCatalogClient(&http.Client{})
	validatingTransport, ok := client.Transport.(*modelCatalogTransport)
	if !ok {
		t.Fatalf("Transport = %T, want *modelCatalogTransport", client.Transport)
	}
	transport, ok := validatingTransport.base.(*http.Transport)
	if !ok {
		t.Fatalf("base transport = %T, want *http.Transport", validatingTransport.base)
	}
	if transport.Proxy != nil {
		t.Fatal("Model Catalog transport inherited an environment proxy")
	}
}

func TestNewModelCatalogClientAllowsOnlySameOriginHTTPIPv4Redirects(t *testing.T) {
	client := NewModelCatalogClient(&http.Client{})
	previous, err := http.NewRequest(http.MethodGet, "http://35.74.1.245:80/open/third/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	sameOrigin, err := http.NewRequest(http.MethodGet, "http://35.74.1.245:80/login", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.CheckRedirect(sameOrigin, []*http.Request{previous}); err != nil {
		t.Fatalf("same-origin redirect rejected: %v", err)
	}

	crossOrigin, err := http.NewRequest(http.MethodGet, "http://8.8.8.8/login", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.CheckRedirect(crossOrigin, []*http.Request{previous}); err == nil {
		t.Fatal("cross-origin redirect was accepted")
	}

	httpHostname, err := http.NewRequest(http.MethodGet, "http://catalog.example.com/login", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := client.CheckRedirect(httpHostname, []*http.Request{previous}); err == nil {
		t.Fatal("HTTP hostname redirect was accepted")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
