package reactors

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/store"
)

// clockTimers is the timers reactor on a clock the test moves, with fake
// timers that fire when the clock reaches them.
type clockTimers struct {
	t     *testing.T
	tm    *Timers
	ft    *fakeTimers
	mu    sync.Mutex
	now   time.Time
	set   map[*fakeTimer]time.Time // when each timer fires
	calls []engine.ClockInput
}

func newClockTimers(t *testing.T, now time.Time, record func(engine.ClockInput)) *clockTimers {
	ct := &clockTimers{t: t, ft: &fakeTimers{}, now: now, set: map[*fakeTimer]time.Time{}}
	ct.tm = NewTimers(TimersOptions{
		Record: func(_ context.Context, _ provider.ID, c engine.ClockInput) error {
			ct.mu.Lock()
			ct.calls = append(ct.calls, c)
			ct.mu.Unlock()
			if record != nil {
				record(c)
			}
			return nil
		},
		Now: func() time.Time { ct.mu.Lock(); defer ct.mu.Unlock(); return ct.now },
		After: func(d time.Duration, fn func()) Stopper {
			s := ct.ft.after(d, fn)
			ct.mu.Lock()
			ct.set[s.(*fakeTimer)] = ct.now.Add(d)
			ct.mu.Unlock()
			return s
		},
	})
	t.Cleanup(ct.tm.Stop)
	return ct
}

// advance moves the clock to `to`, firing every timer due by then, in order.
func (ct *clockTimers) advance(to time.Time) {
	for i := 0; i < 10000; i++ {
		var first *fakeTimer
		var when time.Time
		ct.mu.Lock()
		for _, ft := range ct.ft.live() {
			if w := ct.set[ft]; !w.After(to) && (first == nil || w.Before(when)) {
				first, when = ft, w
			}
		}
		if first == nil {
			ct.now = to
			ct.mu.Unlock()
			return
		}
		if when.After(ct.now) {
			ct.now = when
		}
		ct.mu.Unlock()
		first.Stop()
		first.fn()
	}
	ct.t.Fatal("timers keep firing")
}

func (ct *clockTimers) windows() []time.Time {
	ct.mu.Lock()
	defer ct.mu.Unlock()
	var out []time.Time
	for _, c := range ct.calls {
		if c.Reason == engine.ClockWindow {
			out = append(out, *c.WindowDue)
		}
	}
	return out
}

func dutyRow(id, schedule, zone string) engine.DutyRow {
	return engine.DutyRow{ID: id, Provider: "hermes", BotID: "b1", Name: id, Schedule: schedule, TimeZone: zone,
		Grace: 15 * time.Minute, Lookback: 2 * time.Hour, Expect: "receipt_ok"}
}

func defined(d engine.DutyRow) engine.Event {
	return engine.Event{Type: engine.EvDutyDefined, Duty: &d}
}

func rfc(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func sameUTC(t *testing.T, got []time.Time, want ...string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d windows %v, want %v", len(got), got, want)
	}
	for i := range want {
		if !got[i].Equal(rfc(want[i])) {
			t.Errorf("window %d = %s, want %s", i, got[i].UTC().Format(time.RFC3339), want[i])
		}
	}
}

func TestADutyWindowFiresAtItsDueTimePlusGrace(t *testing.T) {
	ct := newClockTimers(t, rfc("2026-11-13T09:00:00Z"), nil)
	ct.tm.Notify([]engine.Event{defined(dutyRow("blog-daily", "0 10 * * *", "UTC"))})
	ct.advance(rfc("2026-11-13T10:14:59Z"))
	if len(ct.calls) != 0 {
		t.Fatalf("fired early: %+v", ct.calls)
	}
	ct.advance(rfc("2026-11-13T10:15:00Z"))
	if len(ct.calls) != 1 {
		t.Fatalf("calls %+v", ct.calls)
	}
	c := ct.calls[0]
	if c.Reason != engine.ClockWindow || c.DutyID != "blog-daily" || !c.WindowDue.Equal(rfc("2026-11-13T10:00:00Z")) || !c.Due.Equal(rfc("2026-11-13T10:15:00Z")) {
		t.Errorf("clock %+v", c)
	}
	// Then the next day's.
	ct.advance(rfc("2026-11-15T12:00:00Z"))
	sameUTC(t, ct.windows(), "2026-11-13T10:00:00Z", "2026-11-14T10:00:00Z", "2026-11-15T10:00:00Z")
}

