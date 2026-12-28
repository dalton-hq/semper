package reactors

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

var t0 = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)

// fakeTimers records scheduled callbacks so a test can fire them. With a
// clock, firing a timer moves the clock to its time first, as a real timer
// fires once its time came.
type fakeTimers struct {
	mu      sync.Mutex
	pending map[int]*fakeTimer
	next    int
	clock   *wallClock
}

type fakeTimer struct {
	f       *fakeTimers
	id      int
	d       time.Duration
	at      time.Time // on the clock, when there is one
	fn      func()
	stopped bool
}

func (t *fakeTimer) Stop() bool {
	t.f.mu.Lock()
	defer t.f.mu.Unlock()
	t.stopped = true
	delete(t.f.pending, t.id)
	return true
}

func (f *fakeTimers) after(d time.Duration, fn func()) Stopper {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	t := &fakeTimer{f: f, id: f.next, d: d, fn: fn}
	if f.clock != nil {
		t.at = f.clock.Now().Add(d)
	}
	if f.pending == nil {
		f.pending = map[int]*fakeTimer{}
	}
	f.pending[t.id] = t
	return t
}

func (f *fakeTimers) live() []*fakeTimer {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*fakeTimer
	for _, t := range f.pending {
		out = append(out, t)
	}
	return out
}

func (f *fakeTimers) fireAll() {
	for _, t := range f.live() {
		t.Stop()
		if f.clock != nil && t.at.After(f.clock.Now()) {
			f.clock.set(t.at)
		}
		t.fn()
	}
}

type clockCall struct {
	p provider.ID
	c engine.ClockInput
}

func newTimers() (*Timers, *fakeTimers, *[]clockCall) {
	clock := &wallClock{now: t0}
	ft := &fakeTimers{clock: clock}
	var calls []clockCall
	var mu sync.Mutex
	tm := NewTimers(TimersOptions{
		Record: func(_ context.Context, p provider.ID, c engine.ClockInput) error {
			mu.Lock()
			defer mu.Unlock()
			calls = append(calls, clockCall{p, c})
			return nil
		},
		Now:   clock.Now,
		After: ft.after,
	})
	return tm, ft, &calls
}

func runEvent(state string, last time.Time) engine.Event {
	return engine.Event{Type: engine.EvRunUpdated, Run: &engine.RunRow{ID: "run_1", Provider: "hermes", BotID: "b1", State: state, LastActivityAt: last}}
}

func TestARunningRunGetsAQuietTimer(t *testing.T) {
	tm, ft, calls := newTimers()
	tm.Notify([]engine.Event{runEvent(engine.RunRunning, t0.Add(-3*time.Minute))})
	live := ft.live()
	if len(live) != 1 || live[0].d != 7*time.Minute {
		t.Fatalf("timers = %d, want one in 7 min (10 min after the last activity)", len(live))
	}
	ft.fireAll()
	if len(*calls) != 1 {
		t.Fatalf("clock inputs = %d, want 1", len(*calls))
	}
	c := (*calls)[0]
	if c.p != "hermes" || c.c.Reason != engine.ClockQuiet || c.c.RunID != "run_1" || !c.c.Due.Equal(t0.Add(7*time.Minute)) {
		t.Errorf("clock input = %+v", c)
	}
}

func TestNewActivityReschedulesAndClosingCancels(t *testing.T) {
	tm, ft, _ := newTimers()
	tm.Notify([]engine.Event{runEvent(engine.RunRunning, t0)})
	tm.Notify([]engine.Event{runEvent(engine.RunRunning, t0.Add(4*time.Minute))})
	if live := ft.live(); len(live) != 1 || live[0].d != 14*time.Minute {
		t.Fatalf("after new activity: %d timers, want one at 14 min", len(live))
	}
	tm.Notify([]engine.Event{runEvent(engine.RunSucceeded, t0.Add(4*time.Minute))})
	if live := ft.live(); len(live) != 0 {
		t.Errorf("a closed run still has %d timers", len(live))
	}
	tm.Notify([]engine.Event{runEvent(engine.RunWaitingHuman, t0)})
	if live := ft.live(); len(live) != 0 {
		t.Errorf("a waiting run got %d timers: waiting runs do not quiet-close", len(live))
	}
}

func askEvent(kind string, state string) engine.Event {
	return engine.Event{Type: engine.EvInterruptRaised, Interrupt: &engine.InterruptRow{
		ID: "int_1", Kind: engine.KindApproval, ApprovalKind: kind, State: state, Provider: "hermes", CreatedAt: t0.Add(-time.Hour)}}
}

