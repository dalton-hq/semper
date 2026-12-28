package reactors

import (
	"time"

	"github.com/dalton-hq/semper/internal/duty"
	"github.com/dalton-hq/semper/internal/engine"
)

// CatchUp is how far back the timers go on start for windows Semper slept
// through (ARCHITECTURE 8.4).
const CatchUp = 7 * 24 * time.Hour

// healthAfter is how long a missed window keeps its agent at missed (DESIGN 4.4).
const healthAfter = 24 * time.Hour

// watchedDuty is one duty's chain of window timers: one timer at a time, for
// the next due time, set again after each one fires. gen ends an old chain
// when the duty changes.
type watchedDuty struct {
	row   engine.DutyRow
	sched *duty.Schedule
	loc   *time.Location
	gen   int
	due   time.Time // the window the current timer is for
}

// RebuildDuties sets every duty's window timers on start. Each window since
// the duty's newest decided one, from CatchUp ago at most and never before
// the duty became active, fires at once, one after another, then the chain
// waits for the next due time. missed are the windows missed in the last
// 24 h: each gets its health timer again.
func (t *Timers) RebuildDuties(duties []engine.DutyRow, lastDecided map[string]time.Time, missed []engine.DutyWindowRow) {
	now := t.opt.Now()
	byID := map[string]engine.DutyRow{}
	for _, d := range duties {
		byID[d.ID] = d
		from := now.Add(-CatchUp)
		if last, ok := lastDecided[d.ID]; ok && last.After(from) {
			from = last
		}
		if d.ActiveFrom.After(from) {
			from = d.ActiveFrom
		}
		t.watch(d, from)
	}
	for _, w := range missed {
		if d, ok := byID[w.DutyID]; ok {
			t.health(d, w)
		}
	}
}

// dutyEvent follows a committed duty or window event.
func (t *Timers) dutyEvent(e engine.Event) {
	switch {
	case e.Duty != nil && e.Type == engine.EvDutyRemoved:
		t.unwatch(e.Duty.ID)
	case e.Duty != nil:
		// A new or changed duty: the first window whose grace has not ended.
		t.watch(*e.Duty, t.opt.Now().Add(-e.Duty.Grace))
	case e.Window != nil && e.Type == engine.EvDutyMet:
		t.mu.Lock()
		w := t.duties[e.Window.DutyID]
		if w == nil || !w.due.Equal(e.Window.DueAt) {
			t.mu.Unlock()
			return
		}
		w.gen++
		gen, due := w.gen, w.due
		t.mu.Unlock()
		t.nextWindow(e.Window.DutyID, gen, due) // met: its timer would do nothing
	case e.Window != nil && e.Type == engine.EvDutyMissed:
		t.mu.Lock()
		w := t.duties[e.Window.DutyID]
		t.mu.Unlock()
		if w != nil {
			t.health(w.row, *e.Window)
		}
	}
}

// watch starts a duty's chain at its first due time after from.
func (t *Timers) watch(d engine.DutyRow, from time.Time) {
	if d.Paused {
		t.unwatch(d.ID)
		return
	}
	sched, err := duty.Parse(d.Schedule)
	if err != nil {
		t.opt.Logger.Warn("a duty's schedule cannot be read", "duty", d.ID, "err", err)
		t.unwatch(d.ID)
		return
	}
	loc, err := duty.LoadZone(d.TimeZone)
	if err != nil {
		t.opt.Logger.Warn("a duty's time zone cannot be read", "duty", d.ID, "err", err)
		t.unwatch(d.ID)
		return
	}
	t.mu.Lock()
	w := t.duties[d.ID]
	if w == nil {
		w = &watchedDuty{}
		t.duties[d.ID] = w
	}
	w.row, w.sched, w.loc = d, sched, loc
	w.gen++
	gen := w.gen
	t.mu.Unlock()
	t.nextWindow(d.ID, gen, from)
}

// nextWindow sets the timer for the first due time after `after`, unless the
// chain changed since gen.
func (t *Timers) nextWindow(id string, gen int, after time.Time) {
	t.mu.Lock()
	w := t.duties[id]
	if w == nil || w.gen != gen {
		t.mu.Unlock()
		return
	}
	due := w.sched.Next(after, w.loc)
	if due.IsZero() {
		t.mu.Unlock()
		t.cancelKey("window:" + id)
		return
	}
	w.due = due
	d := w.row
	t.mu.Unlock()
	c := engine.ClockInput{Reason: engine.ClockWindow, DutyID: id, WindowDue: &due, Due: due.Add(d.Grace)}
	t.scheduleThen("window:"+id, d.Provider, c, func() { t.nextWindow(id, gen, due) })
}

func (t *Timers) unwatch(id string) {
	t.mu.Lock()
	delete(t.duties, id)
	t.mu.Unlock()
	t.cancelKey("window:" + id)
}

// health sets the timer that ends a missed window's hold on its agent's health.
func (t *Timers) health(d engine.DutyRow, w engine.DutyWindowRow) {
	if w.DecidedAt == nil {
		return
	}
	due := w.DecidedAt.Add(healthAfter)
	t.schedule("health:"+d.ID, d.Provider, engine.ClockInput{Reason: engine.ClockHealth, BotID: d.BotID, Due: due})
}
