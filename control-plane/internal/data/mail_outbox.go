package data

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/configcrypt"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/idcodec"
	"github.com/apigo-labs/gateway-control-plane/pkg/crypto"
	"gorm.io/gorm"
)

const mailDeliveryAggregate = "mail.delivery"

const (
	mailKindRegisterCode       = "auth.register_code"
	mailKindEnterpriseCode     = "auth.enterprise_code"
	mailKindWorkspaceInvite    = "workspace.invite"
	mailKindEnterpriseApproved = "enterprise.approved"
	mailKindLowBalance         = "billing.low_balance"
)

type mailDeliveryPayload struct {
	Version              int               `json:"version"`
	Kind                 string            `json:"kind"`
	To                   string            `json:"to"`
	SourceRef            string            `json:"source_ref,omitempty"`
	ExpiresAt            *time.Time        `json:"expires_at,omitempty"`
	CredentialTTLSeconds int64             `json:"credential_ttl_seconds,omitempty"`
	Timezone             string            `json:"timezone,omitempty"`
	Vars                 map[string]string `json:"vars"`
	OccurredAt           time.Time         `json:"occurred_at"`
}

type balanceAlertOutboxMailer struct {
	data  *Data
	crypt *configcrypt.Manager
}

func NewBalanceAlertMailer(data *Data, crypt *configcrypt.Manager) *balanceAlertOutboxMailer {
	return &balanceAlertOutboxMailer{data: data, crypt: crypt}
}

func (m *balanceAlertOutboxMailer) QueueLowBalance(ctx context.Context, alert biz.BalanceAlert) (bool, error) {
	if alert.UserID == 0 || alert.Email == "" {
		return false, fmt.Errorf("balance alert recipient is incomplete")
	}
	expiresAt := time.Now().Add(24 * time.Hour)
	event, err := buildMailOutboxEvent(m.crypt, biz.MailIntent{
		Kind: mailKindLowBalance, To: alert.Email, ExpiresAt: expiresAt,
		Vars: map[string]string{
			"workspace_label":         alert.WorkspaceLabel,
			"balance_usd_cents":       strconv.FormatInt(alert.BalanceUsdCents, 10),
			"balance_alert_usd_cents": strconv.FormatInt(alert.BalanceAlertUsdCents, 10),
		},
	})
	if err != nil {
		return false, err
	}
	dedupeKey := fmt.Sprintf("low_balance:%d:%d", alert.WorkspaceID, alert.UserID)
	queued := false
	err = m.data.primaryDB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Exec(`
INSERT INTO email_dedupe (dedupe_key, sent_at, expires_at)
VALUES (?, now(), ?)
ON CONFLICT (dedupe_key) DO UPDATE
SET sent_at = EXCLUDED.sent_at, expires_at = EXCLUDED.expires_at
WHERE email_dedupe.expires_at <= now()`, dedupeKey, expiresAt)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return nil
		}
		queued = true
		return tx.Create(&EventOutbox{
			ID: event.ID, Aggregate: event.Aggregate, AggregateID: dedupeKey,
			Event: event.Event, Payload: []byte(event.Payload), NextAttemptAt: event.NextAttemptAt,
			CreatedAt: time.Now(),
		}).Error
	})
	return queued, err
}

// outboxMailer is a platform-side producer only. It never reads mail transport
// config and never opens an SMTP/Postmark connection; tclaw-admin owns delivery.
type outboxMailer struct {
	outbox biz.NotificationOutboxRepo
	crypt  *configcrypt.Manager
	log    *log.Helper
}

func newOutboxMailer(outbox biz.NotificationOutboxRepo, crypt *configcrypt.Manager, logger log.Logger) *outboxMailer {
	return &outboxMailer{outbox: outbox, crypt: crypt, log: log.NewHelper(logger)}
}

func (m *outboxMailer) enqueue(ctx context.Context, kind, to string, expiresAt time.Time, vars map[string]string) error {
	return m.enqueueIntent(ctx, biz.MailIntent{Kind: kind, To: to, ExpiresAt: expiresAt, Vars: vars})
}

func (m *outboxMailer) enqueueIntent(ctx context.Context, intent biz.MailIntent) error {
	event, err := buildMailOutboxEvent(m.crypt, intent)
	if err != nil {
		return err
	}
	return m.outbox.Enqueue(ctx, event)
}

