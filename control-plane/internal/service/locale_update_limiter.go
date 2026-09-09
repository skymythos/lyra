package service

import (
	"container/list"
	"sync"
	"time"
)

const (
	localeUpdateLimiterCapacity = 10_000
	localeUpdateLimit           = 2
	localeUpdateWindow          = time.Minute
)

// localeUpdateLimiter is a per-process last line of defence for the locale
// update endpoint. It bounds repeated writes even when shared dependencies are
// degraded.
type localeUpdateLimiter struct {
	mu       sync.Mutex
	capacity int
	limit    int
	window   time.Duration
	now      func() time.Time
	lru      *list.List
	entries  map[int64]*list.Element
}

type localeUpdateLimitEntry struct {
	userID    int64
	allowedAt []time.Time
}

func newDefaultLocaleUpdateLimiter() *localeUpdateLimiter {
	return newLocaleUpdateLimiter(
		localeUpdateLimiterCapacity,
		localeUpdateLimit,
		localeUpdateWindow,
		time.Now,
	)
}

func newLocaleUpdateLimiter(capacity, limit int, window time.Duration, now func() time.Time) *localeUpdateLimiter {
	if capacity < 1 || limit < 1 || window <= 0 || now == nil {
		return nil
	}
	return &localeUpdateLimiter{
		capacity: capacity,
		limit:    limit,
		window:   window,
		now:      now,
		lru:      list.New(),
		entries:  make(map[int64]*list.Element, capacity),
	}
}

// Allow returns whether this user may enter the locale update handler and, on
// rejection, how long remains until the oldest admitted call leaves the strict
// rolling window.
func (l *localeUpdateLimiter) Allow(userID int64) (bool, time.Duration) {
	if l == nil || userID <= 0 {
		return false, localeUpdateWindow
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	element, ok := l.entries[userID]
	if !ok {
		if l.lru.Len() >= l.capacity {
			oldest := l.lru.Back()
			if oldest != nil {
				delete(l.entries, oldest.Value.(*localeUpdateLimitEntry).userID)
				l.lru.Remove(oldest)
			}
		}
		entry := &localeUpdateLimitEntry{
			userID:    userID,
			allowedAt: make([]time.Time, 0, l.limit),
		}
		element = l.lru.PushFront(entry)
		l.entries[userID] = element
	} else {
		l.lru.MoveToFront(element)
	}

	entry := element.Value.(*localeUpdateLimitEntry)
	active := entry.allowedAt[:0]
	for _, admittedAt := range entry.allowedAt {
		if admittedAt.Add(l.window).After(now) {
			active = append(active, admittedAt)
		}
	}
	entry.allowedAt = active

	if len(entry.allowedAt) < l.limit {
		entry.allowedAt = append(entry.allowedAt, now)
		return true, 0
	}

	retryAfter := entry.allowedAt[0].Add(l.window).Sub(now)
	if retryAfter < 0 {
		retryAfter = 0
	}
	return false, retryAfter
}
