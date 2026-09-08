package service

import (
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestMemberInviteStatus(t *testing.T) {
	now := time.Date(2026, 7, 19, 12, 0, 0, 0, time.UTC)
	acceptedAt := now.Add(-time.Hour)
	revokedAt := now.Add(-time.Hour)
	rejectedAt := now.Add(-time.Hour)
	tests := []struct {
		name   string
		member *biz.Member
		want   string
	}{
		{name: "active", member: &biz.Member{Status: biz.MemberActive}, want: "accepted"},
		{name: "suspended", member: &biz.Member{Status: biz.MemberSuspended}, want: "suspended"},
		{name: "pending", member: &biz.Member{Status: biz.MemberInvited, Invite: &biz.Invite{ExpiresAt: now.Add(time.Hour)}}, want: "pending"},
		{name: "expired", member: &biz.Member{Status: biz.MemberInvited, Invite: &biz.Invite{ExpiresAt: now.Add(-time.Minute)}}, want: "expired"},
		{name: "accepted invite", member: &biz.Member{Status: biz.MemberInvited, Invite: &biz.Invite{AcceptedAt: &acceptedAt}}, want: "accepted"},
		{name: "rejected", member: &biz.Member{Status: biz.MemberInvited, Invite: &biz.Invite{RejectedAt: &rejectedAt}}, want: "rejected"},
		{name: "revoked", member: &biz.Member{Status: biz.MemberInvited, Invite: &biz.Invite{RevokedAt: &revokedAt}}, want: "revoked"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := memberInviteStatus(tt.member, now); got != tt.want {
				t.Fatalf("memberInviteStatus() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMyInviteViewUsesExternalIDsAndRecipientStatus(t *testing.T) {
	now := time.Date(2026, 7, 19, 12, 0, 0, 0, time.UTC)
	rejectedAt := now.Add(-time.Minute)
	view := toMyInviteView(&biz.MyInvite{
		Invite: &biz.Invite{
			ID: 4, WorkspaceID: 2, Email: "member@example.com",
			CreatedAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour), RejectedAt: &rejectedAt,
		},
		Workspace: &biz.Workspace{ID: 2, Label: "Team", Type: biz.WorkspaceTypeEnterprise},
		Role:      biz.RoleMember,
	}, now)
	if view.ID != "inv_4" || view.Workspace.ID != "ws_2" || view.Status != biz.InviteStatusRejected {
		t.Fatalf("my invite view = %#v", view)
	}
}

func TestMemberViewIncludesInviteTiming(t *testing.T) {
	createdAt := time.Date(2026, 7, 18, 12, 0, 0, 0, time.UTC)
	lastSentAt := createdAt.Add(time.Hour)
	expiresAt := createdAt.Add(7 * 24 * time.Hour)
	view := toMemberView(&biz.Member{
		ID:     1,
		Status: biz.MemberInvited,
		Invite: &biz.Invite{
			CreatedAt:    createdAt,
			LastResentAt: &lastSentAt,
			ExpiresAt:    expiresAt,
			ResentCount:  2,
		},
	})

	if view.InviteExpiresAt == nil || *view.InviteExpiresAt != "2026-07-25T12:00:00Z" {
		t.Fatalf("invite_expires_at = %v", view.InviteExpiresAt)
	}
	if view.InviteLastSentAt == nil || *view.InviteLastSentAt != "2026-07-18T13:00:00Z" {
		t.Fatalf("invite_last_sent_at = %v", view.InviteLastSentAt)
	}
	if view.InviteResendCount != 2 {
		t.Fatalf("invite_resend_count = %d", view.InviteResendCount)
	}
}
