package biz

import (
	"context"
	"testing"
)

type billingRepoFake struct{ query BillingRecordsQuery }

func (r *billingRepoFake) ListRecords(_ context.Context, query BillingRecordsQuery) ([]*BillingRecord, int64, error) {
	r.query = query
	return nil, 0, nil
}

func TestBillingRecordsScopesMembersAndLeavesAdminsGlobal(t *testing.T) {
	for _, test := range []struct {
		name       string
		role       string
		wantUserID bool
	}{{"member", RoleMember, true}, {"admin", RoleAdmin, false}} {
		t.Run(test.name, func(t *testing.T) {
			repo := &billingRepoFake{}
			identity := NewIdentityUsecase(routingIdentityRepo{test.role})
			_, _, err := NewBillingUsecase(repo, identity).ListRecords(context.Background(), 7, "month", "2026-03-08", "2026-04-02", 0, 20)
			if err != nil {
				t.Fatal(err)
			}
			if (repo.query.UserID != nil) != test.wantUserID {
				t.Fatalf("user scope=%v, want=%v", repo.query.UserID, test.wantUserID)
			}
		})
	}
}

func TestBillingRecordsRejectsInvalidCalendarRange(t *testing.T) {
	repo := &billingRepoFake{}
	identity := NewIdentityUsecase(routingIdentityRepo{RoleAdmin})
	for _, args := range [][3]string{{"week", "2026-01-01", "2026-01-02"}, {"day", "bad", "2026-01-02"}, {"month", "2026-02-02", "2026-02-01"}} {
		if _, _, err := NewBillingUsecase(repo, identity).ListRecords(context.Background(), 7, args[0], args[1], args[2], 0, 20); err == nil {
			t.Fatalf("expected error for %v", args)
		}
	}
}
