package ask

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

// lookBack is how far Load reads: the longest window a question can have,
// and a day more.
const lookBack = (maxDays + 1) * 24 * time.Hour

// maxRuns caps the closed runs Load reads, newest first.
const maxRuns = 10000

// Load reads the projections Answer needs through q, for the last 31 days.
// Providers are left for the caller, which knows which ones run and when
// each was read.
func Load(ctx context.Context, q engine.Queryer, now time.Time, loc *time.Location) (View, error) {
	v := View{Now: now, Loc: loc}
	var err error
	if v.Bots, err = engine.AllBots(ctx, q); err != nil {
		return v, fmt.Errorf("agents: %w", err)
	}
	open, err := engine.OpenRuns(ctx, q)
	if err != nil {
		return v, fmt.Errorf("open runs: %w", err)
	}
	closed, err := engine.RecentClosedRuns(ctx, q, now.Add(-lookBack), maxRuns)
	if err != nil {
		return v, fmt.Errorf("runs: %w", err)
	}
	v.Runs = append(open, closed...)
	if v.Interrupts, err = engine.ActiveInterruptsAll(ctx, q); err != nil {
		return v, fmt.Errorf("interrupts: %w", err)
	}
	if v.Duties, err = engine.AllDuties(ctx, q); err != nil {
		return v, fmt.Errorf("deadlines: %w", err)
	}
	if v.Windows, err = engine.WindowsDueSince(ctx, q, now.Add(-lookBack)); err != nil {
		return v, fmt.Errorf("deadline windows: %w", err)
	}
	if v.Artifacts, err = engine.ArtifactsActiveSince(ctx, q, now.Add(-lookBack)); err != nil {
		return v, fmt.Errorf("artifacts: %w", err)
	}
	if v.Groups, err = engine.AllGroups(ctx, q); err != nil {
		return v, err
	}
	if from, ok, err := engine.HistoryStart(ctx, q); err != nil {
		return v, fmt.Errorf("history: %w", err)
	} else if ok {
		v.HistoryFrom = from
	}
	return v, nil
}

// LeaveOut sets aside what is stored of the agents on platforms Semper does
// not read now: what they asked and were working on is old, and nobody can
// answer or stop them from here. Their finished runs stay (DECISIONS 321).
func (v *View) LeaveOut(reads func(provider.ID) bool, name func(provider.ID) string) {
	away := map[provider.ID]bool{}
	bots := append([]engine.BotRow(nil), v.Bots...)
	for i := range bots {
		b := &bots[i]
		if b.Gone || reads(b.Provider) {
			continue
		}
		if !away[b.Provider] {
			away[b.Provider] = true
			v.Away = append(v.Away, name(b.Provider))
		}
		b.Health, b.Running, b.OpenRunID = "", false, ""
	}
	if len(away) == 0 {
		return
	}
	v.Bots = bots
	v.Interrupts = slices.DeleteFunc(slices.Clone(v.Interrupts), func(in engine.InterruptRow) bool { return in.BotID != "" && away[in.Provider] })
	v.Runs = slices.DeleteFunc(slices.Clone(v.Runs), func(r engine.RunRow) bool { return away[r.Provider] && r.ClosedAt == nil })
}

// ContextOf is what Parse needs from a view: the agents and groups by name.
func ContextOf(v View, lastVisit time.Time) Context {
	c := Context{Now: v.Now, Loc: v.Loc, LastVisit: lastVisit}
	for _, b := range v.Bots {
		if b.Gone || b.IsGroup || b.Name == "" {
			continue
		}
		c.Agents = append(c.Agents, Named{Key: key(b.Provider, b.BotID), Name: b.Name})
	}
	for _, g := range v.Groups {
		if !g.Archived {
			c.Groups = append(c.Groups, Named{Key: g.ID, Name: g.Name})
		}
	}
	return c
}
