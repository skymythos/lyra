package biz

import (
	"encoding/json"
	"net/url"
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
)

func TestApplyStartupDBOverlayLoadsBillingRabbitMQBeforeComposition(t *testing.T) {
	crypt := configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	username, err := crypt.Encrypt("consumer")
	if err != nil {
		t.Fatal(err)
	}
	password, err := crypt.Encrypt("consumer-secret")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{
		"endpoint_url": "amqps://broker.example.com:5671",
		"vhost":        "control-plane",
		"accounts": map[string]any{"consumer": map[string]any{
			"username": username,
			"password": password,
		}},
	})
	bootstrap := &conf.Bootstrap{Data: &conf.Data{BillingFinalizedRabbitMQ: &conf.BillingFinalizedRabbitMQ{}}}
	if err := ApplyStartupDBOverlay(bootstrap, []SystemConfig{{Key: SystemConfigKeyRabbitMQ, Value: raw}}, crypt); err != nil {
		t.Fatal(err)
	}
	got := bootstrap.Data.BillingFinalizedRabbitMQ
	connectionURL, err := got.ConnectionURL()
	if err != nil {
		t.Fatalf("loaded config invalid: %v", err)
	}
	parsed, _ := url.Parse(connectionURL)
	passwordValue, _ := parsed.User.Password()
	if !got.Enabled || parsed.Hostname() != "broker.example.com" ||
		parsed.User.Username() != "consumer" || passwordValue != "consumer-secret" {
		t.Fatal("startup config was not decrypted and applied")
	}
}