func TestAMetWindowNeedsNoTimer(t *testing.T) {
	ct := newClockTimers(t, rfc("2026-11-13T09:00:00Z"), nil)
	d := dutyRow("blog-daily", "0 10 * * *", "UTC")
	ct.tm.Notify([]engine.Event{defined(d)})
	met := engine.DutyWindowRow{DutyID: d.ID, DueAt: rfc("2026-11-13T10:00:00Z"), State: engine.WindowMet}
	ct.tm.Notify([]engine.Event{{Type: engine.EvDutyMet, Window: &met}})
	ct.advance(rfc("2026-11-14T11:00:00Z"))
	sameUTC(t, ct.windows(), "2026-11-14T10:00:00Z")
}

func TestARemovedOrPausedDutyStopsItsTimer(t *testing.T) {
	ct := newClockTimers(t, rfc("2026-11-13T09:00:00Z"), nil)
	a, b := dutyRow("a", "0 10 * * *", "UTC"), dutyRow("b", "0 10 * * *", "UTC")
	ct.tm.Notify([]engine.Event{defined(a), defined(b)})
	b.Paused = true
	ct.tm.Notify([]engine.Event{{Type: engine.EvDutyRemoved, Duty: &a}, defined(b)})
	ct.advance(rfc("2026-11-20T00:00:00Z"))
	if len(ct.calls) != 0 {
		t.Errorf("calls %+v", ct.calls)
	}
}

func TestAChangedScheduleMovesTheTimer(t *testing.T) {
	ct := newClockTimers(t, rfc("2026-11-13T09:00:00Z"), nil)
	d := dutyRow("blog-daily", "0 10 * * *", "UTC")
	ct.tm.Notify([]engine.Event{defined(d)})
	d.Schedule = "0 12 * * *"
	ct.tm.Notify([]engine.Event{defined(d)})
	ct.advance(rfc("2026-11-13T13:00:00Z"))
	sameUTC(t, ct.windows(), "2026-11-13T12:00:00Z")
}

func TestTimersAcrossDST(t *testing.T) {
	for _, c := range []struct {
		zone, from, to string
		want           []string
	}{
		// 09:00 every day, clocks forward then back.
		{"America/New_York", "2026-03-07T00:00:00Z", "2026-03-09T23:00:00Z", []string{"2026-03-07T14:00:00Z", "2026-03-08T13:00:00Z", "2026-03-09T13:00:00Z"}},
		{"America/New_York", "2026-10-31T00:00:00Z", "2026-11-02T23:00:00Z", []string{"2026-10-31T13:00:00Z", "2026-11-01T14:00:00Z", "2026-11-02T14:00:00Z"}},
		{"Asia/Jerusalem", "2026-03-26T00:00:00Z", "2026-03-28T23:00:00Z", []string{"2026-03-26T07:00:00Z", "2026-03-27T06:00:00Z", "2026-03-28T06:00:00Z"}},
		{"Asia/Jerusalem", "2026-10-24T00:00:00Z", "2026-10-26T23:00:00Z", []string{"2026-10-24T06:00:00Z", "2026-10-25T07:00:00Z", "2026-10-26T07:00:00Z"}},
	} {
		t.Run(c.zone+" "+c.from[:10], func(t *testing.T) {
			ct := newClockTimers(t, rfc(c.from), nil)
			ct.tm.Notify([]engine.Event{defined(dutyRow("d", "0 9 * * *", c.zone))})
			ct.advance(rfc(c.to))
			sameUTC(t, ct.windows(), c.want...)
			for _, call := range ct.calls {
				if !call.Due.Equal(call.WindowDue.Add(15 * time.Minute)) {
					t.Errorf("fires at %s for %s", call.Due, call.WindowDue)
				}
			}
		})
	}
	// 02:30 does not exist on 8 Mar in New York: no window that day.
	ct := newClockTimers(t, rfc("2026-03-07T00:00:00Z"), nil)
	ct.tm.Notify([]engine.Event{defined(dutyRow("d", "30 2 * * *", "America/New_York"))})
	ct.advance(rfc("2026-03-09T12:00:00Z"))
	sameUTC(t, ct.windows(), "2026-03-07T07:30:00Z", "2026-03-09T06:30:00Z")
}

