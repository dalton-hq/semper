// Package reactors act on committed events: the timers reactor (this file),
// and in M2 the outbox and the notifier (ARCHITECTURE 1 and 8.6).
package reactors

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// Stopper is a timer that can be stopped; *time.Timer is one.
type Stopper interface{ Stop() bool }

// TimersOptions configures Timers.
type TimersOptions struct {
	// Record sends a clock input to the writer (engine.Writer.RecordClock).
	Record func(ctx context.Context, p provider.ID, c engine.ClockInput) error
	Now    func() time.Time
	After  func(d time.Duration, f func()) Stopper // default time.AfterFunc
	Logger *slog.Logger
}

// Timers turns times that come due into clock inputs, so the reducer never
// reads the clock (ARCHITECTURE 8.6). The schedule follows the rows that
// committed events carry; Rebuild sets it up from the projections on start.
type Timers struct {
	opt    TimersOptions
	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	timers map[string]Stopper
	duties map[string]*watchedDuty // duties.go
}

// NewTimers returns a timers reactor.
func NewTimers(o TimersOptions) *Timers {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.After == nil {
		o.After = func(d time.Duration, f func()) Stopper { return time.AfterFunc(d, f) }
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Timers{opt: o, ctx: ctx, cancel: cancel, timers: map[string]Stopper{}, duties: map[string]*watchedDuty{}}
}

// Notify updates the schedule from committed events. The writer calls it.
func (t *Timers) Notify(events []engine.Event) {
	for _, e := range events {
		if e.Run != nil {
			t.run(*e.Run)
		}
		if e.Interrupt != nil {
			t.interrupt(*e.Interrupt)
		}
		if e.Duty != nil || e.Window != nil {
			t.dutyEvent(e)
		}
		if e.Note != nil {
			t.note(*e.Note)
		}
		if e.KeepGoing != nil {
			t.keepGoing(*e.KeepGoing)
		}
	}
}

// RebuildKeepGoing schedules every agent's next Keep going look.
func (t *Timers) RebuildKeepGoing(rows []engine.KeepGoingRow) {
	for _, k := range rows {
		t.keepGoing(k)
	}
}

// keepGoing wakes an agent's Keep going when it must look again: a step
// due, a run with no progress, an ask that waited, the person's next day
// (DECISIONS 288). The reducer decides the time; this only keeps it.
func (t *Timers) keepGoing(k engine.KeepGoingRow) {
	key := "kg:" + string(k.Provider) + ":" + k.BotID
	if !k.On || k.WakeAt == nil {
		t.cancelKey(key)
		return
	}
	t.schedule(key, k.Provider, engine.ClockInput{Reason: engine.ClockKeepGoing, BotID: k.BotID, Due: *k.WakeAt})
}

// RebuildNotes schedules the end of every pinned note that has one.
func (t *Timers) RebuildNotes(notes []engine.NoteRow) {
	for _, n := range notes {
		t.note(n)
	}
}

// note removes a pinned note at its end date (DECISIONS 110).
func (t *Timers) note(n engine.NoteRow) {
	key := "note:" + n.ID
	if !n.Active() || n.Until == nil {
		t.cancelKey(key)
		return
	}
	t.schedule(key, "", engine.ClockInput{Reason: engine.ClockNoteUntil, NoteID: n.ID, Due: *n.Until})
}

// Rebuild schedules every timer the projections imply. Times already past
// fire at once, each with its own due time.
func (t *Timers) Rebuild(runs []engine.RunRow, interrupts []engine.InterruptRow) {
	for _, r := range runs {
		t.run(r)
	}
	for _, in := range interrupts {
		t.interrupt(in)
	}
}

// Stop cancels every timer.
func (t *Timers) Stop() {
	t.cancel()
	t.mu.Lock()
	defer t.mu.Unlock()
	for k, s := range t.timers {
		s.Stop()
		delete(t.timers, k)
	}
}

func (t *Timers) run(r engine.RunRow) {
	key := "quiet:" + r.ID
	if r.State != engine.RunRunning {
		t.cancelKey(key)
		return
	}
	due := r.LastActivityAt.Add(engine.QuietCloseFor(r.Provider))
	t.schedule(key, r.Provider, engine.ClockInput{Reason: engine.ClockQuiet, RunID: r.ID, Due: due})
}

func (t *Timers) interrupt(in engine.InterruptRow) {
	t.snooze(in)
	key := "ask:" + in.ID
	due, ok := engine.AskExpiry(in)
	if !ok || !in.Active() {
		t.cancelKey(key)
		return
	}
	t.schedule(key, in.Provider, engine.ClockInput{Reason: engine.ClockAskExpiry, InterruptID: in.ID, Due: due})
}

// snooze ends a Not now at its snoozed_until (DECISIONS 025, 026).
func (t *Timers) snooze(in engine.InterruptRow) {
	key := "snooze:" + in.ID
	if in.State != engine.IntSnoozed || in.SnoozedUntil == nil {
		t.cancelKey(key)
		return
	}
	t.schedule(key, in.Provider, engine.ClockInput{Reason: engine.ClockSnooze, InterruptID: in.ID, Due: *in.SnoozedUntil})
}

func (t *Timers) schedule(key string, p provider.ID, c engine.ClockInput) {
	t.scheduleThen(key, p, c, nil)
}

// scheduleThen sets the timer under key, replacing the one there, and runs
// then (if any) once the clock input is recorded.
func (t *Timers) scheduleThen(key string, p provider.ID, c engine.ClockInput, then func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.arm(key, p, c, then)
}

// arm sets the timer under key; t.mu is held. A clock input is never
// recorded before its due time by the wall clock: Go's timers run on the
// monotonic clock while due times are wall times, so a timer can fire a few
// milliseconds early (seen live: 16 ms after a 10-minute wait). The reducer
// reads such an input as not due yet, and nothing would arm it again, so a
// run stayed "running" for hours. An early timer waits out the rest under
// the same key instead (DECISIONS 296).
func (t *Timers) arm(key string, p provider.ID, c engine.ClockInput, then func()) {
	if s, ok := t.timers[key]; ok {
		s.Stop()
	}
	d := c.Due.Sub(t.opt.Now())
	if d < 0 {
		d = 0
	}
	var self Stopper
	self = t.opt.After(d, func() {
		t.mu.Lock()
		mine := t.timers[key] == self // a newer timer under the same key stays
		if t.opt.Now().Before(c.Due) {
			if mine && t.ctx.Err() == nil {
				t.arm(key, p, c, then)
			}
			t.mu.Unlock()
			return // early: its own timer waits out the rest, or a newer one decides
		}
		if mine {
			delete(t.timers, key)
		}
		t.mu.Unlock()
		if t.ctx.Err() != nil {
			return
		}
		if err := t.opt.Record(t.ctx, p, c); err != nil {
			t.opt.Logger.Warn("could not record a timer", "reason", c.Reason, "err", err)
		}
		if then != nil {
			then()
		}
	})
	t.timers[key] = self
}

func (t *Timers) cancelKey(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s, ok := t.timers[key]; ok {
		s.Stop()
		delete(t.timers, key)
	}
}
