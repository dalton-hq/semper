package engine

import (
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/duty"
	"github.com/dalton-hq/semper/internal/provider"
)

// Duties in the reducer (ARCHITECTURE 8.4). A duty is defined and deleted by
// command inputs, so a replay rebuilds it. A window is decided by the first
// qualifying run that closes inside it (met), or by its timer at due + grace
// (missed). Only decided windows are stored. Windows that open before the
// duty's active_from do not count: a new or changed duty starts with the
// first window that opens after it was saved.

// compiled is a duty's schedule and zone, read once per use.
type compiled struct {
	sched *duty.Schedule
	loc   *time.Location
}

// compile reads a duty's schedule and zone; false when either is unreadable
// (a row from a newer Semper, or a zone this build does not know).
func compile(d DutyRow) (compiled, bool) {
	s, err := duty.Parse(d.Schedule)
	if err != nil {
		return compiled{}, false
	}
	loc, err := duty.LoadZone(d.TimeZone)
	if err != nil {
		return compiled{}, false
	}
	return compiled{s, loc}, true
}

func (c compiled) window(d DutyRow, due time.Time) duty.Window {
	return duty.WindowOf(c.sched, c.loc, due, d.Grace, d.Lookback)
}

// counts reports whether a window opened after the duty became active.
func (c compiled) counts(d DutyRow, due time.Time) bool {
	return !c.window(d, due).Start.Before(d.ActiveFrom)
}

func (r *reducer) dutyCommand(c *CommandInput) {
	if c.Duty == nil {
		return
	}
	switch c.Kind {
	case CommandDutyUpsert:
		r.upsertDuty(c.Duty)
	case CommandDutyDelete:
		r.deleteDuty(c.Duty.ID)
	}
}

// upsertDuty saves a duty. The API checked it; here only what the reducer
// needs is checked, so a stricter API later never drops a saved duty on replay.
func (r *reducer) upsertDuty(c *DutyCommand) {
	at := r.in.At
	next := DutyRow{
		ID: c.ID, Provider: r.in.Provider, BotID: r.in.BotID, Name: strings.TrimSpace(c.Name), TimeZone: c.TimeZone,
		Grace: time.Duration(c.GraceMs) * time.Millisecond, Lookback: time.Duration(c.LookbackMs) * time.Millisecond,
		Expect: c.Expect, Paused: c.Paused, CreatedAt: at, UpdatedAt: at, ActiveFrom: at,
	}
	sched, err := duty.Parse(c.Schedule)
	if err != nil || duty.CheckID(c.ID) != nil || next.Name == "" || next.BotID == "" ||
		(next.Expect != duty.ExpectReceiptOK && next.Expect != duty.ExpectAnyActivity) {
		return
	}
	next.Schedule = sched.String()
	if _, ok := compile(next); !ok {
		return
	}
	if cur, ok := r.m.Duty(c.ID); ok {
		if cur.Provider != next.Provider || cur.BotID != next.BotID {
			return // an id belongs to one agent; the API refuses this
		}
		next.CreatedAt = cur.CreatedAt
		if sameRules(cur, next) {
			next.ActiveFrom = cur.ActiveFrom
		}
		cur.UpdatedAt = next.UpdatedAt
		if cur == next {
			return
		}
	}
	r.emit(Event{Type: EvDutyDefined, Duty: &next})
	r.touch(next.BotID)
}

// sameRules reports whether a change keeps the record going: only the name
// changed, or the duty was paused. Anything that moves the windows, or a
// resume, starts counting again from now.
func sameRules(a, b DutyRow) bool {
	return a.Schedule == b.Schedule && a.TimeZone == b.TimeZone && a.Grace == b.Grace && a.Lookback == b.Lookback &&
		a.Expect == b.Expect && !(a.Paused && !b.Paused)
}

// deleteDuty removes a duty with its windows, and ends its missed interrupts.
func (r *reducer) deleteDuty(id string) {
	d, ok := r.m.Duty(id)
	if !ok {
		return
	}
	r.emit(Event{Type: EvDutyRemoved, Duty: &d})
	at := r.in.At
	for _, in := range r.m.ActiveInterrupts(d.Provider, d.BotID) {
		if in.Kind == KindMissedDuty && in.DutyID == d.ID {
			in.State, in.Resolution, in.ResolvedAt = IntDismissed, "duty_removed", &at
			r.emit(Event{Type: EvInterruptCleared, Interrupt: &in, Reason: "duty_removed"})
		}
	}
	r.touch(d.BotID)
}

