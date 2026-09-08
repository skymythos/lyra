package biz

import (
	"context"
	"encoding/json"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

// External-notification event kinds. Emitters go through NotificationEmitter.Emit,
// which enqueues an event_outbox row with aggregate="notification.external" and
// event=<one of these constants>. tclaw-admin owns the consumer (dispatcher +
// bot delivery) and the notification_channels table; platform is publisher-only.
const (
	NotifyKindEnterpriseSubmit        = "enterprise.submit"          // Enterprise application submitted
	NotifyKindPaymentFailed           = "payment.failed"             // Stripe payment failed
	NotifyKindAPIKeyDisabled          = "apikey.disabled"            // API key disabled by an administrator
	NotifyKindSystemAnnouncement      = "system.announcement"        // System announcement or manual broadcast
	NotifyKindModelCatalogInvalidRows = "model_catalog.invalid_rows" // Invalid resource catalog row
	NotifyKindUserRegistered          = "user.registered"            // User registration completed
)

// AllNotifyKinds returns the enumerated event kinds.
func AllNotifyKinds() []string {
	return []string{
		NotifyKindEnterpriseSubmit,
		NotifyKindPaymentFailed,
		NotifyKindAPIKeyDisabled,
		NotifyKindSystemAnnouncement,
		NotifyKindModelCatalogInvalidRows,
		NotifyKindUserRegistered,
	}
}

const (
	RegistrationChannelPassword = "password"
	RegistrationChannelOAuth    = "oauth"
)

// RegistrationSource records the account-creation route. Provider is required
// only for OAuth registration and never contains provider credentials or UID.
type RegistrationSource struct {
	Channel  string
	Provider string
}

// IsValidNotifyKind reports whether k is one of the known event kinds.
func IsValidNotifyKind(k string) bool {
	for _, kk := range AllNotifyKinds() {
		if kk == k {
			return true
		}
	}
	return false
}

// NotificationOutboxRepo appends external-notification outbox rows. Platform
// only publishes; tclaw-admin drains and delivers.
type NotificationOutboxRepo interface {
	Enqueue(ctx context.Context, ev *OutboxEvent) error
}

// OperationalNotificationOutboxRepo appends an event only when its sourceRef
// differs from the latest event of the same aggregate and kind.
type OperationalNotificationOutboxRepo interface {
	EnqueueBatchIfChanged(ctx context.Context, events []*OutboxEvent) error
}

// NotificationEmitter is the small port emit sites depend on. Impl is
// NotificationChannelUsecase — it hides the outbox row shape.
type NotificationEmitter interface {
	Emit(ctx context.Context, kind, sourceRef, title, bodyMarkdown string) error
}

// OperationalNotificationEmitter publishes idempotent operator events. The
// sourceRef is the mailbox deduplication key.
type OperationalNotificationEmitter interface {
	EmitBatchIfChanged(ctx context.Context, kind, sourceRef string, messages []OperationalNotificationMessage) error
}

type OperationalNotificationMessage struct {
	Title        string
	BodyMarkdown string
}

// NotifyPayload is the JSON body written into event_outbox.payload. Must stay
// wire-compatible with tclaw-admin's data.NotifyPayload (it decodes it).
type NotifyPayload struct {
	Kind      string        `json:"kind"`
	SourceRef string        `json:"source_ref,omitempty"` // e.g. app id, invoice id — for cross-ref
	Title     string        `json:"title"`
	Body      string        `json:"body_markdown"`
	Ts        time.Time     `json:"ts"`
	Fields    []NotifyField `json:"fields,omitempty"`
}

// NotifyField stays wire-compatible with tclaw-admin's botmsg.Field.
type NotifyField struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// BuildUserRegisteredNotificationEvent builds the operator notification that
// must be inserted in the same PostgreSQL transaction as the new account.
func BuildUserRegisteredNotificationEvent(userID string, in NewUserInput, registeredAt time.Time) (*OutboxEvent, error) {
	channelLabel := ""
	providerLabel := ""
	fields := []NotifyField{
		{Key: "用户 UID", Value: userID},
		{Key: "姓名", Value: in.Name},
		{Key: "邮箱", Value: in.Email},
	}
	switch in.Registration.Channel {
	case RegistrationChannelPassword:
		if in.Registration.Provider != "" {
			return nil, apierr.New(apierr.ValidationFailed, "password registration must not include oauth provider")
		}
		channelLabel = "密码"
	case RegistrationChannelOAuth:
		channelLabel = "OAuth"
		switch in.Registration.Provider {
		case OAuthGoogle:
			providerLabel = "Google"
		case OAuthGitHub:
			providerLabel = "GitHub"
		default:
			return nil, apierr.New(apierr.ValidationFailed, "oauth registration provider must be google or github")
		}
	default:
		return nil, apierr.New(apierr.ValidationFailed, "registration channel must be password or oauth")
	}
	fields = append(fields, NotifyField{Key: "注册渠道", Value: channelLabel})
	if providerLabel != "" {
		fields = append(fields, NotifyField{Key: "OAuth 平台", Value: providerLabel})
	}
	fields = append(fields, NotifyField{Key: "注册时间", Value: registeredAt.UTC().Format(time.RFC3339)})
	sourceRef := "user_registered:" + userID
	payload, err := json.Marshal(NotifyPayload{
		Kind: NotifyKindUserRegistered, SourceRef: sourceRef, Title: "新用户注册",
		Body: "有新用户完成注册。", Ts: registeredAt, Fields: fields,
	})
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "marshal user registration notification").WithCause(err)
	}
	return &OutboxEvent{
		ID: newID(), Aggregate: "notification.external", AggregateID: sourceRef,
		Event: NotifyKindUserRegistered, Payload: payload, NextAttemptAt: registeredAt,
	}, nil
}

