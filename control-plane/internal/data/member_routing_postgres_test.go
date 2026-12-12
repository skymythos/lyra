package data

import (
	"context"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/biz"
	"github.com/apigo-labs/gateway-control-plane/internal/pkg/apierr"
)

func TestMemberAndKeyChangesAreAtomicPostgres(t *testing.T) {
	repo, _ := integrationTestRepo(t)
	ctx := context.Background()
	admin, err := repo.EnsureMember(ctx, "install", managedInput("admin"))
	if err != nil {
		t.Fatal(err)
	}
	input := managedInput("member")
	input.Role = biz.RoleMember
	member, err := repo.EnsureMember(ctx, "install", input)
	if err != nil {
		t.Fatal(err)
	}
	members := &platformRepo{data: repo.data}
	db := repo.data.primaryDB()
	change := func(status string) (*biz.Member, error) {
		return members.UpdateMember(ctx, admin.UserID, member.UserID, map[string]any{"name": "new name", "access_status": status})
	}
	if err = db.Exec("ALTER TABLE api_keys ADD CONSTRAINT reject_disable CHECK (status <> 'disabled')").Error; err != nil {
		t.Fatal(err)
	}
	if _, err = change(biz.AccessSuspended); err == nil {
		t.Fatal("injected failure was lost")
	}
	original, err := members.GetMember(ctx, member.UserID)
	if err != nil || original.Name != input.Name || original.AccessStatus != biz.AccessActive {
		t.Fatalf("partial update: %#v, %v", original, err)
	}
	if err = db.Exec("ALTER TABLE api_keys DROP CONSTRAINT reject_disable").Error; err != nil {
		t.Fatal(err)
	}
	updated, err := change(biz.AccessSuspended)
	if err != nil || updated.Name != "new name" || updated.AccessStatus != biz.AccessSuspended {
		t.Fatalf("suspend: %#v, %v", updated, err)
	}
	if _, err = change(biz.AccessActive); err != nil {
		t.Fatal(err)
	}
	var keys []APIKey
	if err = db.Order("scope_id").Find(&keys).Error; err != nil || len(keys) != 2 {
		t.Fatalf("keys: %d, %v", len(keys), err)
	}
	for _, key := range keys {
		if (key.ScopeID == member.UserID) != (key.Status == biz.APIKeyDisabled) {
			t.Fatal("wrong key status after reactivation")
		}
	}
	if _, err = members.UpdateMember(ctx, member.UserID, admin.UserID, map[string]any{"name": "forged"}); err == nil || apierr.From(err).Code != apierr.PermissionDenied {
		t.Fatalf("actor recheck: %v", err)
	}
	if _, err = members.RemoveMemberAccess(ctx, admin.UserID, admin.UserID); err == nil {
		t.Fatal("creator removed")
	}
}

func TestConcurrentPolicyUpdateAndRebindPostgres(t *testing.T) {
	repo, _ := integrationTestRepo(t)
	ctx := context.Background()
	admin, err := repo.EnsureMember(ctx, "install", managedInput("admin"))
	if err != nil {
		t.Fatal(err)
	}
	var key APIKey
	if err = repo.data.primaryDB().Where("scope_id = ?", admin.UserID).Take(&key).Error; err != nil {
		t.Fatal(err)
	}
	r := &routingRepo{data: repo.data}
	makePolicy := func(id int64, ids ...int64) *biz.RoutingPolicy {
		t.Helper()
		p, err := r.Create(ctx, &biz.RoutingPolicy{ID: id, Name: "policy", Version: 1, Priority: 100, Status: biz.RoutingStatusActive, APIKeyScope: biz.RoutingAPIKeyScopeSelected, FallbackMode: biz.FallbackModeAuto, CreatedAt: time.Now(), UpdatedAt: time.Now()}, ids)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := makePolicy(11, key.ID)
	b := makePolicy(12)
	results := make(chan error, 2)
	start := make(chan struct{})
	for _, name := range []string{"edit A", "edit B"} {
		go func() {
			p := *a
			p.Name = name
			p.Version++
			<-start
			_, err := r.Update(ctx, &p, []int64{key.ID})
			results <- err
		}()
	}
	close(start)
	wins := 0
	for range 2 {
		if err := <-results; err == nil {
			wins++
		} else if apierr.From(err).Code != apierr.Conflict {
			t.Fatal(err)
		}
	}
	if wins != 1 {
		t.Fatalf("concurrent updates succeeded %d times", wins)
	}
	if err = r.Bind(ctx, b.ID, key.ID, b.Version); err != nil {
		t.Fatal(err)
	}
	a.Version = 3
	if _, err = r.Update(ctx, a, []int64{key.ID}); err == nil || apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("stale policy took back key: %v", err)
	}
	if err = r.Unbind(ctx, a.ID, key.ID); err == nil || apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("stale unbind: %v", err)
	}
	actual, err := r.GetPolicyForAPIKey(ctx, key.ID)
	if err != nil || actual == nil || actual.ID != b.ID || actual.Version != 2 {
		t.Fatalf("rebind: %+v, %v", actual, err)
	}
	if err = r.Unbind(ctx, b.ID, key.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = r.SetStatus(ctx, b.ID, biz.RoutingStatusPaused, 2); err == nil || apierr.From(err).Code != apierr.Conflict {
		t.Fatalf("stale status: %v", err)
	}
}
