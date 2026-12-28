package hermes

// Following a run's live events (docs/HERMES_API.md 1.5 and 4.12,
// DECISIONS 099). While a run Semper started is open, the adapter reads its
// stream, GET /v1/runs/{id}/events. An event never becomes a fact by itself:
// it tells the poller to read the agent now, so an approval shows at once,
// and a failed run's reason, which only the stream carries, is kept for the
// run's end entry. Reads stay the inputs. A dropped stream is opened again
// from its last event; a stream Hermes no longer has is given up, and the
// run is then followed by reads only, which the run's end says.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// followRetries is how many times in a row a dropped stream is opened again
// before Semper gives up on it and reads instead.
const followRetries = 3

// follower is one Follow call: where to say an agent changed, and the runs
// it follows.
type follower struct {
	ctx     context.Context
	changed func(botID string)
	wg      sync.WaitGroup
}

var _ provider.Follower = (*Adapter)(nil)

// Follow follows the live events of every open run Semper started, and of
// each one it starts later, until ctx ends. changed is called with the
// agent's id when an event means a read would show something new.
func (a *Adapter) Follow(ctx context.Context, changed func(botID string)) {
	f := &follower{ctx: ctx, changed: changed}
	a.mu.Lock()
	a.follower = f
	profiles := append([]*profile(nil), a.profiles...)
	a.mu.Unlock()
	for _, p := range profiles {
		for _, id := range p.openRuns() {
			a.follow(p, id)
		}
	}
	<-ctx.Done()
	a.mu.Lock()
	if a.follower == f {
		a.follower = nil
	}
	a.mu.Unlock()
	f.wg.Wait()
}

// openRuns lists the runs Semper started that are not over.
func (p *profile) openRuns() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var ids []string
	for id, r := range p.runs {
		if !r.done {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// follow starts following one run, unless nothing follows (Follow is not
// running), or the run is over, already followed, or its stream was lost.
func (a *Adapter) follow(p *profile, runID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	f := a.follower
	if f == nil || f.ctx.Err() != nil {
		return
	}
	p.mu.Lock()
	r := p.runs[runID]
	if r == nil || r.done || r.following || r.lost {
		p.mu.Unlock()
		return
	}
	r.following = true
	p.mu.Unlock()
	f.wg.Add(1) // under a.mu, so never after Follow's Wait began
	go func() {
		defer f.wg.Done()
		a.followRun(f, p, runID)
	}()
}

// followRun reads one run's stream until the run ends, opening it again from
// the last event after a drop, at most followRetries times in a row.
func (a *Adapter) followRun(f *follower, p *profile, runID string) {
	defer func() {
		p.mu.Lock()
		if r := p.runs[runID]; r != nil {
			r.following = false
		}
		p.mu.Unlock()
	}()
	path := "/v1/runs/" + url.PathEscape(runID) + "/events"
	last := int64(-1)
	for fails := 0; ; {
		got := false
		closed, err := p.c.stream(f.ctx, path, last, func(seq int64, data []byte) bool {
			if seq >= 0 {
				last = seq
			}
			got = true
			return a.onEvent(f, p, runID, data)
		})
		switch {
		case f.ctx.Err() != nil:
			return
		case closed:
			f.changed(p.ID) // the run ended: read it now
			return
		}
		if got {
			fails = 0
		}
		fails++
		var api *APIError
		if (errors.As(err, &api) && api.Status == http.StatusNotFound) || fails >= followRetries {
			a.lose(f, p, runID, err)
			return
		}
		select {
		case <-time.After(a.retryAfter << (fails - 1)):
		case <-f.ctx.Done():
			return
		}
	}
}

// lose gives up a run's stream: Semper reads the run instead, at once and
// then as usual, and its end says Semper lost the live view.
func (a *Adapter) lose(f *follower, p *profile, runID string, err error) {
	p.mu.Lock()
	if r := p.runs[runID]; r != nil {
		r.lost = true
	}
	p.mu.Unlock()
	a.opt.Logger.Warn("lost the live view of a Hermes run; reading it instead", "agent", p.ID, "run", runID, "err", err)
	f.changed(p.ID)
}

// runEvent is the part of a stream event Semper reads.
type runEvent struct {
	Event string `json:"event"`
	Tool  string `json:"tool"`
}

// maxActivity is the longest tool name kept as an agent's activity.
const maxActivity = 64

// onEvent handles one event and reports whether it ended the run. Asks
// starting or settling wake the poller; a tool start is the agent's
// activity; the run's end is recorded with its event when it did not
// complete, since only the event says why.
func (a *Adapter) onEvent(f *follower, p *profile, runID string, data []byte) bool {
	var ev runEvent
	if json.Unmarshal(data, &ev) != nil {
		return false
	}
	switch ev.Event {
	case "approval.request", "approval.settled", "clarify.request", "clarify.settled", "replay.truncated":
		f.changed(p.ID)
	case "tool.started":
		tool := []rune(strings.TrimSpace(fact.Sanitize(ev.Tool)))
		if len(tool) > maxActivity {
			tool = tool[:maxActivity]
		}
		p.mu.Lock()
		if r := p.runs[runID]; r != nil && len(tool) > 0 {
			r.tool = string(tool)
		}
		p.mu.Unlock()
	case "run.completed", "run.failed", "run.cancelled", "run.interrupted":
		now := a.opt.Now()
		p.mu.Lock()
		if r := p.runs[runID]; r != nil {
			if !r.done {
				r.endedAt = now
			}
			r.done, r.status = true, strings.TrimPrefix(ev.Event, "run.")
			if ev.Event != "run.completed" {
				r.end = append(json.RawMessage(nil), data...)
			}
			a.settleGone(p, runID, nil)
		}
		p.mu.Unlock()
		f.changed(p.ID)
		return true
	}
	return false
}

// endsBadly: the run did not complete, so its end is worth a note.
func endsBadly(status string) bool {
	switch status {
	case "failed", "cancelled", "interrupted":
		return true
	}
	return false
}

// endEntry is what Semper records for a run that did not complete
// (docs/HERMES_API.md 2.3): its status, when Semper learned of it, and the
// stream's event untouched, or how Semper followed it when it has none.
func (r *trackedRun) endEntry(session string) provider.RawEntry {
	id := "end:" + r.id
	m := map[string]any{"kind": "run_end", "id": id, "run_id": r.id, "session_id": session, "status": r.status,
		"seen_at_ms": r.endedAt.UnixMilli()}
	switch {
	case r.end != nil:
		m["event"], m["followed"] = r.end, "live"
	case r.lost:
		m["followed"] = "lost"
	}
	b, _ := json.Marshal(m)
	return provider.RawEntry{Provider: ID, EntryID: id, JSON: b}
}
