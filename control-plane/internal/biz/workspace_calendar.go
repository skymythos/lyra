package biz

import (
	"fmt"
	"time"
)

// WorkspaceMonthWindow is one Workspace-local civil month represented by
// immutable UTC instants for storage and authoritative usage queries.
type WorkspaceMonthWindow struct {
	Timezone    string
	PeriodStart time.Time
	RangeStart  time.Time
	RangeEnd    time.Time
}

// ResolveWorkspaceMonth resolves now into the Workspace's configured IANA
// timezone. PeriodStart is the local civil YYYY-MM-01 identity encoded at UTC
// midnight; RangeStart/RangeEnd are the real UTC instants bounding that month.
func ResolveWorkspaceMonth(now time.Time, timezone string) (WorkspaceMonthWindow, error) {
	normalized, err := NormalizeWorkspaceTimezone(timezone)
	if err != nil {
		return WorkspaceMonthWindow{}, err
	}
	location, err := time.LoadLocation(normalized)
	if err != nil {
		return WorkspaceMonthWindow{}, fmt.Errorf("load workspace timezone %q: %w", normalized, err)
	}
	localNow := now.In(location)
	year, month, _ := localNow.Date()
	start, err := firstWorkspaceCivilInstant(year, month, 1, location)
	if err != nil {
		return WorkspaceMonthWindow{}, err
	}
	nextDate := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, 0)
	nextYear, nextMonth, _ := nextDate.Date()
	end, err := firstWorkspaceCivilInstant(nextYear, nextMonth, 1, location)
	if err != nil {
		return WorkspaceMonthWindow{}, err
	}
	return WorkspaceMonthWindow{
		Timezone:    normalized,
		PeriodStart: time.Date(year, month, 1, 0, 0, 0, 0, time.UTC),
		RangeStart:  start.UTC(),
		RangeEnd:    end.UTC(),
	}, nil
}

// firstWorkspaceCivilInstant finds the first real instant belonging to a civil
// date. This handles zones whose offset changes at midnight and fails closed if
// the entire civil date was skipped.
func firstWorkspaceCivilInstant(year int, month time.Month, day int, location *time.Location) (time.Time, error) {
	target := year*10000 + int(month)*100 + day
	anchor := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	from := anchor.Add(-36 * time.Hour)
	to := anchor.Add(36 * time.Hour)
	previous := from
	for probe := from; !probe.After(to); probe = probe.Add(time.Minute) {
		probeYear, probeMonth, probeDay := probe.In(location).Date()
		if probeYear*10000+int(probeMonth)*100+probeDay != target {
			previous = probe
			continue
		}
		low, high := previous, probe
		for high.Sub(low) > time.Nanosecond {
			middle := low.Add(high.Sub(low) / 2)
			middleYear, middleMonth, middleDay := middle.In(location).Date()
			if middleYear*10000+int(middleMonth)*100+middleDay < target {
				low = middle
			} else {
				high = middle
			}
		}
		return high, nil
	}
	return time.Time{}, fmt.Errorf("civil date does not exist in timezone %q", location.String())
}