func TestExpiringAsksGetA24HourTimer(t *testing.T) {
	tm, ft, calls := newTimers()
	tm.Notify([]engine.Event{askEvent("email_draft", engine.IntOpen)})
	if live := ft.live(); len(live) != 1 || live[0].d != 23*time.Hour {
		t.Fatalf("timers = %d, want one in 23 h", len(live))
	}
	ft.fireAll()
	if c := (*calls)[0]; c.c.Reason != engine.ClockAskExpiry || c.c.InterruptID != "int_1" || !c.c.Due.Equal(t0.Add(23*time.Hour)) {
		t.Errorf("clock input = %+v", c)
	}

	tm2, ft2, _ := newTimers()
	tm2.Notify([]engine.Event{askEvent("choice", engine.IntOpen)})
	if len(ft2.live()) != 0 {
		t.Error("a choice does not expire")
	}
	tm2.Notify([]engine.Event{askEvent("connect", engine.IntOpen)})
	tm2.Notify([]engine.Event{askEvent("connect", engine.IntResolved)})
	if len(ft2.live()) != 0 {
		t.Error("a resolved ask still has a timer")
	}
}

func snoozeEvent(state string, until *time.Time) engine.Event {
	return engine.Event{Type: engine.EvInterruptSnoozed, Interrupt: &engine.InterruptRow{
		ID: "int_2", Kind: engine.KindQuestion, State: state, Provider: "hermes", CreatedAt: t0.Add(-time.Hour), SnoozedUntil: until}}
}

func TestASnoozeEndsOnItsTimerAndLeavingTheSnoozeCancelsIt(t *testing.T) {
	tm, ft, calls := newTimers()
	until := t0.Add(time.Hour)
	tm.Notify([]engine.Event{snoozeEvent(engine.IntSnoozed, &until)})
	if live := ft.live(); len(live) != 1 || live[0].d != time.Hour {
		t.Fatalf("timers = %d, want one in 1 h", len(live))
	}
	ft.fireAll()
	if c := (*calls)[0]; c.p != "hermes" || c.c.Reason != engine.ClockSnooze || c.c.InterruptID != "int_2" || !c.c.Due.Equal(until) {
		t.Errorf("clock input = %+v", c)
	}

	tm2, ft2, _ := newTimers()
	tm2.Notify([]engine.Event{snoozeEvent(engine.IntSnoozed, &until)})
	tm2.Notify([]engine.Event{snoozeEvent(engine.IntDismissed, &until)})
	if n := len(ft2.live()); n != 0 {
		t.Errorf("a dismissed interrupt still has %d timers", n)
	}
	tm2.Notify([]engine.Event{snoozeEvent(engine.IntSnoozed, &until)})
	tm2.Notify([]engine.Event{snoozeEvent(engine.IntOpen, nil)})
	if n := len(ft2.live()); n != 0 {
		t.Errorf("an open interrupt still has %d timers", n)
	}

	// On start, a snooze that ended while Semper was off ends at once.
	tm3, ft3, _ := newTimers()
	past := t0.Add(-time.Minute)
	tm3.Rebuild(nil, []engine.InterruptRow{{ID: "int_3", Kind: engine.KindFailedRun, State: engine.IntSnoozed, Provider: "hermes", SnoozedUntil: &past}})
	if live := ft3.live(); len(live) != 1 || live[0].d != 0 {
		t.Errorf("after a rebuild: %d timers, want one due now", len(live))
	}
}

// TestHermesApprovalsGetATimerAtTheirDeadline: Hermes denies an approval
// nobody answered after its timeout, so Semper marks it expired then.
func TestHermesApprovalsGetATimerAtTheirDeadline(t *testing.T) {
	tm, ft, calls := newTimers()
	d := t0.Add(5 * time.Minute)
	tm.Notify([]engine.Event{{Type: engine.EvInterruptRaised, Interrupt: &engine.InterruptRow{
		ID: "int_h", Kind: engine.KindApproval, ApprovalKind: "permission", State: engine.IntOpen, Provider: "hermes", CreatedAt: t0, DeadlineAt: &d}}})
	if live := ft.live(); len(live) != 1 || live[0].d != 5*time.Minute {
		t.Fatalf("timers = %+v, want one in 5 min", live)
	}
	ft.fireAll()
	if c := (*calls)[0]; c.p != "hermes" || c.c.Reason != engine.ClockAskExpiry || !c.c.Due.Equal(d) {
		t.Errorf("clock input = %+v", c)
	}
}

func TestRebuildFiresOverdueTimersAtOnceWithTheirDueTime(t *testing.T) {
	tm, ft, calls := newTimers()
	tm.Rebuild(
		[]engine.RunRow{{ID: "run_old", Provider: "hermes", State: engine.RunRunning, LastActivityAt: t0.Add(-2 * time.Hour)}},
		[]engine.InterruptRow{{ID: "int_new", Kind: engine.KindApproval, ApprovalKind: "email_draft", State: engine.IntOpen, Provider: "hermes", CreatedAt: t0}},
	)
	var overdue, later int
	for _, l := range ft.live() {
		if l.d == 0 {
			overdue++
		} else if l.d == 24*time.Hour {
			later++
		}
	}
	if overdue != 1 || later != 1 {
		t.Fatalf("overdue %d, later %d; want 1 and 1", overdue, later)
	}
	ft.fireAll()
	for _, c := range *calls {
		if c.c.RunID == "run_old" && !c.c.Due.Equal(t0.Add(-2*time.Hour+10*time.Minute)) {
			t.Errorf("overdue due = %v, want its own due time", c.c.Due)
		}
	}
}

