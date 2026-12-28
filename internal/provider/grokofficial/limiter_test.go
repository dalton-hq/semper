package grokofficial

import (
	"fmt"
	"testing"
	"time"
)

var t0 = time.Date(2026, 11, 17, 9, 0, 0, 0, time.UTC)

func TestLimiterKeepsUnderGrokBotsCaps(t *testing.T) {
	l := NewLimiter(3, 2) // 3 an hour in all, 2 per routine
	ok := func(routine string, at time.Time) bool { okay, _ := l.Take(routine, at); return okay }
	if !ok("a", t0) || !ok("a", t0.Add(time.Minute)) {
		t.Fatal("the first two runs of a routine are allowed")
	}
	if allowed, again := l.Take("a", t0.Add(2*time.Minute)); allowed || !again.Equal(t0.Add(time.Hour)) {
		t.Errorf("third run of a = %v, again at %s; want refused until the first leaves the hour", allowed, again)
	}
	if !ok("b", t0.Add(3*time.Minute)) {
		t.Fatal("another routine still has room")
	}
	if allowed, again := l.Take("c", t0.Add(4*time.Minute)); allowed || !again.Equal(t0.Add(time.Hour)) {
		t.Errorf("fourth run in all = %v, %s; want the account cap", allowed, again)
	}
	// An hour after the first run, there is room again.
	if !ok("a", t0.Add(time.Hour)) {
		t.Error("the hour moved on: a has room")
	}
}

func TestLimiterDefaultsAreGrokBotsDocumentedCaps(t *testing.T) {
	l := NewLimiter(0, 0)
	for i := range PerRoutinePerHour {
		if ok, _ := l.Take("a", t0.Add(time.Duration(i)*time.Second)); !ok {
			t.Fatalf("run %d refused", i+1)
		}
	}
	if ok, _ := l.Take("a", t0.Add(time.Hour-time.Second)); ok {
		t.Error("run 201 of one routine in an hour was allowed")
	}
	for i := range AccountPerHour - PerRoutinePerHour {
		if ok, _ := l.Take(fmt.Sprintf("r%d", i), t0.Add(time.Minute)); !ok {
			t.Fatalf("account run %d refused", PerRoutinePerHour+i+1)
		}
	}
	if ok, _ := l.Take("z", t0.Add(2*time.Minute)); ok {
		t.Error("run 301 in an hour was allowed")
	}
}
