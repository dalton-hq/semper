package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
)

// demoScript is the demo's script of the person's own (DECISIONS 353): a
// nightly backup behind `semper bot run`, with a week of nights. It is made
// up, as all of the demo is, and nothing runs.
const demoScript = "backup"

// seedDemoScript writes the backup's nights, the newest at three this
// morning, before the person's own bots start.
func seedDemoScript(ctx context.Context, w *engine.Writer, now time.Time) error {
	const nights = 6
	last := time.Date(now.Year(), now.Month(), now.Day(), 3, 0, 0, 0, now.Location())
	if !last.Before(now.Add(-time.Hour)) {
		last = last.AddDate(0, 0, -1)
	}
	page := provider.Page{}
	add := func(id string, at time.Time, c normalize.Call) error {
		c.ID, c.Agent, c.AtMS, c.Chat, c.NoWords = "demo_"+demoScript+"_"+id, demoScript, at.UnixMilli(), "bkp5n1", true
		raw, err := json.Marshal(c)
		if err != nil {
			return fmt.Errorf("the demo's %s: %w", demoScript, err)
		}
		page.Entries = append(page.Entries, provider.RawEntry{Provider: mcpconn.LocalID, BotID: demoScript, EntryID: c.ID, JSON: raw})
		return nil
	}
	for i := range nights {
		began := last.AddDate(0, 0, i+1-nights)
		photos, notes := 180+37*i%90, 40+13*i%25
		done := fmt.Sprintf("Copied %d files. Everything is on the disk.", photos+notes)
		if err := add(fmt.Sprintf("%02d_start", i), began, normalize.Call{Kind: normalize.KindCheckIn, ChatTitle: demoScript, Job: true, RunTitle: demoScript}); err != nil {
			return err
		}
		if err := add(fmt.Sprintf("%02d_end", i), began.Add(time.Duration(4+i%3)*time.Minute), normalize.Call{Kind: normalize.KindReport, Status: normalize.StatusDone,
			Summary: done, Details: fmt.Sprintf("Photos: %d new\nNotes: %d new\n%s", photos, notes, done)}); err != nil {
			return err
		}
	}
	return w.RecordPage(ctx, mcpconn.LocalID, demoScript, page)
}
