package biz

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/log"
)

func TestCompleteTrendPointsFillsEveryIntersectingDayBucket(t *testing.T) {
	rng := UsageRange{
		From: time.Date(2026, time.July, 21, 16, 46, 0, 0, time.UTC),
		To:   time.Date(2026, time.July, 28, 16, 46, 0, 0, time.UTC),
	}
	points := []TrendPoint{{
		Ts:    time.Date(2026, time.July, 28, 0, 0, 0, 0, time.UTC),
		Value: 12,
	}}

	got := completeTrendPoints(points, rng, "day", "requests")
	if len(got) != 8 {
		t.Fatalf("len(completeTrendPoints()) = %d, want 8", len(got))
	}
	for index, point := range got {
		wantTime := time.Date(2026, time.July, 21+index, 0, 0, 0, 0, time.UTC)
		if !point.Ts.Equal(wantTime) {
			t.Errorf("point[%d].Ts = %s, want %s", index, point.Ts, wantTime)
		}
		wantValue := float64(0)
		if index == 7 {
			wantValue = 12
		}
		if point.Value != wantValue {
			t.Errorf("point[%d].Value = %v, want %v", index, point.Value, wantValue)
		}
	}
}

func TestCompleteTrendPointsHandlesEmptyExactBoundaryAndMoney(t *testing.T) {
	rng := UsageRange{
		From: time.Date(2026, time.July, 27, 0, 0, 0, 0, time.UTC),
		To:   time.Date(2026, time.July, 28, 0, 0, 0, 0, time.UTC),
	}

	got := completeTrendPoints(nil, rng, "hour", "cost_usd")
	if len(got) != 24 {
		t.Fatalf("len(completeTrendPoints()) = %d, want 24", len(got))
	}
	for index, point := range got {
		wantTime := rng.From.Add(time.Duration(index) * time.Hour)
		if !point.Ts.Equal(wantTime) || point.Value != 0 || point.ValueExact != "0" {
			t.Errorf("point[%d] = %+v, want time %s with exact zero", index, point, wantTime)
		}
	}
}

func TestCompleteTrendPointsUsesMondayUTCWeekBuckets(t *testing.T) {
	rng := UsageRange{
		From: time.Date(2026, time.July, 26, 12, 0, 0, 0, time.UTC),
		To:   time.Date(2026, time.August, 4, 12, 0, 0, 0, time.UTC),
	}

	got := completeTrendPoints(nil, rng, "week", "requests")
	want := []time.Time{
		time.Date(2026, time.July, 20, 0, 0, 0, 0, time.UTC),
		time.Date(2026, time.July, 27, 0, 0, 0, 0, time.UTC),
		time.Date(2026, time.August, 3, 0, 0, 0, 0, time.UTC),
	}
	if len(got) != len(want) {
		t.Fatalf("len(completeTrendPoints()) = %d, want %d", len(got), len(want))
	}
	for index := range want {
		if !got[index].Ts.Equal(want[index]) {
			t.Errorf("point[%d].Ts = %s, want %s", index, got[index].Ts, want[index])
		}
	}
}

func TestUsageTrendReturnsCompleteSeriesForSuccessfulEmptyQuery(t *testing.T) {
	wsRepo := newWorkspaceTestRepo()
	wsRepo.roles[[2]int64{7, 9}] = RoleMember
	ws := NewWorkspaceUsecase(wsRepo, nil, nil, nil, nil, log.NewStdLogger(io.Discard))
	rng := UsageRange{
		From: time.Date(2026, time.July, 27, 16, 46, 0, 0, time.UTC),
		To:   time.Date(2026, time.July, 28, 16, 46, 0, 0, time.UTC),
	}

	points, unit, err := NewUsageUsecase(
		&scopeUsageRepo{},
		ws,
		nil,
		log.NewStdLogger(io.Discard),
	).Trend(context.Background(), 7, 9, rng, "day", "requests")
	if err != nil {
		t.Fatal(err)
	}
	if unit != "count" || len(points) != 2 {
		t.Fatalf("Trend() unit=%q points=%+v, want count and two zero day buckets", unit, points)
	}
}
