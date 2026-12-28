package bots

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/semperbot/normalize"
)

// Status is a bot and how it is now.
type Status struct {
	Bot
	NextRunAt   time.Time
	TokensToday int64
	Working     bool
	Waiting     bool   // a question or an approval waits for the person
	Doing       string // what it does now, in words
	NewestEntry string // changes with every new entry or version
	LastAt      time.Time
	Runs        []Run // its scheduled runs, newest first, a few
}

// Run is one scheduled run.
type Run struct {
	SessionID string
	At        time.Time
}

const shownRuns = 5

// List is every bot, archived ones last.
func (rt *Runtime) List(ctx context.Context) ([]Status, error) {
	list, err := botsOf(ctx, rt.st.r)
	if err != nil {
		return nil, err
	}
	out := make([]Status, 0, len(list))
	for _, b := range list {
		s, err := rt.status(ctx, b)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func (rt *Runtime) status(ctx context.Context, b Bot) (Status, error) {
	now := rt.o.Now()
	s := Status{Bot: b, NextRunAt: b.NextRun(now)}
	var err error
	if s.TokensToday, err = usedOn(ctx, rt.st.r, b.ID, day(now.In(rt.o.Zone))); err != nil {
		return s, err
	}
	at, err := openSessions(ctx, rt.st.r, working, b.ID)
	if err != nil {
		return s, err
	}
	s.Working = len(at) > 0
	rt.mu.Lock()
	for _, w := range at {
		if d := rt.doing[w.ID]; d != "" {
			s.Doing = d
		}
	}
	rt.mu.Unlock()
	wait, err := openSessions(ctx, rt.st.r, waiting, b.ID)
	if err != nil {
		return s, err
	}
	s.Waiting = len(wait) > 0
	last, err := rowsOf(ctx, rt.st.r, scanEntry, `SELECT rev, body FROM semper_bot_entries WHERE bot_id = ? ORDER BY rev DESC LIMIT 1`, b.ID)
	if err != nil {
		return s, err
	}
	if len(last) > 0 {
		s.NewestEntry, s.LastAt = fmt.Sprintf("%s@%d", last[0].Entry.ID, last[0].Rev), time.UnixMilli(last[0].Entry.AtMS)
	}
	s.Runs, err = rowsOf(ctx, rt.st.r, func(sc scanner) (Run, error) {
		var r Run
		var ms int64
		err := sc.Scan(&r.SessionID, &ms)
		r.At = time.UnixMilli(ms).UTC()
		return r, err
	}, runsQuery, b.ID, shownRuns)
	return s, err
}

// runsQuery is a bot's newest runs. The bot's page and every list ask for it.
const runsQuery = `SELECT id, created_at FROM semper_bot_sessions WHERE bot_id = ? AND job = 1 ORDER BY created_at DESC LIMIT ?`

// Save makes a bot (no id) or changes one. A change says which version it
// started from and is refused when the bot changed since. It counts from the
// next chat or scheduled run; what it takes away, a connector or a switch,
// counts at once.
func (rt *Runtime) Save(ctx context.Context, b Bot, base int64) (Status, error) {
	now := rt.o.Now().UTC()
	m := rt.o.Models.Setup()
	if !m.On() {
		return Status{}, noModel
	}
	if err := b.check(m.Where, now); err != nil {
		return Status{}, err
	}
	slices.Sort(b.Connectors)
	b.Connectors = slices.Compact(b.Connectors)
	if have, err := rt.o.Connectors.Get(ctx, b.Connectors); err != nil {
		return Status{}, err
	} else if len(have) != len(b.Connectors) {
		return Status{}, provider.Refused("One of its connectors is gone. Open the bot again and pick its connectors.")
	}
	err := rt.change(ctx, func(t *txn) error {
		all, err := botsOf(t.ctx, t.tx)
		if err != nil {
			return err
		}
		live := 0
		for _, o := range all {
			if o.Archived || o.ID == b.ID {
				continue
			}
			live++
			if o.Name == b.Name {
				return provider.Refused("You have a bot with this name already. Give this one another.")
			}
		}
		if b.ID == "" {
			if live >= maxBots {
				return provider.Refused(fmt.Sprintf("Semper runs at most %d bots. Archive one first.", maxBots))
			}
			b.ID, b.Version, b.Archived = rt.o.NewID(), 1, false
			b.CreatedAt, b.UpdatedAt, b.LastDueAt = t.now, t.now, t.now
			return t.saveBot(b)
		}
		old, err := botOf(t.ctx, t.tx, b.ID)
		if err != nil {
			return err
		}
		if old.Version != base {
			return ErrChanged
		}
		b.Version, b.CreatedAt, b.UpdatedAt, b.Archived, b.LastDueAt = old.Version+1, old.CreatedAt, t.now, old.Archived, old.LastDueAt
		if b.Schedule != old.Schedule || b.TimeZone != old.TimeZone || b.Paused != old.Paused {
			b.LastDueAt = t.now // a new schedule starts with its next time
		}
		return t.saveBot(b)
	})
	if err != nil {
		return Status{}, err
	}
	return rt.one(ctx, b.ID)
}

// ErrChanged refuses a change made from an older version of a bot.
const ErrChanged = provider.Refused("This bot changed since you opened it. Open it again, then make your change.")

func (rt *Runtime) one(ctx context.Context, id string) (Status, error) {
	b, err := botOf(ctx, rt.st.r, id)
	if err != nil {
		return Status{}, err
	}
	return rt.status(ctx, b)
}

// Archive puts a bot away, or takes it back. What it does now ends, and what
// waits for the person closes, in the same change: an archived bot runs nothing.
func (rt *Runtime) Archive(ctx context.Context, id string, archived bool) (Status, error) {
	var open []session
	err := rt.change(ctx, func(t *txn) error {
		b, err := botOf(t.ctx, t.tx, id)
		if err != nil || b.Archived == archived {
			return err
		}
		if !archived {
			all, err := botsOf(t.ctx, t.tx)
			if err != nil {
				return err
			}
			for _, o := range all {
				if !o.Archived && o.Name == b.Name {
					return provider.Refused("Another bot has this name now. Rename that one first.")
				}
			}
		}
		b.Archived, b.UpdatedAt, b.LastDueAt = archived, t.now, t.now
		b.Version++
		if archived {
			for _, state := range []string{working, waiting} {
				list, err := openSessions(t.ctx, t.tx, state, id)
				if err != nil {
					return err
				}
				open = append(open, list...)
			}
			for i := range open {
				if err := rt.finish(t, &open[i], personStopped, "You archived this bot, so its run ended.", normalize.EndStopped); err != nil {
					return err
				}
				if err := t.saveSession(open[i]); err != nil {
					return err
				}
			}
		}
		return t.saveBot(b)
	})
	if err != nil {
		return Status{}, err
	}
	for _, s := range open {
		rt.halt(ctx, s.ID)
	}
	return rt.one(context.WithoutCancel(ctx), id)
}

// Raw is one entry as the adapter reads it.
type Raw struct {
	ID   string
	Rev  int64
	Body json.RawMessage
}

// Entries are a bot's entries after a rev, oldest first, and those with the
// ids in also, which may be older.
func (rt *Runtime) Entries(ctx context.Context, botID string, after int64, limit int, also []string) ([]Raw, error) {
	if _, err := botOf(ctx, rt.st.r, botID); err != nil {
		return nil, err
	}
	scan := func(sc scanner) (Raw, error) {
		var r Raw
		var body string
		err := sc.Scan(&r.Rev, &r.ID, &body)
		r.Body = json.RawMessage(body)
		return r, err
	}
	var out []Raw
	for _, id := range also {
		old, err := rowsOf(ctx, rt.st.r, scan, `SELECT rev, entry_id, body FROM semper_bot_entries WHERE bot_id = ? AND entry_id = ? AND rev <= ?`, botID, id, after)
		if err != nil {
			return nil, err
		}
		out = append(out, old...)
	}
	fresh, err := rowsOf(ctx, rt.st.r, scan, `SELECT rev, entry_id, body FROM semper_bot_entries WHERE bot_id = ? AND rev > ? ORDER BY rev LIMIT ?`, botID, after, limit)
	return append(out, fresh...), err
}

// Has reports whether a message Semper sent reached the bot.
func (rt *Runtime) Has(ctx context.Context, nonce string) (bool, error) {
	return hasNonce(ctx, rt.st.r, nonce)
}
