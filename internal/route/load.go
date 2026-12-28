package route

import (
	"context"
	"fmt"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
)

// maxRuns caps the closed runs Load reads, newest first.
const maxRuns = 5000

// Load reads the catalog through q: every agent that is not gone and not a
// provider group, with its routine and deadline names, its runs of the last
// 14 days and the links they made, and the groups that are not archived.
// Which agents a send can reach now is for the caller to filter: it knows
// which providers run and the dev guardrail.
func Load(ctx context.Context, q engine.Queryer, now time.Time) (Catalog, error) {
	var c Catalog
	bots, err := engine.AllBots(ctx, q)
	if err != nil {
		return c, fmt.Errorf("agents: %w", err)
	}
	duties, err := engine.AllDuties(ctx, q)
	if err != nil {
		return c, fmt.Errorf("deadlines: %w", err)
	}
	since := now.Add(-recent)
	runs, err := engine.RecentClosedRuns(ctx, q, since, maxRuns)
	if err != nil {
		return c, fmt.Errorf("runs: %w", err)
	}
	arts, err := engine.ArtifactsActiveSince(ctx, q, since)
	if err != nil {
		return c, fmt.Errorf("artifacts: %w", err)
	}
	groups, err := engine.AllGroups(ctx, q)
	if err != nil {
		return c, err
	}
	byKey := map[string]*Agent{}
	for _, b := range bots {
		if b.Gone || b.IsGroup {
			continue
		}
		a := Agent{Key: string(b.Provider) + ":" + b.BotID, Name: b.Name, Title: b.Title, Description: b.Description}
		for _, r := range b.Routines {
			a.Routines = append(a.Routines, r.Name)
		}
		c.Agents = append(c.Agents, a)
	}
	for i := range c.Agents {
		byKey[c.Agents[i].Key] = &c.Agents[i]
	}
	for _, d := range duties {
		if a := byKey[string(d.Provider)+":"+d.BotID]; a != nil && !d.Paused {
			a.Deadlines = append(a.Deadlines, d.Name)
		}
	}
	for _, r := range runs {
		a := byKey[string(r.Provider)+":"+r.BotID]
		if a == nil {
			continue
		}
		at := r.LastActivityAt
		if r.ClosedAt != nil {
			at = *r.ClosedAt
		}
		if r.Summary != "" {
			a.Runs = append(a.Runs, Item{Text: r.Summary, At: at})
		}
		for _, art := range arts[r.ID] {
			a.Links = append(a.Links, Item{Text: art.Title, URL: art.URL, At: art.At})
		}
	}
	for _, g := range groups {
		if !g.Archived {
			c.Groups = append(c.Groups, Group{ID: g.ID, Name: g.Name})
		}
	}
	return c, nil
}
