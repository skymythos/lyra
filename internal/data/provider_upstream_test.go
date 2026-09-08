package data

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
)

func TestProviderUpstreamRepoDecryptsStoredAPIKey(t *testing.T) {
	crypt := configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	ciphertext, err := crypt.Encrypt("provider-secret")
	if err != nil {
		t.Fatal(err)
	}
	r := &providerUpstreamRepo{crypt: crypt}
	out, err := r.toBizProviderUpstream(&ProviderUpstream{Family: "openai", APIKey: ciphertext})
	if err != nil {
		t.Fatal(err)
	}
	if out.APIKey != "provider-secret" {
		t.Fatalf("APIKey = %q", out.APIKey)
	}
}