// windowDue handles a window's timer: the window is missed unless a run met
// it. A timer that no longer matches the duty (deleted, paused, moved, its
// grace longer now) does nothing; the timers reactor sets the right one.
func (r *reducer) windowDue(c *ClockInput) {
	d, ok := r.m.Duty(c.DutyID)
	if !ok || d.Paused || c.WindowDue == nil {
		return
	}
	cd, ok := compile(d)
	if !ok {
		return
	}
	due := *c.WindowDue
	if !cd.sched.Next(due.Add(-time.Nanosecond), cd.loc).Equal(due) {
		return
	}
	end := due.Add(d.Grace)
	if end.After(r.in.At) || !cd.counts(d, due) {
		return
	}
	if cur, ok := r.m.Window(d.ID, due); ok && cur.State != WindowPending {
		return
	}
	r.emit(Event{Type: EvDutyMissed, At: end, Window: &DutyWindowRow{DutyID: d.ID, DueAt: due, State: WindowMissed, DecidedAt: &end}})
	r.raise(InterruptRow{
		ID: missedID(d.ID, due), Kind: KindMissedDuty, Provider: d.Provider, BotID: d.BotID, DutyID: d.ID,
		Title: d.Name, CreatedAt: end, DutyDueAt: &due,
	})
}

func missedID(dutyID string, due time.Time) string {
	return ID("int", "missed", dutyID, due.UTC().Format(time.RFC3339))
}

// runDone handles a run that closed succeeded with a report naming a duty.
func (r *reducer) runDone(runID, dutyID string, at time.Time) {
	d, ok := r.m.Duty(dutyID)
	if !ok || d.Provider != r.in.Provider || d.BotID != r.in.BotID || d.Expect != duty.ExpectReceiptOK {
		return
	}
	r.qualify(d, runID, at)
}

// agentSpoke handles a message from the agent, for duties any activity meets.
func (r *reducer) agentSpoke(runID string, at time.Time) {
	for _, d := range r.m.BotDuties(r.in.Provider, r.in.BotID) {
		if d.Expect == duty.ExpectAnyActivity {
			r.qualify(d, runID, at)
		}
	}
}

// qualify gives a qualifying run at `at` to the earliest window holding it
// that is not met yet. A window already missed is met after all: the run
// closed in time and Semper read it late (after a restart). A run that no window
// holds lands late: the latest missed window before it gets the run and its
// interrupt clears, but the window stays missed (DESIGN 4.3).
func (r *reducer) qualify(d DutyRow, runID string, at time.Time) {
	cd, ok := compile(d)
	if !ok || d.Paused {
		return
	}
	for _, due := range duty.Holding(cd.sched, cd.loc, at, d.Grace, d.Lookback) {
		if !cd.counts(d, due) {
			continue
		}
		cur, exists := r.m.Window(d.ID, due)
		if exists && cur.State != WindowPending && cur.State != WindowMissed {
			continue
		}
		decided := at
		r.emit(Event{Type: EvDutyMet, At: at, Window: &DutyWindowRow{DutyID: d.ID, DueAt: due, State: WindowMet, RunID: runID, DecidedAt: &decided}})
		if in, ok := r.m.Interrupt(missedID(d.ID, due)); ok && in.Active() {
			r.clear(in, "met", later(at, in.CreatedAt))
		}
		r.touch(d.BotID)
		return
	}
	r.landedLate(d, runID, at)
}

func (r *reducer) landedLate(d DutyRow, runID string, at time.Time) {
	var latest *InterruptRow
	for _, in := range r.m.ActiveInterrupts(d.Provider, d.BotID) {
		if in.Kind != KindMissedDuty || in.DutyID != d.ID || in.DutyDueAt == nil || !in.DutyDueAt.Add(d.Grace).Before(at) {
			continue
		}
		if latest == nil || in.DutyDueAt.After(*latest.DutyDueAt) {
			in := in
			latest = &in
		}
	}
	if latest == nil {
		return
	}
	r.clear(*latest, "landed_late", at)
	if w, ok := r.m.Window(d.ID, *latest.DutyDueAt); ok && w.RunID == "" {
		w.RunID = runID
		r.emit(Event{Type: EvDutyLate, At: at, Window: &w})
	}
}

// missedLately reports whether one of the agent's duty windows was missed in
// the 24 h before this input (DESIGN 4.4). A health timer ends it.
func (r *reducer) missedLately(p provider.ID, botID string) bool {
	since := r.in.At.Add(-24 * time.Hour)
	for _, d := range r.m.BotDuties(p, botID) {
		for _, w := range r.m.WindowsDecidedSince(d.ID, since) {
			if w.State == WindowMissed {
				return true
			}
		}
	}
	return false
}
