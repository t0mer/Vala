package telegram

import (
	"sync"
	"time"
)

const (
	strangerRepliesPerDay = 3
	// maxTracked bounds the memory strangers can make Vala use.
	maxTracked = 10000
)

// dailyLimit allows a number of events per key per day. It is kept in memory:
// strangers are not stored.
type dailyLimit struct {
	mu    sync.Mutex
	max   int
	now   func() time.Time
	day   string
	count map[int64]int
}

func newDailyLimit(maximum int, now func() time.Time) *dailyLimit {
	return &dailyLimit{max: maximum, now: now, count: map[int64]int{}}
}

func (l *dailyLimit) allow(key int64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if day := l.now().UTC().Format(time.DateOnly); day != l.day {
		l.day = day
		clear(l.count)
	}
	n, seen := l.count[key]
	if n >= l.max || (!seen && len(l.count) >= maxTracked) {
		return false
	}
	l.count[key] = n + 1
	return true
}
