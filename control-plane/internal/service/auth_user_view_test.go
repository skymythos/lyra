package service

import (
	"testing"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
)

func TestUserViewExposesPasswordCapability(t *testing.T) {
	u := &biz.User{ID: 7, Email: "member@example.com", Name: "Member", HasPassword: true}
	view := toUserView(u)
	if !view.HasPassword || view.Email != u.Email || view.Name != u.Name {
		t.Fatalf("user view = %#v", view)
	}
}
