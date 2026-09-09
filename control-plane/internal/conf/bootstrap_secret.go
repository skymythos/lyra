package conf

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// BootstrapSecret is the Platform-owned subset of the deployment runtime
// Secret. Additional properties for Admin or Gateway are intentionally ignored.
type BootstrapSecret struct {
	primaryDSN                   string
	analyticsDSN                 string
	redisAddr                    string
	redisPassword                string
	jwtSecret                    string
	internalAPIToken             string
	mfaEncryptKey                string
	turnstileSecret              string
	gatewayCallbackToken         string
	configEncryptKey             string
	providerUpstreamAllowedHosts string
	valid                        bool
}

var bootstrapSecretFields = []struct {
	name     string
	required bool
	target   func(*BootstrapSecret) *string
}{
	{name: "postgres-dsn", required: true, target: func(s *BootstrapSecret) *string { return &s.primaryDSN }},
	{name: "analytics-dsn", target: func(s *BootstrapSecret) *string { return &s.analyticsDSN }},
	{name: "redis-addr", required: true, target: func(s *BootstrapSecret) *string { return &s.redisAddr }},
	{name: "redis-password", target: func(s *BootstrapSecret) *string { return &s.redisPassword }},
	{name: "platform-jwt-secret", required: true, target: func(s *BootstrapSecret) *string { return &s.jwtSecret }},
	{name: "platform-internal-token", required: true, target: func(s *BootstrapSecret) *string { return &s.internalAPIToken }},
	{name: "platform-mfa-encrypt-key", required: true, target: func(s *BootstrapSecret) *string { return &s.mfaEncryptKey }},
	{name: "turnstile-secret", required: true, target: func(s *BootstrapSecret) *string { return &s.turnstileSecret }},
	{name: "gateway-token", required: true, target: func(s *BootstrapSecret) *string { return &s.gatewayCallbackToken }},
	{name: "config-encrypt-key", required: true, target: func(s *BootstrapSecret) *string { return &s.configEncryptKey }},
	{name: "provider-upstream-allowed-hosts", target: func(s *BootstrapSecret) *string { return &s.providerUpstreamAllowedHosts }},
}

// DecodeBootstrapSecret parses one JSON object without including values in
// errors. Fields owned by other workloads in the shared deployment Secret are
// ignored.
func DecodeBootstrapSecret(raw []byte) (BootstrapSecret, error) {
	var properties map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&properties); err != nil {
		return BootstrapSecret{}, fmt.Errorf("decode bootstrap secret JSON")
	}
	if properties == nil {
		return BootstrapSecret{}, fmt.Errorf("decode bootstrap secret JSON: object is required")
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		return BootstrapSecret{}, fmt.Errorf("decode bootstrap secret JSON: expected a single JSON object")
	}

	var secret BootstrapSecret
	for _, field := range bootstrapSecretFields {
		encoded, ok := properties[field.name]
		if !ok {
			if field.required {
				return BootstrapSecret{}, fmt.Errorf("bootstrap secret field %q is required", field.name)
			}
			continue
		}
		var value string
		if err := json.Unmarshal(encoded, &value); err != nil {
			return BootstrapSecret{}, fmt.Errorf("bootstrap secret field %q must be a string", field.name)
		}
		if field.required && strings.TrimSpace(value) == "" {
			return BootstrapSecret{}, fmt.Errorf("bootstrap secret field %q must not be empty", field.name)
		}
		*field.target(&secret) = value
	}
	if err := validateBootstrapSecretHexKey("platform-mfa-encrypt-key", secret.mfaEncryptKey); err != nil {
		return BootstrapSecret{}, err
	}
	if err := validateBootstrapSecretHexKey("config-encrypt-key", secret.configEncryptKey); err != nil {
		return BootstrapSecret{}, err
	}
	secret.valid = true
	return secret, nil
}

func validateBootstrapSecretHexKey(field, value string) error {
	if len(value) != 64 {
		return fmt.Errorf("bootstrap secret field %q must be 64 hexadecimal characters", field)
	}
	if _, err := hex.DecodeString(value); err != nil {
		return fmt.Errorf("bootstrap secret field %q must be 64 hexadecimal characters", field)
	}
	return nil
}

// Apply atomically overlays the validated secret fields while preserving
// non-secret bootstrap configuration.
func (s BootstrapSecret) Apply(bootstrap *Bootstrap) error {
	if !s.valid {
		return fmt.Errorf("bootstrap secret is not validated")
	}
	if bootstrap == nil {
		return fmt.Errorf("bootstrap config is nil")
	}
	bootstrap.Normalize()

	bootstrap.Auth.JWTSecret = s.jwtSecret
	bootstrap.Auth.InternalAPIToken = s.internalAPIToken
	bootstrap.Auth.MFAEncryptKey = s.mfaEncryptKey
	bootstrap.Auth.TurnstileSecret = s.turnstileSecret
	bootstrap.Data.Database.PrimaryDSN = s.primaryDSN
	bootstrap.Data.Database.AnalyticsDSN = s.analyticsDSN
	bootstrap.Data.Redis.Addr = s.redisAddr
	bootstrap.Data.Redis.Password = s.redisPassword
	bootstrap.Data.GatewayInternal.CallbackToken = s.gatewayCallbackToken
	bootstrap.Data.ProviderUpstreamAllowedHosts = s.providerUpstreamAllowedHosts
	bootstrap.ConfigEncryptKey = s.configEncryptKey
	return nil
}