func TestStopCancelsEverything(t *testing.T) {
	tm, ft, _ := newTimers()
	tm.Notify([]engine.Event{runEvent(engine.RunRunning, t0), askEvent("email_draft", engine.IntOpen)})
	tm.Stop()
	if n := len(ft.live()); n != 0 {
		t.Errorf("%d timers left after Stop", n)
	}
}

func noteEvent(typ string, until *time.Time, removed bool) engine.Event {
	n := &engine.NoteRow{ID: "note_1", Text: "Freeze deploys.", Scope: engine.NoteEveryone, Until: until, PinnedAt: t0}
	if removed {
		at := t0
		n.RemovedAt = &at
	}
	return engine.Event{Type: typ, Note: n}
}

// TestANoteEndsAtItsDate: a pinned note with an end date gets a note_until
// timer, so the reducer removes it without reading the clock (DECISIONS 110).
func TestANoteEndsAtItsDate(t *testing.T) {
	tm, ft, calls := newTimers()
	defer tm.Stop()
	until := t0.Add(2 * time.Hour)
	tm.Notify([]engine.Event{noteEvent(engine.EvNotePinned, &until, false)})
	live := ft.live()
	if len(live) != 1 || live[0].d != 2*time.Hour {
		t.Fatalf("timers = %v, want one in 2 h", live)
	}
	ft.fireAll()
	if len(*calls) != 1 || (*calls)[0].c.Reason != engine.ClockNoteUntil || (*calls)[0].c.NoteID != "note_1" || !(*calls)[0].c.Due.Equal(until) {
		t.Errorf("calls = %+v, want note_until for note_1 at its end", *calls)
	}

	// No end date, or removed before it: no timer.
	tm.Notify([]engine.Event{noteEvent(engine.EvNotePinned, &until, false), noteEvent(engine.EvNoteRemoved, &until, true)})
	if live := ft.live(); len(live) != 0 {
		t.Errorf("timers after removal = %d, want none", len(live))
	}
	tm.Notify([]engine.Event{noteEvent(engine.EvNotePinned, nil, false)})
	if live := ft.live(); len(live) != 0 {
		t.Errorf("timers for a note with no end = %d, want none", len(live))
	}

	// On start, Rebuild schedules the notes still pinned.
	removed := *noteEvent(engine.EvNoteRemoved, &until, true).Note
	removed.ID = "note_2"
	tm.RebuildNotes([]engine.NoteRow{*noteEvent(engine.EvNotePinned, &until, false).Note, removed})
	if live := ft.live(); len(live) != 1 {
		t.Errorf("timers after rebuild = %d, want one", len(live))
	}
}

// TestKeepGoingWakesAtItsTime: an agent that keeps going gets one timer at
// the time the reducer named; turned off, or nothing due, it has none.
func TestKeepGoingWakesAtItsTime(t *testing.T) {
	tm, ft, calls := newTimers()
	defer tm.Stop()
	wake := t0.Add(30 * time.Minute)
	row := engine.KeepGoingRow{Provider: "hermes", BotID: "b1", On: true, WakeAt: &wake}
	tm.Notify([]engine.Event{{Type: engine.EvKeepGoingUpdated, KeepGoing: &row}})
	live := ft.live()
	if len(live) != 1 || live[0].d != 30*time.Minute {
		t.Fatalf("timers = %v, want one in 30 minutes", live)
	}
	// A new time replaces it.
	sooner := t0.Add(2 * time.Minute)
	row.WakeAt = &sooner
	tm.Notify([]engine.Event{{Type: engine.EvKeepGoingUpdated, KeepGoing: &row}})
	if live := ft.live(); len(live) != 1 || live[0].d != 2*time.Minute {
		t.Fatalf("timers = %v, want one in 2 minutes", live)
	}
	ft.fireAll()
	if len(*calls) != 1 || (*calls)[0].p != "hermes" || (*calls)[0].c.Reason != engine.ClockKeepGoing || (*calls)[0].c.BotID != "b1" ||
		!(*calls)[0].c.Due.Equal(sooner) {
		t.Errorf("calls = %+v", *calls)
	}
	for _, off := range []engine.KeepGoingRow{
		{Provider: "hermes", BotID: "b1", On: false, WakeAt: &wake},
		{Provider: "hermes", BotID: "b1", On: true},
	} {
		tm.Notify([]engine.Event{{Type: engine.EvKeepGoingUpdated, KeepGoing: &engine.KeepGoingRow{Provider: "hermes", BotID: "b1", On: true, WakeAt: &wake}}})
		tm.Notify([]engine.Event{{Type: engine.EvKeepGoingUpdated, KeepGoing: &off}})
		if live := ft.live(); len(live) != 0 {
			t.Errorf("timers for %+v = %d, want none", off, len(live))
		}
	}
	// On start, every row that keeps going and has a time.
	tm.RebuildKeepGoing([]engine.KeepGoingRow{row, {Provider: "hermes", BotID: "h1", On: false, WakeAt: &wake}})
	if live := ft.live(); len(live) != 1 {
		t.Errorf("timers after rebuild = %d, want one", len(live))
	}
}