// NotificationChannelUsecase is the publisher: domain sites call Emit to enqueue
// an external-notification event. Channel administration and delivery moved to
// tclaw-admin, so this no longer holds a channel repo.
type NotificationChannelUsecase struct {
	outbox      NotificationOutboxRepo
	operational OperationalNotificationOutboxRepo
	log         *log.Helper
}

// NewNotificationChannelUsecase constructs the emitter usecase.
func NewNotificationChannelUsecase(outbox NotificationOutboxRepo, operational OperationalNotificationOutboxRepo, logger log.Logger) *NotificationChannelUsecase {
	return &NotificationChannelUsecase{outbox: outbox, operational: operational, log: log.NewHelper(logger)}
}

// Emit enqueues an external notification event to the outbox. Unknown kinds are
// rejected so a typo can't silently never-deliver.
func (uc *NotificationChannelUsecase) Emit(ctx context.Context, kind, sourceRef, title, bodyMarkdown string) error {
	event, err := buildExternalNotificationEvent(kind, sourceRef, title, bodyMarkdown)
	if err != nil {
		return err
	}
	return uc.outbox.Enqueue(ctx, event)
}

// EmitBatchIfChanged atomically enqueues bounded message parts only when
// sourceRef differs from the latest event of this kind. PostgreSQL
// serialization makes A -> B -> A observable while suppressing A -> A.
func (uc *NotificationChannelUsecase) EmitBatchIfChanged(ctx context.Context, kind, sourceRef string, messages []OperationalNotificationMessage) error {
	events := make([]*OutboxEvent, 0, len(messages))
	for _, message := range messages {
		event, err := buildExternalNotificationEvent(kind, sourceRef, message.Title, message.BodyMarkdown)
		if err != nil {
			return err
		}
		events = append(events, event)
	}
	return uc.operational.EnqueueBatchIfChanged(ctx, events)
}

func buildExternalNotificationEvent(kind, sourceRef, title, bodyMarkdown string) (*OutboxEvent, error) {
	if !IsValidNotifyKind(kind) {
		return nil, apierr.New(apierr.ValidationFailed, "unknown event kind: "+kind)
	}
	payload, err := json.Marshal(NotifyPayload{
		Kind:      kind,
		SourceRef: sourceRef,
		Title:     title,
		Body:      bodyMarkdown,
		Ts:        time.Now(),
	})
	if err != nil {
		return nil, apierr.New(apierr.InternalError, "marshal notify payload").WithCause(err)
	}
	return &OutboxEvent{
		ID:            newID(),
		Aggregate:     "notification.external",
		AggregateID:   sourceRef, // operational batches use this as their latest-state fingerprint
		Event:         kind,
		Payload:       payload,
		NextAttemptAt: time.Now(),
	}, nil
}