func TestOnStartEachWindowSinceTheLastOneFiresOnceInOrder(t *testing.T) {
	ct := newClockTimers(t, rfc("2026-11-13T09:00:00Z"), nil)
	d := dutyRow("blog-daily", "0 10 * * *", "UTC")
	ct.tm.RebuildDuties([]engine.DutyRow{d}, map[string]time.Time{d.ID: rfc("2026-11-10T10:00:00Z")}, nil)
	ct.advance(rfc("2026-11-13T09:00:00Z"))
	sameUTC(t, ct.windows(), "2026-11-11T10:00:00Z", "2026-11-12T10:00:00Z")
	ct.advance(rfc("2026-11-13T10:15:00Z"))
	sameUTC(t, ct.windows(), "2026-11-11T10:00:00Z", "2026-11-12T10:00:00Z", "2026-11-13T10:00:00Z")
}

func TestCatchUpGoesBackSevenDaysAtMost(t *testing.T) {
	ct := newClockTimers(t, rfc("2026-11-13T09:00:00Z"), nil)
	d := dutyRow("blog-daily", "0 10 * * *", "UTC")
	ct.tm.RebuildDuties([]engine.DutyRow{d}, nil, nil)
	ct.advance(rfc("2026-11-13T09:00:00Z"))
	got := ct.windows()
	if len(got) != 7 || !got[0].Equal(rfc("2026-11-06T10:00:00Z")) || !got[6].Equal(rfc("2026-11-12T10:00:00Z")) {
		t.Errorf("caught up %v", got)
	}
	// Not before the duty became active.
	ct2 := newClockTimers(t, rfc("2026-11-13T09:00:00Z"), nil)
	d.ActiveFrom = rfc("2026-11-11T12:00:00Z")
	ct2.tm.RebuildDuties([]engine.DutyRow{d}, nil, nil)
	ct2.advance(rfc("2026-11-13T09:00:00Z"))
	sameUTC(t, ct2.windows(), "2026-11-12T10:00:00Z")
}

func TestAMissedWindowSetsTheHealthTimer(t *testing.T) {
	ct := newClockTimers(t, rfc("2026-11-13T10:15:00Z"), nil)
	d := dutyRow("blog-daily", "0 10 * * *", "UTC")
	ct.tm.Notify([]engine.Event{defined(d)})
	decided := rfc("2026-11-13T10:15:00Z")
	missed := engine.DutyWindowRow{DutyID: d.ID, DueAt: rfc("2026-11-13T10:00:00Z"), State: engine.WindowMissed, DecidedAt: &decided}
	ct.tm.Notify([]engine.Event{{Type: engine.EvDutyMissed, Window: &missed}})
	ct.advance(rfc("2026-11-14T10:14:00Z"))
	for _, c := range ct.calls {
		if c.Reason == engine.ClockHealth {
			t.Fatalf("health fired early: %+v", c)
		}
	}
	ct.advance(rfc("2026-11-14T10:15:00Z"))
	var health []engine.ClockInput
	for _, c := range ct.calls {
		if c.Reason == engine.ClockHealth {
			health = append(health, c)
		}
	}
	if len(health) != 1 || health[0].BotID != "b1" || !health[0].Due.Equal(rfc("2026-11-14T10:15:00Z")) {
		t.Errorf("health clocks %+v", health)
	}
	// On start, a window missed in the last 24 h sets it again.
	ct2 := newClockTimers(t, rfc("2026-11-13T12:00:00Z"), nil)
	ct2.tm.RebuildDuties([]engine.DutyRow{d}, map[string]time.Time{d.ID: missed.DueAt}, []engine.DutyWindowRow{missed})
	ct2.advance(rfc("2026-11-14T10:15:00Z"))
	n := 0
	for _, c := range ct2.calls {
		if c.Reason == engine.ClockHealth {
			n++
		}
	}
	if n != 1 {
		t.Errorf("health clocks after a start: %d", n)
	}
}

