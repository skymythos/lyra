package biz

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

func TestBuildUserRegisteredNotificationEventIncludesRegistrationSource(t *testing.T) {
	registeredAt := time.Date(2026, 8, 25, 10, 30, 0, 0, time.FixedZone("CST", 8*60*60))
	tests := []struct {
		name         string
		registration RegistrationSource
		wantChannel  string
		wantProvider string
	}{
		{name: "password", registration: RegistrationSource{Channel: RegistrationChannelPassword}, wantChannel: "密码"},
		{name: "google oauth", registration: RegistrationSource{Channel: RegistrationChannelOAuth, Provider: OAuthGoogle}, wantChannel: "OAuth", wantProvider: "Google"},
		{name: "github oauth", registration: RegistrationSource{Channel: RegistrationChannelOAuth, Provider: OAuthGitHub}, wantChannel: "OAuth", wantProvider: "GitHub"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			event, err := BuildUserRegisteredNotificationEvent("u_abc", NewUserInput{
				Email: "new@example.com", Name: "New User", PasswordHash: "must-not-leak", Registration: tt.registration,
			}, registeredAt)
			if err != nil {
				t.Fatal(err)
			}
			if event.Aggregate != "notification.external" || event.Event != NotifyKindUserRegistered || event.AggregateID != "user_registered:u_abc" {
				t.Fatalf("event identity = %+v", event)
			}
			var payload NotifyPayload
			if err := json.Unmarshal(event.Payload, &payload); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(event.Payload), "must-not-leak") {
				t.Fatalf("password hash leaked into payload: %s", event.Payload)
			}
			fields := map[string]string{}
			for _, field := range payload.Fields {
				fields[field.Key] = field.Value
			}
			if fields["用户 UID"] != "u_abc" || fields["姓名"] != "New User" || fields["邮箱"] != "new@example.com" ||
				fields["注册渠道"] != tt.wantChannel || fields["OAuth 平台"] != tt.wantProvider || fields["注册时间"] != "2026-08-25T02:30:00Z" {
				t.Fatalf("payload fields = %#v", fields)
			}
		})
	}
}

func TestBuildUserRegisteredNotificationEventRejectsInvalidSource(t *testing.T) {
	for _, registration := range []RegistrationSource{
		{},
		{Channel: RegistrationChannelPassword, Provider: OAuthGoogle},
		{Channel: RegistrationChannelOAuth},
		{Channel: RegistrationChannelOAuth, Provider: "unknown"},
	} {
		if _, err := BuildUserRegisteredNotificationEvent("u_abc", NewUserInput{Registration: registration}, time.Now()); err == nil {
			t.Fatalf("registration source %+v unexpectedly accepted", registration)
		}
	}
}

type uniqueNotificationOutboxStub struct {
	events    []*OutboxEvent
	onceCalls int
}

func (s *uniqueNotificationOutboxStub) Enqueue(context.Context, *OutboxEvent) error { return nil }
func (s *uniqueNotificationOutboxStub) EnqueueBatchIfChanged(_ context.Context, events []*OutboxEvent) error {
	s.events = events
	s.onceCalls++
	return nil
}

func TestOperationalNotificationEmitBatchIfChangedUsesStateAwareMailbox(t *testing.T) {
	repo := &uniqueNotificationOutboxStub{}
	uc := NewNotificationChannelUsecase(repo, repo, log.NewStdLogger(io.Discard))
	if err := uc.EmitBatchIfChanged(context.Background(), NotifyKindModelCatalogInvalidRows,
		"model_catalog_invalid_rows:2026-08-01:abc", []OperationalNotificationMessage{
			{Title: "模型目录坏行（1/2）", BodyMarkdown: "第一部分"},
			{Title: "模型目录坏行（2/2）", BodyMarkdown: "第二部分"},
		}); err != nil {
		t.Fatal(err)
	}
	if repo.onceCalls != 1 || len(repo.events) != 2 || repo.events[0].Event != NotifyKindModelCatalogInvalidRows ||
		repo.events[0].AggregateID != repo.events[1].AggregateID {
		t.Fatalf("idempotent events = %+v, calls=%d", repo.events, repo.onceCalls)
	}
}
