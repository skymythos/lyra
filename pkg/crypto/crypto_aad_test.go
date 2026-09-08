package crypto

import "testing"

func TestEncryptWithAADBindsCiphertextToContext(t *testing.T) {
	key := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	ciphertext, err := EncryptWithAAD("totp-secret", key, []byte("user:1:factor:2"))
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := DecryptWithAAD(ciphertext, key, []byte("user:1:factor:2"))
	if err != nil || plaintext != "totp-secret" {
		t.Fatalf("DecryptWithAAD() = (%q, %v)", plaintext, err)
	}
	if _, err := DecryptWithAAD(ciphertext, key, []byte("user:9:factor:2")); err == nil {
		t.Fatal("ciphertext decrypted under a different MFA owner")
	}
}
