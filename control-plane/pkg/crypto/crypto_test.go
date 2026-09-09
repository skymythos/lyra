package crypto

import "testing"

func TestHashSHA256(t *testing.T) {
	got := HashSHA256("hello")
	want := "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	if got != want {
		t.Fatalf("HashSHA256() = %q, want %q", got, want)
	}
}

func TestHashSHA256WithSalt(t *testing.T) {
	got := HashSHA256WithSalt("hello", "custom-salt")
	want := "2bab4080eba2b2525f72c78b411aa2cd40a01d5877437f51be2b448d0463e427"
	if got != want {
		t.Fatalf("HashSHA256WithSalt() = %q, want %q", got, want)
	}
}

func TestHashSHA256WithSaltChangesWithSalt(t *testing.T) {
	left := HashSHA256WithSalt("hello", "salt-a")
	right := HashSHA256WithSalt("hello", "salt-b")
	if left == right {
		t.Fatal("expected different salts to produce different hashes")
	}
}
