package data

import (
	"context"
	"encoding/json"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
)

type recordedMailOutbox struct{ event *biz.OutboxEvent }

func (r *recordedMailOutbox) Enqueue(_ context.Context, event *biz.OutboxEvent) error {
	r.event = event
	return nil
}

func TestOutboxInviteMailerEnqueuesSemanticEvent(t *testing.T) {
	repo := &recordedMailOutbox{}
	crypt := configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	mailer := NewOutboxInviteMailer(repo, crypt, log.NewStdLogger(io.Discard))
	if err := mailer.SendInvite(context.Background(), "person@example.com", "inv_token", "Alex", "Acme", "America/New_York"); err != nil {
		t.Fatal(err)
	}
	if repo.event == nil || repo.event.Aggregate != mailDeliveryAggregate || repo.event.Event != mailKindWorkspaceInvite {
		t.Fatalf("unexpected event: %+v", repo.event)
	}
	var payload mailDeliveryPayload
	if err := json.Unmarshal(repo.event.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	token, err := crypt.Decrypt(payload.Vars["token"])
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := crypt.Decrypt(payload.Vars["workspace_label"])
	if err != nil {
		t.Fatal(err)
	}
	inviter, err := crypt.Decrypt(payload.Vars["inviter_name"])
	if err != nil {
		t.Fatal(err)
	}
	if payload.Version != 3 || payload.Timezone != "America/New_York" || payload.To != "person@example.com" || token != "inv_token" || workspace != "Acme" || inviter != "Alex" {
		t.Fatalf("unexpected payload: %+v", payload)
	}
	for key, plaintext := range map[string]string{
		"token":           "inv_token",
		"inviter_name":    "Alex",
		"workspace_label": "Acme",
	} {
		if payload.Vars[key] == plaintext {
			t.Fatalf("%s must not be stored as plaintext", key)
		}
	}
}

func TestOutboxVerificationMailerUsesEnterpriseCodeKind(t *testing.T) {
	repo := &recordedMailOutbox{}
	crypt := configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	mailer := NewOutboxVerificationMailer(repo, crypt, log.NewStdLogger(io.Discard))
	if err := mailer.SendEnterpriseCode(context.Background(), "owner@example.com", "123456", "Asia/Shanghai"); err != nil {
		t.Fatal(err)
	}
	if repo.event == nil || repo.event.Event != mailKindEnterpriseCode {
		t.Fatalf("unexpected event: %+v", repo.event)
	}
	var payload mailDeliveryPayload
	if err := json.Unmarshal(repo.event.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Version != 3 || payload.Timezone != "Asia/Shanghai" || payload.CredentialTTLSeconds != int64(biz.EnterpriseCodeTTL/time.Second) {
		t.Fatalf("verification payload contract = %+v", payload)
	}
	if payload.ExpiresAt == nil || time.Until(*payload.ExpiresAt) < 23*time.Hour {
		t.Fatalf("delivery deadline = %v, want independent 24h window", payload.ExpiresAt)
	}
}

func TestOutboxVerificationMailerCarriesConfiguredRegisterCodeTTL(t *testing.T) {
	repo := &recordedMailOutbox{}
	crypt := configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	mailer := NewOutboxVerificationMailer(repo, crypt, log.NewStdLogger(io.Discard))
	if err := mailer.SendRegisterCode(context.Background(), "user@example.com", "123456", "UTC", 27*time.Minute); err != nil {
		t.Fatal(err)
	}
	var payload mailDeliveryPayload
	if err := json.Unmarshal(repo.event.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if repo.event.Event != mailKindRegisterCode || payload.CredentialTTLSeconds != 27*60 {
		t.Fatalf("registration verification payload = %+v", payload)
	}
}

func TestBuildMailOutboxEventPreservesSourceRefAndEncryptsRoleChangeVars(t *testing.T) {
	crypt := configcrypt.New("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	event, err := buildMailOutboxEvent(crypt, biz.MailIntent{
		Kind: biz.MailKindWorkspaceMemberRoleChanged, To: "member@example.com", SourceRef: "member_role_change:123",
		Vars: map[string]string{"previous_role": "manager", "new_role": "member"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var payload mailDeliveryPayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.SourceRef != "member_role_change:123" || payload.To != "member@example.com" {
		t.Fatalf("payload = %+v", payload)
	}
	for key, want := range map[string]string{"previous_role": "manager", "new_role": "member"} {
		if payload.Vars[key] == want {
			t.Fatalf("%s was stored in plaintext", key)
		}
		got, err := crypt.Decrypt(payload.Vars[key])
		if err != nil || got != want {
			t.Fatalf("decrypt %s = %q, %v", key, got, err)
		}
	}
}
