package biz

import (
	"context"
	"testing"
	"time"
)

type routingMetricsFake struct {
	policyID int64
	window   RoutingMetricsWindow
}

func (f *routingMetricsFake) QueryRoutingPolicy(_ context.Context, id int64, w RoutingMetricsWindow) (*RoutingMetricRaw, error) {
	f.policyID = id
	f.window = w
	return &RoutingMetricRaw{TotalHits: 2.6, Points: []RoutingMetricRawPoint{{Ts: w.To, Hits: 1.4}}}, nil
}
func TestRoutingMetricsUsesPolicyOnlyScope(t *testing.T) {
	_, repo, _ := routingUC(RoleAdmin)
	repo.policies[9] = &RoutingPolicy{ID: 9}
	metrics := &routingMetricsFake{}
	uc := NewRoutingMetricsUsecase(metrics, repo, NewIdentityUsecase(routingIdentityRepo{RoleAdmin}), nil)
	uc.now = func() time.Time { return time.Date(2026, 9, 12, 0, 0, 0, 0, time.UTC) }
	got, err := uc.Get(context.Background(), 1, 9, "1h", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if metrics.policyID != 9 || got.TotalHits != 3 || len(got.Points) != 1 || got.Points[0].Hits != 1 {
		t.Fatalf("got=%+v metrics=%+v", got, metrics)
	}
}
