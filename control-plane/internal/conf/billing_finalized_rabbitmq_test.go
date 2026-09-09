package conf

import (
	"strings"
	"testing"
)

func TestBillingFinalizedRabbitMQConnectionURLFromStructuredConfig(t *testing.T) {
	cfg := BillingFinalizedRabbitMQ{
		Enabled:               true,
		Host:                  "broker.example.com",
		Port:                  5671,
		VHost:                 "control-plane",
		Username:              "billing@consumer",
		Password:              "p:a/ss",
		Queue:                 "billing.finalized",
		TLSEnabled:            true,
		Prefetch:              20,
		ReconnectInitialDelay: "1s",
		ReconnectMaxDelay:     "30s",
	}
	raw, err := cfg.ConnectionURL()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "billing@consumer") || strings.Contains(raw, "p:a/ss") {
		t.Fatalf("credentials were not URL-escaped: %s", raw)
	}
	if want := "amqps://billing%40consumer:p%3Aa%2Fss@broker.example.com:5671/control-plane"; raw != want {
		t.Fatalf("url = %q, want %q", raw, want)
	}
}

func TestBillingFinalizedRabbitMQRejectsUnsafeStructuredConfig(t *testing.T) {
	cfg := BillingFinalizedRabbitMQ{
		Enabled: true, Host: "broker.example.com", Port: 5671, VHost: "control-plane",
		Username: "consumer", Password: "secret", Queue: "billing.finalized",
		TLSEnabled: true, Prefetch: 20, ReconnectInitialDelay: "1s", ReconnectMaxDelay: "30s",
	}
	tests := []struct {
		name   string
		mutate func(*BillingFinalizedRabbitMQ)
	}{
		{"plain transport", func(c *BillingFinalizedRabbitMQ) { c.TLSEnabled = false }},
		{"wrong port", func(c *BillingFinalizedRabbitMQ) { c.Port = 5672 }},
		{"scheme in host", func(c *BillingFinalizedRabbitMQ) { c.Host = "amqps://broker.example.com" }},
		{"wrong queue", func(c *BillingFinalizedRabbitMQ) { c.Queue = "other" }},
		{"missing password", func(c *BillingFinalizedRabbitMQ) { c.Password = "" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidate := cfg
			tt.mutate(&candidate)
			if _, err := candidate.ConnectionURL(); err == nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
}