// TestDaemonDownOverADueTimeRaisesTheMissedInterruptOnStart: a duty saved,
// Semper stopped before its due time and started after its grace. The start
// rebuilds the timers from the database, and the missed interrupt is raised
// for the window it slept through (T2.3 acceptance).
func TestDaemonDownOverADueTimeRaisesTheMissedInterruptOnStart(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "semper.db"), store.Options{NormalizeVersion: engine.NormalizerVersion})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := rfc("2026-11-13T08:00:00Z")
	var mu sync.Mutex
	w := engine.NewWriter(engine.WriterOptions{Store: engine.NewSQLStore(db.Writer()), Now: func() time.Time { mu.Lock(); defer mu.Unlock(); return now }})
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { w.Run(runCtx); close(done) }()
	defer func() { cancel(); <-done }()

	if err := w.RecordRoster(ctx, "hermes", []provider.Bot{{ID: "b1", Name: "blog", Raw: []byte(`{}`)}}); err != nil {
		t.Fatal(err)
	}
	if err := w.RecordDuty(ctx, "hermes", "b1", engine.CommandInput{Kind: engine.CommandDutyUpsert, Duty: &engine.DutyCommand{
		ID: "blog-daily", Name: "Daily post drafted", Schedule: "0 10 * * *", TimeZone: "UTC",
		GraceMs: (15 * time.Minute).Milliseconds(), LookbackMs: time.Hour.Milliseconds(), Expect: "receipt_ok"}}); err != nil {
		t.Fatal(err)
	}

	// Down from 08:00 to 13:00. On start, the timers come from the database.
	mu.Lock()
	now = rfc("2026-11-13T13:00:00Z")
	mu.Unlock()
	duties, err := engine.AllDuties(ctx, db.Reader())
	if err != nil {
		t.Fatal(err)
	}
	last, err := engine.LastWindows(ctx, db.Reader())
	if err != nil {
		t.Fatal(err)
	}
	ct := newClockTimers(t, now, nil)
	ct.tm.opt.Record = func(ctx context.Context, p provider.ID, c engine.ClockInput) error { return w.RecordClock(ctx, p, c) }
	ct.tm.RebuildDuties(duties, last, nil)
	ct.advance(now)

	ints, err := engine.ActiveInterruptsAll(ctx, db.Reader())
	if err != nil {
		t.Fatal(err)
	}
	if len(ints) != 1 || ints[0].Kind != engine.KindMissedDuty || !ints[0].DutyDueAt.Equal(rfc("2026-11-13T10:00:00Z")) ||
		!ints[0].CreatedAt.Equal(rfc("2026-11-13T10:15:00Z")) {
		t.Fatalf("interrupts %+v", ints)
	}
	win, err := engine.RecentWindows(ctx, db.Reader(), "blog-daily", 20)
	if err != nil || len(win) != 1 || win[0].State != engine.WindowMissed {
		t.Errorf("windows %+v, %v", win, err)
	}
}
