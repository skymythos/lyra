// Package configcrypt encrypts / decrypts sensitive `system_configs` values
// with AES-256-GCM using the platform-wide `config_encrypt_key_file`
// (64 hex chars = 32 bytes). Ciphertext is stored with an `enc:v1:` prefix so
// mixed plaintext / ciphertext JSON blobs can round-trip without a separate
// schema flag.
package configcrypt

import (
	"errors"
	"fmt"
	"strings"

	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
)

// EncMarker prefixes ciphertext values stored in system_configs.value.
const EncMarker = "enc:v1:"

// MaskedValue is the placeholder returned by admin `get`/`list` handlers so
// operator UIs never render real plaintext.
const MaskedValue = "***"

// Manager wraps the KEK in a small typed helper. Zero KEK → disabled mode
// where Encrypt is a no-op passthrough (used only in tests / early bootstrap).
type Manager struct {
	keyHex string
}

// New returns a Manager. keyHex must be a 64-char hex string decoding to 32
// bytes (AES-256). Empty keyHex is allowed but Encrypt/Decrypt will error;
// callers should validate at boot.
func New(keyHex string) *Manager {
	return &Manager{keyHex: strings.TrimSpace(keyHex)}
}

// Enabled reports whether the manager has a KEK configured.
func (m *Manager) Enabled() bool {
	return m != nil && m.keyHex != ""
}

// IsCiphertext reports whether v is an encrypted marker value.
func IsCiphertext(v string) bool {
	return strings.HasPrefix(v, EncMarker)
}

// Encrypt wraps plaintext as `enc:v1:<hex(nonce||ct)>`. Returns an error when
// the manager has no KEK.
func (m *Manager) Encrypt(plaintext string) (string, error) {
	if !m.Enabled() {
		return "", errors.New("configcrypt: configuration encryption key is unavailable")
	}
	if plaintext == "" {
		// Empty inputs stay empty so operators can clear a field.
		return "", nil
	}
	if IsCiphertext(plaintext) {
		// Already-encrypted; just return as-is so operator's re-submission
		// of a masked field doesn't corrupt.
		return plaintext, nil
	}
	ct, err := crypto.Encrypt(plaintext, m.keyHex)
	if err != nil {
		return "", fmt.Errorf("configcrypt encrypt: %w", err)
	}
	return EncMarker + ct, nil
}

// Decrypt unwraps a value. Non-ciphertext input is returned as-is so mixed
// plaintext/ciphertext JSON blobs (e.g. Stripe base_url + Stripe secret_key)
// share the same code path.
func (m *Manager) Decrypt(stored string) (string, error) {
	if !IsCiphertext(stored) {
		return stored, nil
	}
	if !m.Enabled() {
		return "", errors.New("configcrypt: configuration encryption key is unavailable (cannot decrypt existing value)")
	}
	pt, err := crypto.Decrypt(strings.TrimPrefix(stored, EncMarker), m.keyHex)
	if err != nil {
		return "", fmt.Errorf("configcrypt decrypt: %w", err)
	}
	return pt, nil
}
