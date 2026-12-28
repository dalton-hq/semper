package grokofficial

import (
	"sync"
	"time"
)

// Grok Bot's documented caps on routine runs: "all of your routines together
// can run up to 300 times an hour, and each routine up to 200 times an hour"
// (docs.x.ai, Skills and routines, Rate limits). A run past either fails and
// is not retried, so Semper stops before it.
const (
	AccountPerHour    = 300
	PerRoutinePerHour = 200
)

// Limiter keeps Semper's webhook calls under Grok Bot's hourly caps, over a
// sliding hour. It only counts Semper's own calls: runs started elsewhere
// (schedules, other senders) share Grok Bot's caps, so Grok Bot can still
// refuse first. It lives in memory: a restart forgets the last hour.
type Limiter struct {
	mu         sync.Mutex
	account    int
	perRoutine int
	all        []time.Time
	byRoutine  map[string][]time.Time
}

// NewLimiter returns a limiter with the given caps; 0 takes Grok Bot's.
func NewLimiter(account, perRoutine int) *Limiter {
	if account <= 0 {
		account = AccountPerHour
	}
	if perRoutine <= 0 {
		perRoutine = PerRoutinePerHour
	}
	return &Limiter{account: account, perRoutine: perRoutine, byRoutine: map[string][]time.Time{}}
}

// Take counts one run of routine at now when both caps have room. When not,
// it counts nothing and says when there is room again.
func (l *Limiter) Take(routine string, now time.Time) (bool, time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	since := now.Add(-time.Hour)
	l.all = within(l.all, since)
	mine := within(l.byRoutine[routine], since)
	l.byRoutine[routine] = mine
	switch {
	case len(mine) >= l.perRoutine:
		return false, mine[len(mine)-l.perRoutine].Add(time.Hour)
	case len(l.all) >= l.account:
		return false, l.all[len(l.all)-l.account].Add(time.Hour)
	}
	l.all = append(l.all, now)
	l.byRoutine[routine] = append(mine, now)
	return true, time.Time{}
}

// within drops the times at or before since; times are in order.
func within(ts []time.Time, since time.Time) []time.Time {
	i := 0
	for i < len(ts) && !ts[i].After(since) {
		i++
	}
	return ts[i:]
}