func buildMailOutboxEvent(crypt *configcrypt.Manager, intent biz.MailIntent) (*biz.OutboxEvent, error) {
	protected := make(map[string]string, len(intent.Vars))
	for key, value := range intent.Vars {
		ciphertext, err := crypt.Encrypt(value)
		if err != nil {
			return nil, err
		}
		protected[key] = ciphertext
	}
	now := time.Now().UTC()
	payload, err := json.Marshal(mailDeliveryPayload{
		Version: 3, Kind: intent.Kind, To: intent.To, SourceRef: intent.SourceRef,
		Timezone:  biz.NormalizeMailTimezone(intent.Timezone),
		ExpiresAt: &intent.ExpiresAt, Vars: protected, OccurredAt: now,
	})
	if err != nil {
		return nil, err
	}
	return &biz.OutboxEvent{
		ID: idcodec.New(), Aggregate: mailDeliveryAggregate, AggregateID: intent.Kind + ":" + crypto.HashSHA256(intent.To),
		Event: intent.Kind, Payload: payload, NextAttemptAt: now,
	}, nil
}

type outboxVerificationMailer struct{ *outboxMailer }

func NewOutboxVerificationMailer(outbox biz.NotificationOutboxRepo, crypt *configcrypt.Manager, logger log.Logger) biz.VerificationMailer {
	return &outboxVerificationMailer{newOutboxMailer(outbox, crypt, logger)}
}

func (m *outboxVerificationMailer) SendRegisterCode(ctx context.Context, email, code, timezone string, ttl time.Duration) error {
	return m.enqueueVerificationCode(ctx, mailKindRegisterCode, email, code, timezone, ttl)
}

func (m *outboxVerificationMailer) SendEnterpriseCode(ctx context.Context, email, code, timezone string) error {
	return m.enqueueVerificationCode(ctx, mailKindEnterpriseCode, email, code, timezone, biz.EnterpriseCodeTTL)
}

func (m *outboxVerificationMailer) enqueueVerificationCode(ctx context.Context, kind, email, code, timezone string, ttl time.Duration) error {
	event, err := buildMailOutboxEvent(
		m.crypt,
		biz.MailIntent{
			Kind: kind, To: email, ExpiresAt: time.Now().Add(24 * time.Hour), Timezone: timezone,
			Vars: map[string]string{"code": code},
		},
	)
	if err != nil {
		return err
	}
	var payload mailDeliveryPayload
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		return err
	}
	payload.Version = 3
	payload.CredentialTTLSeconds = int64(ttl / time.Second)
	event.Payload, err = json.Marshal(payload)
	if err != nil {
		return err
	}
	return m.outbox.Enqueue(ctx, event)
}

type outboxInviteMailer struct{ *outboxMailer }

func NewOutboxInviteMailer(outbox biz.NotificationOutboxRepo, crypt *configcrypt.Manager, logger log.Logger) biz.InviteMailer {
	return &outboxInviteMailer{newOutboxMailer(outbox, crypt, logger)}
}

func (m *outboxInviteMailer) SendInvite(ctx context.Context, email, token, inviter, workspaceLabel, timezone string) error {
	return m.enqueueIntent(ctx, biz.MailIntent{Kind: mailKindWorkspaceInvite, To: email, ExpiresAt: time.Now().Add(7 * 24 * time.Hour), Timezone: timezone, Vars: map[string]string{
		"token": token, "inviter_name": inviter, "workspace_label": workspaceLabel,
	}})
}

type outboxEnterpriseMailer struct{ *outboxMailer }

func NewOutboxEnterpriseMailer(outbox biz.NotificationOutboxRepo, crypt *configcrypt.Manager, logger log.Logger) biz.EnterpriseMailer {
	return &outboxEnterpriseMailer{newOutboxMailer(outbox, crypt, logger)}
}

func (m *outboxEnterpriseMailer) SendEnterpriseInvite(ctx context.Context, email, code, company string) error {
	return m.enqueue(ctx, mailKindEnterpriseApproved, email, time.Now().Add(7*24*time.Hour), map[string]string{
		"invite_code": code, "company_name": company,
	})
}
