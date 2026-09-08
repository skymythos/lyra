package conf

import (
	"strings"
	"testing"
)

func validBootstrap() *Bootstrap {
	bc := &Bootstrap{
		Auth: &Auth{
			JWTSecret:        "a-real-strong-secret",
			InternalAPIToken: "inner-token",
			MFAEncryptKey:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		},
		Data: &Data{
			Database:        &Database{PrimaryDSN: "postgres://u:p@127.0.0.1:5432/db?sslmode=disable"},
			GatewayInternal: &GatewayInternal{CallbackToken: "gateway-token"},
		},
		ConfigEncryptKey: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
	bc.Normalize()
	return bc
}

func TestValidateStrictEnvPassesWhenComplete(t *testing.T) {
	bc := validBootstrap()
	warnings, err := Validate(bc, "pro")
	if err != nil {
		t.Fatalf("Validate(pro) error = %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
}

func TestValidateStrictEnvFailsAndAggregates(t *testing.T) {
	bc := &Bootstrap{}
	bc.Normalize() // all secrets empty

	_, err := Validate(bc, "pro")
	if err == nil {
		t.Fatal("Validate(pro) with empty secrets returned nil error")
	}
	msg := err.Error()
	for _, want := range []string{"jwt_secret", "internal_api_token", "primary_dsn", "config_encrypt_key", "callback_token"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error missing %q: %v", want, msg)
		}
	}
}

func TestValidateStrictEnvRejectsWeakJWTSecret(t *testing.T) {
	bc := validBootstrap()
	bc.Auth.JWTSecret = weakJWTSecret

	_, err := Validate(bc, "tst")
	if err == nil || !strings.Contains(err.Error(), "placeholder") {
		t.Fatalf("Validate(tst) with weak jwt secret error = %v", err)
	}
}

func TestValidateStrictEnvRejectsInvalidMFAEncryptKey(t *testing.T) {
	bc := validBootstrap()
	bc.Auth.MFAEncryptKey = strings.Repeat("z", 64)
	_, err := Validate(bc, "pro")
	if err == nil || !strings.Contains(err.Error(), "auth.mfa_encrypt_key") {
		t.Fatalf("Validate(pro) error = %v, want mfa key validation", err)
	}
}

func TestValidateStrictEnvRejectsInvalidTrustedProxyCIDR(t *testing.T) {
	bc := validBootstrap()
	bc.Server.PublicHTTP.TrustedProxyCIDRs = "10.0.0.0/8,not-a-cidr"

	_, err := Validate(bc, "pro")
	if err == nil || !strings.Contains(err.Error(), "server.public_http.trusted_proxy_cidrs") {
		t.Fatalf("Validate(pro) error = %v, want trusted proxy CIDR validation", err)
	}
}

func TestValidateDevEnvOnlyWarns(t *testing.T) {
	bc := &Bootstrap{}
	bc.Normalize() // all secrets empty

	warnings, err := Validate(bc, "dev")
	if err != nil {
		t.Fatalf("Validate(dev) should not error, got %v", err)
	}
	if len(warnings) == 0 {
		t.Fatal("Validate(dev) with empty secrets returned no warnings")
	}
}

func TestNormalizeIsNilSafe(t *testing.T) {
	var bc *Bootstrap
	bc.Normalize() // must not panic on nil receiver
}
