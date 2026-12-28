package reactors

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// wallClock is a wall clock a test moves by hand.
type wallClock struct {
	mu  sync.Mutex
	now time.Time
}

func (w *wallClock) Now() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.now
}

func (w *wallClock) set(t time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = t
}

// TestATimerThatFiresEarlyWaitsOutTheRest is the run that stayed "running"
// for five hours (seen live on 2026-12-15): its quiet timer fired 16 ms
// before its due time by the wall clock, the clock input was recorded with an
// earlier time than its due, the reducer read it as not due yet, and nothing
// armed it again. Go's timers run on the monotonic clock and due times are
// wall times, so an early fire is normal. The reactor now waits out the rest
// and records the input once, never early (DECISIONS 296).
func TestATimerThatFiresEarlyWaitsOutTheRest(t *testing.T) {
	ft := &fakeTimers{}
	clock := &wallClock{now: t0}
	var mu sync.Mutex
	var calls []clockCall
	var recordedAt []time.Time
	tm := NewTimers(TimersOptions{
		Record: func(_ context.Context, p provider.ID, c engine.ClockInput) error {
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, clockCall{p, c})
			recordedAt = append(recordedAt, clock.Now())
			return nil
		},
		Now:   clock.Now,
		After: ft.after,
	})
	defer tm.Stop()

	tm.Notify([]engine.Event{runEvent(engine.RunRunning, t0)})
	due := t0.Add(engine.QuietClose)

	// The timer fires 16 ms early by the wall clock.
	clock.set(due.Add(-16 * time.Millisecond))
	ft.fireAll()
	if len(calls) != 0 {
		t.Fatalf("recorded %d clock inputs before their due time, want none", len(calls))
	}
	live := ft.live()
	if len(live) != 1 || live[0].d != 16*time.Millisecond {
		t.Fatalf("timers after an early fire = %+v, want one for the 16 ms left", live)
	}

	clock.set(due.Add(time.Millisecond))
	ft.fireAll()
	if len(calls) != 1 {
		t.Fatalf("clock inputs = %d, want 1 once due", len(calls))
	}
	if c := calls[0]; c.c.Reason != engine.ClockQuiet || c.c.RunID != "run_1" || !c.c.Due.Equal(due) || recordedAt[0].Before(due) {
		t.Errorf("clock input = %+v recorded at %v, want quiet for run_1 due %v, recorded at or after it", c, recordedAt[0], due)
	}
	if n := len(ft.live()); n != 0 {
		t.Errorf("%d timers left after the input was recorded", n)
	}
}

// TestAnEarlyFireOfAReplacedTimerRecordsNothing: new activity moved the
// deadline while an old timer was firing early; only the new one counts.
func TestAnEarlyFireOfAReplacedTimerRecordsNothing(t *testing.T) {
	ft := &fakeTimers{}
	clock := &wallClock{now: t0}
	var calls []clockCall
	tm := NewTimers(TimersOptions{
		Record: func(_ context.Context, p provider.ID, c engine.ClockInput) error {
			calls = append(calls, clockCall{p, c})
			return nil
		},
		Now:   clock.Now,
		After: ft.after,
	})
	defer tm.Stop()

	tm.Notify([]engine.Event{runEvent(engine.RunRunning, t0)})
	old := ft.live()[0]
	tm.Notify([]engine.Event{runEvent(engine.RunRunning, t0.Add(4*time.Minute))})
	clock.set(t0.Add(engine.QuietClose - time.Millisecond))
	old.fn() // the old timer was already running when it was replaced
	if len(calls) != 0 {
		t.Fatalf("an early fire of a replaced timer recorded %+v", calls)
	}
	live := ft.live()
	if len(live) != 1 || live[0].d != 14*time.Minute {
		t.Fatalf("timers = %+v, want only the new one, at 14 min", live)
	}
}

// TestAnEarlyNoteEndWaitsToo: the same holds for every reason, such as the
// end of a pinned note.
func TestAnEarlyNoteEndWaitsToo(t *testing.T) {
	ft := &fakeTimers{}
	clock := &wallClock{now: t0}
	var calls []clockCall
	tm := NewTimers(TimersOptions{
		Record: func(_ context.Context, p provider.ID, c engine.ClockInput) error {
			calls = append(calls, clockCall{p, c})
			return nil
		},
		Now:   clock.Now,
		After: ft.after,
	})
	defer tm.Stop()

	until := t0.Add(2 * time.Hour)
	tm.Notify([]engine.Event{noteEvent(engine.EvNotePinned, &until, false)})
	clock.set(until.Add(-3 * time.Millisecond))
	ft.fireAll()
	if len(calls) != 0 {
		t.Fatalf("a note's end was recorded early: %+v", calls)
	}
	clock.set(until)
	ft.fireAll()
	if len(calls) != 1 || calls[0].c.Reason != engine.ClockNoteUntil || !calls[0].c.Due.Equal(until) {
		t.Fatalf("clock inputs = %+v, want the note's end once, at its date", calls)
	}
}
