// Package claude is the Claude Managed Agents provider adapter
// (docs/CLAUDE_API.md, DECISIONS 066). One Semper agent is one Managed Agents
// agent in the workspace the API key belongs to. Every session of the agent
// is read into its one thread, event by event. Semper writes in one session of
// its own per agent ("Semper's conversation"), and answers a tool call that
// waits for a person with allow or deny for that one call. Nothing is ever
// allowed automatically.
package claude

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	cnorm "github.com/dalton-hq/semper/internal/provider/claude/normalize"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/secrets"
	"github.com/dalton-hq/semper/internal/usage"
)

// ID is this provider's id.
const ID provider.ID = "claude"

const (
	sessionsPage   = 20  // an agent's sessions per read
	sessionPages   = 10  // how far a backfill pages through sessions
	recentSessions = 100 // the workspace's newest sessions, for live state
	listPage       = 100 // agents, environments, deployments per page
	listPages      = 10
	eventsMax      = 200 // the largest events page Semper asks for
	ensureScan     = 2000
	remember       = 4000

	// Semper's own conversation with an agent is a session it marks with this
	// metadata and title (docs/CLAUDE_API.md 1.3).
	metaKey          = "semper"
	metaConversation = "conversation"
	metaNonce        = "semper_nonce"
	conversationName = "Semper"
)

// The metadata keys a former name wrote (DECISIONS 070). Anthropic keeps them
// on the sessions made then, so they are read too. The lines are marked
// rename:keep, so tools/rename leaves them as they are.
var (
	formerMetaKeys   = []string{"orus"}       // rename:keep
	formerMetaNonces = []string{"orus_nonce"} // rename:keep
)

// Options configures an Adapter.
type Options struct {
	// BaseURL and Policy point the client at a mock in tests and the demo.
	// Empty BaseURL is Anthropic's API, and the zero Policy allows only it.
	BaseURL string
	Policy  claudeapi.Policy
	// Registry is where the key is registered for redaction; default secrets.Default.
	Registry *secrets.Registry
	// EnvironmentID is where Semper starts its conversation with an agent, when
	// the person chose one (semper claude connect --environment).
	EnvironmentID string
	// Workspace is the workspace the key belongs to, when the person gave it
	// (semper claude connect --workspace): Console links open there. Empty is
	// the Default workspace (DECISIONS 103).
	Workspace string
	// Now is the clock for how often deployment runs are read. Default time.Now.
	Now func() time.Time
}

// Adapter implements provider.Provider for Claude Managed Agents. What it
// remembers is an optimization, and lets it notice when an ask is answered;
// after a restart it reads again and loses nothing it must not lose.
type Adapter struct {
	c   *claudeapi.Client
	opt Options

	mu       sync.Mutex
	sigs     map[string]string // session id: signature when last read
	hashes   map[string]string // entry id: hash of what Semper last returned
	order    []string
	names    map[string]string // tool use event id: tool name
	conv     map[string]string // agent id: Semper's conversation session
	owner    map[string]string // session id: agent id
	ended    map[string]bool   // session ids known terminated
	asks     map[string]*trackedAsk
	sent     map[string]string // nonce: the event or session it made
	attempts map[string]*attempt
	claimed  map[string]bool // user.message event ids matched to a nonce
	rt       routineState    // scheduled deployments and their runs
}

// trackedAsk is a tool call that waits for a person, as Semper returned it.
type trackedAsk struct {
	agent   string
	session sessionRow
	event   json.RawMessage
	seq     int64
	state   string
}

// attempt is a send whose outcome Semper may have to check.
type attempt struct {
	text string // the message's text and its files' ids, as messageKey reads a message back
	safe bool   // Semper knows nothing went out: it may be sent again
}

// New returns an adapter for one API key, registered for redaction at once.
func New(key string, o Options) (*Adapter, error) {
	if o.Registry == nil {
		o.Registry = secrets.Default
	}
	c, err := claudeapi.NewClient(key, claudeapi.Options{BaseURL: o.BaseURL, Policy: o.Policy, Registry: o.Registry,
		Auth: claudeapi.APIKey, Beta: claudeapi.BetaManagedAgents, Usage: usage.Counter{Tool: string(ID), Routes: Routes}})
	if err != nil {
		return nil, err
	}
	return &Adapter{c: c, opt: o, sigs: map[string]string{}, hashes: map[string]string{}, names: map[string]string{},
		conv: map[string]string{}, owner: map[string]string{}, ended: map[string]bool{}, asks: map[string]*trackedAsk{},
		sent: map[string]string{}, attempts: map[string]*attempt{}, claimed: map[string]bool{}}, nil
}

func (a *Adapter) ID() provider.ID { return ID }

// Capabilities: Semper allows or denies a waiting tool call, once, and stops
// what an agent works on. It has no app to hand asks off to, because it can
// answer every one it shows. Its scheduled deployments are routines Semper
// can run, pause and resume.
func (a *Adapter) Capabilities() provider.Capabilities {
	return provider.Capabilities{ListBots: true, ReadHistory: true, Send: true, Approvals: true, LiveStatus: true, Routines: true,
		Stop: true, Asks: map[string][]string{fact.AskPermission: {provider.AnswerApprove, provider.AnswerDeny, provider.AnswerChange}}, Attach: attachLimits}
}

// Connect checks the key with one read. Claude names the key's workspace on
// every answer, so a workspace the person gave that is not the key's is
// refused here, before any Console link points at the wrong one.
func (a *Adapter) Connect(ctx context.Context) error {
	h, err := a.c.Do(ctx, http.MethodGet, "/v1/agents", url.Values{"limit": {"1"}}, nil, nil)
	if err != nil {
		return mapErr(err)
	}
	if got := h.Get(claudeapi.WorkspaceHeader); a.opt.Workspace != "" && claudeapi.ValidWorkspace(got) && got != a.opt.Workspace {
		return &WorkspaceError{Key: got, Given: a.opt.Workspace}
	}
	return nil
}

// WorkspaceError: the key belongs to another workspace than the one the
// person gave. Nothing was saved.
type WorkspaceError struct{ Key, Given string }

func (e *WorkspaceError) Error() string {
	return fmt.Sprintf("this key belongs to the workspace %s, not %s", e.Key, e.Given)
}

// ---------- API shapes ----------

type agentRow struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description *string `json:"description"`
	Model       struct {
		ID string `json:"id"`
	} `json:"model"`
}

type sessionRow struct {
	ID           string            `json:"id"`
	Status       string            `json:"status"`
	Title        *string           `json:"title"`
	Environment  string            `json:"environment_id"`
	DeploymentID *string           `json:"deployment_id"`
	Metadata     map[string]string `json:"metadata"`
	CreatedAt    string            `json:"created_at"`
	UpdatedAt    string            `json:"updated_at"`
	ArchivedAt   *string           `json:"archived_at"`
	Agent        struct {
		ID string `json:"id"`
	} `json:"agent"`
	Usage struct {
		In        int64 `json:"input_tokens"`
		Out       int64 `json:"output_tokens"`
		CacheRead int64 `json:"cache_read_input_tokens"`
	} `json:"usage"`
}

// sig changes when anything happens in the session: its status, its update
// time, or its token use (docs/CLAUDE_API.md 4.3).
func (s sessionRow) sig() string {
	return fmt.Sprintf("%s|%s|%d|%d|%d", s.Status, s.UpdatedAt, s.Usage.In, s.Usage.Out, s.Usage.CacheRead)
}

func (s sessionRow) conversation() bool {
	return s.meta(metaKey, formerMetaKeys) == metaConversation && s.Status != "terminated" && s.ArchivedAt == nil
}

// meta reads a metadata key, or else the first of its former keys that is set.
func (s sessionRow) meta(key string, former []string) string {
	if v, ok := s.Metadata[key]; ok {
		return v
	}
	for _, k := range former {
		if v, ok := s.Metadata[k]; ok {
			return v
		}
	}
	return ""
}

type page struct {
	Data []json.RawMessage `json:"data"`
	Next *string           `json:"next_page"`
}

// list reads every page of a list route, at most pages pages.
func (a *Adapter) list(ctx context.Context, path string, q url.Values, pages int) ([]json.RawMessage, error) {
	var out []json.RawMessage
	q = cloneQuery(q)
	for i := 0; i < pages; i++ {
		var p page
		if _, err := a.c.Do(ctx, http.MethodGet, path, q, nil, &p); err != nil {
			return nil, err
		}
		out = append(out, p.Data...)
		if p.Next == nil || *p.Next == "" {
			break
		}
		q.Set("page", *p.Next)
	}
	return out, nil
}

func cloneQuery(q url.Values) url.Values {
	out := url.Values{}
	for k, v := range q {
		out[k] = append([]string(nil), v...)
	}
	return out
}

func (a *Adapter) sessions(ctx context.Context, q url.Values, pages int) ([]sessionRow, error) {
	raws, err := a.list(ctx, "/v1/sessions", q, pages)
	if err != nil {
		return nil, err
	}
	out := make([]sessionRow, 0, len(raws))
	for _, r := range raws {
		var s sessionRow
		if json.Unmarshal(r, &s) == nil && s.ID != "" {
			out = append(out, s)
		}
	}
	a.mu.Lock()
	for _, s := range out {
		a.learn(s)
	}
	a.mu.Unlock()
	return out, nil
}

// learn keeps what a session row says about ownership and Semper's
// conversation. Call with a.mu held.
func (a *Adapter) learn(s sessionRow) {
	if s.Agent.ID != "" {
		a.owner[s.ID] = s.Agent.ID
	}
	if s.Status == "terminated" || s.ArchivedAt != nil {
		a.ended[s.ID] = true
		for agent, id := range a.conv {
			if id == s.ID {
				delete(a.conv, agent)
			}
		}
	} else if s.conversation() && a.conv[s.Agent.ID] == "" {
		a.conv[s.Agent.ID] = s.ID
	}
}

func (a *Adapter) session(ctx context.Context, id string) (sessionRow, bool, error) {
	var s sessionRow
	_, err := a.c.Do(ctx, http.MethodGet, "/v1/sessions/"+url.PathEscape(id), nil, nil, &s)
	var api *claudeapi.APIError
	if errors.As(err, &api) && api.Status == http.StatusNotFound {
		return sessionRow{}, false, nil
	}
	if err != nil {
		return sessionRow{}, false, err
	}
	a.mu.Lock()
	a.learn(s)
	a.mu.Unlock()
	return s, true, nil
}

// ---------- roster and live state ----------

// ListBots returns one bot per agent, with its live state from the
// workspace's newest sessions and its scheduled deployments as routines.
func (a *Adapter) ListBots(ctx context.Context) ([]provider.Bot, error) {
	raws, err := a.list(ctx, "/v1/agents", url.Values{"limit": {strconv.Itoa(listPage)}}, listPages)
	if err != nil {
		return nil, mapErr(err)
	}
	recent, err := a.sessions(ctx, url.Values{"limit": {strconv.Itoa(recentSessions)}}, 1)
	if err != nil {
		return nil, mapErr(err)
	}
	routines, err := a.routinesByAgent(ctx)
	if err != nil {
		return nil, mapErr(err)
	}
	byAgent := map[string][]sessionRow{}
	for _, s := range recent {
		byAgent[s.Agent.ID] = append(byAgent[s.Agent.ID], s)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	var bots []provider.Bot
	for _, raw := range raws {
		var ag agentRow
		if json.Unmarshal(raw, &ag) != nil || ag.ID == "" {
			continue
		}
		b := provider.Bot{ID: ag.ID, Name: fact.Sanitize(ag.Name), Title: fact.Sanitize(ag.Model.ID), Raw: raw}
		if b.Name == "" {
			b.Name = ag.ID
		}
		if ag.Description != nil {
			b.Description = fact.Sanitize(strings.TrimSpace(*ag.Description))
		}
		b.Routines = routines[ag.ID]
		var sigs []string
		for _, s := range byAgent[ag.ID] {
			sigs = append(sigs, s.ID+"="+s.sig())
			if s.Status == "running" || s.Status == "rescheduling" {
				b.Running = true
			}
			if t, err := time.Parse(time.RFC3339Nano, s.UpdatedAt); err == nil && t.After(b.LastActivityAt) {
				b.LastActivityAt = t.UTC()
			}
		}
		for id, t := range a.asks {
			if t.agent == ag.ID && t.state == cnorm.AskPending {
				b.AwaitingUser = true
				sigs = append(sigs, id)
			}
		}
		sort.Strings(sigs)
		b.NewestEntryID = shortHash(strings.Join(sigs, "\x00"))
		bots = append(bots, b)
	}
	return bots, nil
}

// ---------- history ----------

// event is one session event as Semper reads it.
type event struct {
	raw  json.RawMessage
	id   string
	typ  string
	seq  int64
	use  string // tool_use_id, mcp_tool_use_id or custom_tool_use_id
	res  string // a confirmation's result
	name string
	perm string
}

func parseEvent(raw json.RawMessage) (event, bool) {
	var e struct {
		ID          string `json:"id"`
		Type        string `json:"type"`
		ProcessedAt string `json:"processed_at"`
		ToolUseID   string `json:"tool_use_id"`
		MCPUseID    string `json:"mcp_tool_use_id"`
		CustomUseID string `json:"custom_tool_use_id"`
		Result      string `json:"result"`
		Name        string `json:"name"`
		Server      string `json:"mcp_server_name"`
		Permission  string `json:"evaluated_permission"`
	}
	if json.Unmarshal(raw, &e) != nil || e.ID == "" {
		return event{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, e.ProcessedAt)
	if err != nil {
		return event{}, false // still queued: it is read once it has a time
	}
	name := e.Name
	if e.Server != "" {
		name = e.Server + ": " + e.Name
	}
	use := e.ToolUseID
	if use == "" {
		use = e.MCPUseID
	}
	if use == "" {
		use = e.CustomUseID
	}
	return event{raw: raw, id: e.ID, typ: e.Type, seq: at.UnixMilli(), use: use, res: e.Result, name: name, perm: e.Permission}, true
}

// noise are events that say nothing a person reads in a thread: model
// request starts, thinking signals, usage snapshots, status flips that the
// next message shows anyway (docs/CLAUDE_API.md 2.2). Semper does not record
// them. span.model_request_end is kept: what each model request used makes
// its run's token count (DECISIONS 217).
func (e event) noise() bool {
	switch e.typ {
	case "span.model_request_start", "span.outcome_evaluation_ongoing", "agent.thinking",
		"session.usage", "session.updated", "session.status_running", "session.status_rescheduled",
		"agent.thread_context_compacted", "event_start", "event_delta", "workflow_run.status_running", "workflow_run.status_idle":
		return true
	case "session.status_idle":
		var s struct {
			Stop struct {
				Type string `json:"type"`
			} `json:"stop_reason"`
		}
		json.Unmarshal(e.raw, &s)
		return s.Stop.Type == "end_turn" || s.Stop.Type == "requires_action"
	}
	return strings.HasPrefix(e.typ, "session.thread_") || strings.HasPrefix(e.typ, "agent.thread_message")
}

func (e event) asks() bool {
	return (e.typ == "agent.tool_use" || e.typ == "agent.mcp_tool_use") && e.perm == "ask"
}

// walked is what Semper read of one session in one fetch, oldest first.
type walked struct {
	s      sessionRow
	events []event
}

// Fetch reads what is new since the cursor (ARCHITECTURE 9.3). An event's
// time is its seq. The agent's sessions whose signature changed are read
// newest first, page by page, until the cursor, the start, Since or MaxWalk;
// then come the asks whose answer showed up.
func (a *Adapter) Fetch(ctx context.Context, botID string, cur provider.Cursor, opt provider.FetchOptions) (provider.Page, error) {
	size := opt.PageSize
	if size <= 0 {
		size = 50
	}
	if size > eventsMax {
		size = eventsMax
	}
	maxWalk := opt.MaxWalk
	if maxWalk <= 0 {
		maxWalk = 1000
	}
	ensure := map[string]bool{}
	ensureSessions := map[string]bool{}
	for _, id := range opt.EnsureIDs {
		if s, _, ok := strings.Cut(id, ":"); ok && s != "" {
			ensure[id] = true
			ensureSessions[s] = true
		}
	}

	q := url.Values{"agent_id": {botID}, "limit": {strconv.Itoa(sessionsPage)}}
	pages := 1
	if cur.Empty() && !opt.Since.IsZero() {
		pages = sessionPages
	}
	listed, err := a.agentSessions(ctx, q, pages, opt.Since)
	if err != nil {
		return provider.Page{}, mapErr(err)
	}
	// Sessions Semper must look at even when they are older than the list:
	// its conversation, sessions with an ask it tracks, and asked-for entries.
	seen := map[string]bool{}
	for _, s := range listed {
		seen[s.ID] = true
	}
	a.mu.Lock()
	extra := map[string]bool{}
	if id := a.conv[botID]; id != "" {
		extra[id] = true
	}
	for _, t := range a.asks {
		if t.agent == botID && t.state == cnorm.AskPending {
			extra[t.session.ID] = true
		}
	}
	a.mu.Unlock()
	for id := range ensureSessions {
		extra[id] = true
	}
	ids := make([]string, 0, len(extra))
	for id := range extra {
		if !seen[id] {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		s, ok, err := a.session(ctx, id)
		if err != nil {
			return provider.Page{}, mapErr(err)
		}
		if ok && (s.Agent.ID == botID || s.Agent.ID == "") {
			listed = append(listed, s)
		} else if !ok {
			a.mu.Lock()
			a.ended[id] = true
			a.mu.Unlock()
		}
	}

	var reads []walked
	gap := false
	for _, s := range listed {
		a.mu.Lock()
		known, ok := a.sigs[s.ID]
		a.mu.Unlock()
		if ok && known == s.sig() && !ensureSessions[s.ID] {
			continue
		}
		evs, reached, err := a.walk(ctx, s.ID, cur, opt.Since, size, maxWalk)
		if err != nil {
			return provider.Page{}, mapErr(err)
		}
		if !reached {
			gap = true
		}
		for id := range ensure {
			if sid, eid, _ := strings.Cut(id, ":"); sid == s.ID && !hasEvent(evs, eid) {
				more, err := a.find(ctx, s.ID, eid)
				if err != nil {
					return provider.Page{}, mapErr(err)
				}
				evs = mergeEvents(evs, more)
			}
		}
		reads = append(reads, walked{s: s, events: evs})
	}
	return a.page(botID, reads, cur, opt, size, ensure, gap), nil
}

// agentSessions lists an agent's sessions, newest first. A backfill pages on
// while the sessions were made after Since.
func (a *Adapter) agentSessions(ctx context.Context, q url.Values, pages int, since time.Time) ([]sessionRow, error) {
	var out []sessionRow
	q = cloneQuery(q)
	for i := 0; i < pages; i++ {
		var p page
		if _, err := a.c.Do(ctx, http.MethodGet, "/v1/sessions", q, nil, &p); err != nil {
			return nil, err
		}
		old := false
		for _, r := range p.Data {
			var s sessionRow
			if json.Unmarshal(r, &s) != nil || s.ID == "" {
				continue
			}
			out = append(out, s)
			if t, err := time.Parse(time.RFC3339Nano, s.CreatedAt); err == nil && t.Before(since) {
				old = true
			}
		}
		if p.Next == nil || *p.Next == "" || old {
			break
		}
		q.Set("page", *p.Next)
	}
	a.mu.Lock()
	for _, s := range out {
		a.learn(s)
	}
	a.mu.Unlock()
	return out, nil
}

// walk reads one session newest first until it passes the cursor, reaches
// the start or Since, or reads maxWalk events. It returns them oldest first
// and reports whether it reached where it had to.
func (a *Adapter) walk(ctx context.Context, sessionID string, cur provider.Cursor, since time.Time, size, maxWalk int) ([]event, bool, error) {
	var out []event
	q := url.Values{"order": {"desc"}, "limit": {strconv.Itoa(size)}}
	read := 0
	for {
		var p page
		_, err := a.c.Do(ctx, http.MethodGet, "/v1/sessions/"+url.PathEscape(sessionID)+"/events", q, nil, &p)
		var api *claudeapi.APIError
		if errors.As(err, &api) && api.Status == http.StatusNotFound {
			return nil, true, nil // deleted since it was listed
		}
		if err != nil {
			return nil, false, err
		}
		oldest := int64(-1)
		for _, raw := range p.Data {
			read++
			if e, ok := parseEvent(raw); ok {
				out = append(out, e)
				if oldest < 0 || e.seq < oldest {
					oldest = e.seq
				}
			}
		}
		switch {
		case p.Next == nil || *p.Next == "" || len(p.Data) == 0:
			return reverse(out), true, nil // the start of the session
		case cur.LastSeq != nil && oldest >= 0 && oldest < *cur.LastSeq:
			return reverse(out), true, nil
		case cur.Empty() && since.IsZero():
			return reverse(out), true, nil // a first read: the newest page is enough
		case cur.Empty() && oldest >= 0 && oldest < since.UnixMilli():
			return reverse(out), true, nil
		case read >= maxWalk:
			return reverse(out), false, nil
		}
		q.Set("page", *p.Next)
	}
}

// find reads one session newest first until it finds an event the poller
// asked for again, at most ensureScan events. It returns what it read, so an
// ask's answer after it is known too.
func (a *Adapter) find(ctx context.Context, sessionID, eventID string) ([]event, error) {
	var out []event
	q := url.Values{"order": {"desc"}, "limit": {strconv.Itoa(eventsMax)}}
	for read := 0; read < ensureScan; {
		var p page
		if _, err := a.c.Do(ctx, http.MethodGet, "/v1/sessions/"+url.PathEscape(sessionID)+"/events", q, nil, &p); err != nil {
			var api *claudeapi.APIError
			if errors.As(err, &api) && api.Status == http.StatusNotFound {
				return nil, nil
			}
			return nil, err
		}
		found := false
		for _, raw := range p.Data {
			read++
			if e, ok := parseEvent(raw); ok {
				out = append(out, e)
				found = found || e.id == eventID
			}
		}
		if found || p.Next == nil || *p.Next == "" || len(p.Data) == 0 {
			break
		}
		q.Set("page", *p.Next)
	}
	return reverse(out), nil
}

// page turns what was read into entries. Call without a.mu held.
func (a *Adapter) page(botID string, reads []walked, cur provider.Cursor, opt provider.FetchOptions, size int, ensure map[string]bool, gap bool) provider.Page {
	a.mu.Lock()
	defer a.mu.Unlock()

	type item struct {
		e   provider.RawEntry
		seq int64
		pos int
	}
	var items []item
	pos := 0
	newest := int64(-1)
	if cur.LastSeq != nil {
		newest = *cur.LastSeq
	}
	newestID := cur.LastEntryID
	readSessions := map[string]walked{}

	for _, w := range reads {
		readSessions[w.s.ID] = w
		a.sigs[w.s.ID] = w.s.sig()
		for _, e := range w.events {
			if e.name != "" && (e.typ == "agent.tool_use" || e.typ == "agent.mcp_tool_use" || e.typ == "agent.custom_tool_use") {
				a.rememberName(e.id, e.name)
			}
		}
		terminated := w.s.Status == "terminated"
		for i, e := range w.events {
			if e.seq > newest || (e.seq == newest && newestID == "") {
				newest, newestID = e.seq, w.s.ID+":"+e.id
			}
			if e.noise() {
				continue
			}
			id := w.s.ID + ":" + e.id
			state := ""
			if e.asks() {
				state = askState(e.id, w.events[i+1:], terminated)
				if state == cnorm.AskPending {
					a.asks[id] = &trackedAsk{agent: botID, session: w.s, event: e.raw, seq: e.seq, state: state}
				} else {
					delete(a.asks, id)
				}
			}
			en := a.entry(botID, id, e.seq, w.s, e.raw, a.names[e.use], state)
			hash := shortHash(string(en.JSON))
			isNew := cur.LastSeq == nil || e.seq > *cur.LastSeq || (e.seq == *cur.LastSeq && id != cur.LastEntryID && a.hashes[id] == "")
			changed := !isNew && a.hashes[id] != "" && a.hashes[id] != hash
			if isNew || changed || ensure[id] {
				items = append(items, item{en, e.seq, pos})
				a.keep(id, hash)
			}
			pos++
		}
	}

	// Asks Semper returned earlier whose answer or end showed up in this read.
	ids := make([]string, 0, len(a.asks))
	for id := range a.asks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		t := a.asks[id]
		w, ok := readSessions[t.session.ID]
		if t.agent != botID || (!ok && !a.ended[t.session.ID]) {
			continue
		}
		_, eid, _ := strings.Cut(id, ":")
		state := cnorm.AskEnded
		if ok {
			state = askState(eid, w.events, w.s.Status == "terminated")
			t.session = w.s
		}
		if state == cnorm.AskPending && !ensure[id] {
			continue
		}
		en := a.entry(botID, id, t.seq, t.session, t.event, "", state)
		hash := shortHash(string(en.JSON))
		if a.hashes[id] != hash || ensure[id] {
			items = append(items, item{en, t.seq, pos})
			a.keep(id, hash)
			pos++
		}
		if state != cnorm.AskPending {
			delete(a.asks, id)
		}
	}

	sort.SliceStable(items, func(i, j int) bool {
		if items[i].seq != items[j].seq {
			return items[i].seq < items[j].seq
		}
		return items[i].pos < items[j].pos
	})
	if cur.Empty() && opt.Since.IsZero() && len(items) > size {
		items = items[len(items)-size:] // a first read without Since: the newest page
	}
	out := provider.Page{Next: cur, GapWalk: gap}
	for _, it := range items {
		out.Entries = append(out.Entries, it.e)
	}
	if newest >= 0 && (cur.LastSeq == nil || newest > *cur.LastSeq || (newest == *cur.LastSeq && newestID != cur.LastEntryID)) {
		n := newest
		out.Next = provider.Cursor{LastEntryID: newestID, LastSeq: &n}
	}
	return out
}

// askState says what became of a tool call that waited for a person, from
// the session's events after it: a confirmation, else a result (it ran, so
// someone allowed it), else the session's end.
func askState(eventID string, after []event, terminated bool) string {
	for _, e := range after {
		if e.use != eventID {
			continue
		}
		switch {
		case e.typ == "user.tool_confirmation" && e.res == "allow":
			return cnorm.AskAllowed
		case e.typ == "user.tool_confirmation":
			return cnorm.AskDenied
		case e.typ == "agent.tool_result" || e.typ == "agent.mcp_tool_result":
			return cnorm.AskAllowed
		}
	}
	if terminated {
		return cnorm.AskEnded
	}
	return cnorm.AskPending
}

// entry is what Semper records for one event (docs/CLAUDE_API.md 2.1). Call
// with a.mu held.
func (a *Adapter) entry(botID, id string, seq int64, s sessionRow, ev json.RawMessage, tool, state string) provider.RawEntry {
	session := map[string]any{"id": s.ID}
	if s.Title != nil && *s.Title != "" {
		session["title"] = *s.Title
	}
	if s.DeploymentID != nil && *s.DeploymentID != "" {
		session["deployment_id"] = *s.DeploymentID
	}
	if s.meta(metaKey, formerMetaKeys) == metaConversation {
		session["via"] = "semper"
	}
	m := map[string]any{"kind": "event", "id": id, "seq": seq, "session": session, "event": withoutFileData(ev)}
	if tool != "" {
		m["tool"] = tool
	}
	if state != "" {
		m["ask"] = state
	}
	b, _ := json.Marshal(m)
	n := seq
	return provider.RawEntry{Provider: ID, BotID: botID, EntryID: id, Seq: &n, JSON: b}
}

// keep remembers the hash of what Semper returned, for the newest few
// thousand entries. Call with a.mu held.
func (a *Adapter) keep(id, hash string) {
	if _, ok := a.hashes[id]; !ok {
		a.order = append(a.order, id)
	}
	a.hashes[id] = hash
	for len(a.order) > remember {
		delete(a.hashes, a.order[0])
		a.order = a.order[1:]
	}
}

// rememberName keeps a tool call's name, so its result can say which tool.
// Call with a.mu held.
func (a *Adapter) rememberName(id, name string) {
	if len(a.names) > remember {
		a.names = map[string]string{}
	}
	a.names[id] = name
}

func hasEvent(evs []event, id string) bool {
	for _, e := range evs {
		if e.id == id {
			return true
		}
	}
	return false
}

// mergeEvents joins two oldest-first lists without repeats, oldest first.
func mergeEvents(a, b []event) []event {
	seen := map[string]bool{}
	var out []event
	for _, e := range append(append([]event(nil), b...), a...) {
		if !seen[e.id] {
			seen[e.id] = true
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].seq < out[j].seq })
	return out
}

func reverse(evs []event) []event {
	for i, j := 0, len(evs)-1; i < j; i, j = i+1, j-1 {
		evs[i], evs[j] = evs[j], evs[i]
	}
	return evs
}

// ---------- sends ----------

// Send writes the prompt into Semper's conversation with the agent: a
// user.message in its session, or a new session that starts with it. Claude
// has no idempotency key, so a send whose outcome is unclear is checked, and
// sent again only when Semper knows nothing went out (SendStatus).
func (a *Adapter) Send(ctx context.Context, req provider.SendRequest) (provider.Delivery, error) {
	text := req.Text
	if strings.TrimSpace(text) == "" && len(req.Attachments) == 0 {
		return provider.DeliveryRejected, errors.New("the message is empty")
	}
	if err := attachLimits.Check(factsOf(req.Attachments)); err != nil {
		return provider.DeliveryRejected, err
	}
	at := &attempt{text: sentKey(text, req.Attachments)}
	a.mu.Lock()
	a.attempts[req.Nonce] = at
	a.mu.Unlock()

	conv, err := a.conversation(ctx, req.BotID)
	if err != nil {
		at.safe = true // nothing was sent yet
		return provider.DeliveryUnknown, mapErr(err)
	}
	if conv != "" {
		if a.waiting(conv) {
			at.safe = true
			return provider.DeliveryRejected, errors.New("the agent waits for your answer to a tool call first. Allow or deny it, then send again")
		}
		var res struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		body := map[string]any{"events": []any{userMessage(text, req.Attachments)}}
		_, err := a.c.Do(ctx, http.MethodPost, "/v1/sessions/"+url.PathEscape(conv)+"/events", nil, body, &res)
		var api *claudeapi.APIError
		switch {
		case err == nil:
			a.mu.Lock()
			a.sent[req.Nonce] = conv
			if len(res.Data) > 0 {
				a.sent[req.Nonce] = res.Data[0].ID
				a.claimed[res.Data[0].ID] = true
			}
			a.mu.Unlock()
			return provider.DeliveryAccepted, nil
		case errors.As(err, &api) && api.Status == http.StatusNotFound:
			a.mu.Lock() // the conversation is gone: start a new one
			delete(a.conv, req.BotID)
			a.ended[conv] = true
			a.mu.Unlock()
		case errors.As(err, &api) && (api.Status == http.StatusBadRequest || api.Status == http.StatusConflict) && a.over(ctx, req.BotID, conv):
			// The conversation ended since Semper last read it: start a new one.
		default:
			return a.refused(at, err)
		}
	}
	return a.start(ctx, req, at)
}

// over reports whether Semper's conversation has ended (terminated, archived
// or deleted), reading the session once. Then it forgets it. A failed read
// says no: the refusal stands.
func (a *Adapter) over(ctx context.Context, agent, sessionID string) bool {
	s, ok, err := a.session(ctx, sessionID)
	if err != nil || (ok && s.Status != "terminated" && s.ArchivedAt == nil) {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.conv[agent] == sessionID {
		delete(a.conv, agent)
	}
	a.ended[sessionID] = true
	return true
}

// start makes Semper's conversation with the agent: a session marked as Semper's,
// with the prompt as its first event. The nonce is in its metadata, so a
// check after a lost answer finds it.
func (a *Adapter) start(ctx context.Context, req provider.SendRequest, at *attempt) (provider.Delivery, error) {
	env, err := a.environment(ctx, req.BotID)
	if err != nil {
		at.safe = true
		if errors.Is(err, errNoEnvironment) {
			return provider.DeliveryRejected, err
		}
		return provider.DeliveryUnknown, mapErr(err)
	}
	body := map[string]any{"agent": req.BotID, "environment_id": env, "title": conversationName,
		"metadata":       map[string]string{metaKey: metaConversation, metaNonce: req.Nonce},
		"initial_events": []any{userMessage(req.Text, req.Attachments)}}
	var s sessionRow
	if _, err := a.c.Do(ctx, http.MethodPost, "/v1/sessions", nil, body, &s); err != nil {
		return a.refused(at, err)
	}
	a.mu.Lock()
	if s.ID != "" {
		a.learn(s)
		a.conv[req.BotID] = s.ID
		a.sent[req.Nonce] = s.ID
	}
	a.mu.Unlock()
	return provider.DeliveryAccepted, nil
}

// refused says what a failed send means. A 4xx refusal changed nothing. A
// 429, a refused key or a connection that never opened sent nothing either,
// so it may be sent again; anything else is unknown.
func (a *Adapter) refused(at *attempt, err error) (provider.Delivery, error) {
	var api *claudeapi.APIError
	var op *net.OpError
	switch {
	case errors.As(err, &api) && api.Status >= 400 && api.Status < 500 && api.Status != http.StatusTooManyRequests &&
		api.Status != http.StatusUnauthorized && api.Status != http.StatusForbidden && api.Status != http.StatusRequestTimeout:
		at.safe = true
		return provider.DeliveryRejected, fmt.Errorf("the agent's session refused the message: %s", api.Message)
	case errors.As(err, &api) && api.Status < 500:
		at.safe = true
	case errors.As(err, &op) && op.Op == "dial", errors.Is(err, claudeapi.ErrHostNotAllowed):
		at.safe = true
	}
	return provider.DeliveryUnknown, mapErr(err)
}

// userMessage is one user.message: the text (Claude takes no empty text
// block), then each file as an image or a document block (DECISIONS 135).
func userMessage(text string, files []provider.Attachment) map[string]any {
	var content []any
	if strings.TrimSpace(text) != "" {
		content = append(content, map[string]any{"type": "text", "text": text})
	}
	for _, f := range files {
		content = append(content, fileBlock(f))
	}
	return map[string]any{"type": "user.message", "content": content}
}

// waiting reports whether a session has a tool call waiting for a person: it
// takes no new message until that is answered.
func (a *Adapter) waiting(sessionID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, t := range a.asks {
		if t.session.ID == sessionID && t.state == cnorm.AskPending {
			return true
		}
	}
	return false
}

// conversation finds Semper's conversation with an agent: remembered, or a
// session marked as Semper's that has not ended. Empty when there is none.
func (a *Adapter) conversation(ctx context.Context, agent string) (string, error) {
	a.mu.Lock()
	id := a.conv[agent]
	a.mu.Unlock()
	if id != "" {
		return id, nil
	}
	if _, err := a.sessions(ctx, url.Values{"agent_id": {agent}, "limit": {strconv.Itoa(listPage)}}, 1); err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.conv[agent], nil
}

var errNoEnvironment = errors.New("no environment")

// environment is where Semper starts its conversation with an agent: the one
// the person chose, else the one the agent's newest session runs in, else
// the workspace's only environment. Otherwise Semper asks the person to choose.
func (a *Adapter) environment(ctx context.Context, agent string) (string, error) {
	if a.opt.EnvironmentID != "" {
		return a.opt.EnvironmentID, nil
	}
	recent, err := a.sessions(ctx, url.Values{"agent_id": {agent}, "limit": {"1"}}, 1)
	if err != nil {
		return "", err
	}
	if len(recent) > 0 && recent[0].Environment != "" {
		return recent[0].Environment, nil
	}
	raws, err := a.list(ctx, "/v1/environments", url.Values{"limit": {strconv.Itoa(listPage)}}, listPages)
	if err != nil {
		return "", err
	}
	var live []string
	for _, raw := range raws {
		var e struct {
			ID         string  `json:"id"`
			ArchivedAt *string `json:"archived_at"`
		}
		if json.Unmarshal(raw, &e) == nil && e.ID != "" && e.ArchivedAt == nil {
			live = append(live, e.ID)
		}
	}
	switch len(live) {
	case 1:
		return live[0], nil
	case 0:
		return "", fmt.Errorf("%w: your Claude workspace has no environment. Make one in the Claude Console, then send again", errNoEnvironment)
	}
	return "", fmt.Errorf("%w: this agent has no session yet and your workspace has %d environments. Choose one with semper claude connect --environment env_..., then send again", errNoEnvironment, len(live))
}

// SendStatus says what happened to a send. A send Semper saw accepted is
// accepted. Otherwise Semper looks for it: the conversation session it made
// (by the nonce in its metadata), or its message in the conversation. It is
// "not found", and sent again, only when Semper knows nothing went out.
// Anything else is unknown and never sent again.
func (a *Adapter) SendStatus(ctx context.Context, botID, nonce string) (provider.Delivery, error) {
	a.mu.Lock()
	_, sent := a.sent[nonce]
	at := a.attempts[nonce]
	a.mu.Unlock()
	if sent {
		return provider.DeliveryAccepted, nil
	}
	rows, err := a.sessions(ctx, url.Values{"agent_id": {botID}, "limit": {strconv.Itoa(sessionsPage)}}, 1)
	if err != nil {
		return provider.DeliveryUnknown, mapErr(err)
	}
	for _, s := range rows {
		if s.meta(metaNonce, formerMetaNonces) == nonce {
			a.mu.Lock()
			a.sent[nonce] = s.ID
			a.mu.Unlock()
			return provider.DeliveryAccepted, nil
		}
	}
	if at == nil {
		return provider.DeliveryUnknown, nil // after a restart: Semper does not know what it sent
	}
	if at.safe {
		return provider.DeliveryNotFound, nil
	}
	a.mu.Lock()
	conv := a.conv[botID]
	a.mu.Unlock()
	if conv == "" {
		return provider.DeliveryUnknown, nil
	}
	var p page
	q := url.Values{"order": {"desc"}, "limit": {"50"}}
	if _, err := a.c.Do(ctx, http.MethodGet, "/v1/sessions/"+url.PathEscape(conv)+"/events", q, nil, &p); err != nil {
		return provider.DeliveryUnknown, mapErr(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, raw := range p.Data {
		var e struct {
			ID      string          `json:"id"`
			Type    string          `json:"type"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(raw, &e) != nil || e.Type != "user.message" || a.claimed[e.ID] {
			continue
		}
		if messageKey(e.Content) == at.text {
			a.claimed[e.ID] = true
			a.sent[nonce] = e.ID
			return provider.DeliveryAccepted, nil
		}
	}
	return provider.DeliveryUnknown, nil
}

// ---------- answers ----------

var _ provider.Answerer = (*Adapter)(nil)

// AnswerAsk answers one tool call that waits for a person: approve sends
// allow for that call only, deny sends deny, and change sends deny with
// what to change as its deny_message, which Claude gives the agent as the
// refused call's result (DECISIONS 167). There is no other answer and no
// standing permission. The request quotes the session and the event the
// person saw.
func (a *Adapter) AnswerAsk(ctx context.Context, req provider.AnswerRequest) error {
	if req.AskKind != fact.AskPermission || (req.Action != provider.AnswerApprove && req.Action != provider.AnswerDeny && req.Action != provider.AnswerChange) {
		return fmt.Errorf("%w: Semper only allows or denies a Claude tool call, once", provider.ErrRefused)
	}
	why := strings.TrimSpace(req.Text)
	if req.Action == provider.AnswerChange && why == "" {
		return fmt.Errorf("%w: say what to change", provider.ErrRefused)
	}
	if req.RunID == "" || req.RequestID == "" {
		return fmt.Errorf("%w: Semper does not have this ask's ids", provider.ErrRefused)
	}
	a.mu.Lock()
	owner := a.owner[req.RunID]
	a.mu.Unlock()
	if owner != "" && owner != req.BotID {
		return fmt.Errorf("%w: this ask belongs to another agent", provider.ErrRefused)
	}
	confirm := map[string]any{"type": "user.tool_confirmation", "tool_use_id": req.RequestID, "result": "allow"}
	switch req.Action {
	case provider.AnswerDeny:
		confirm["result"] = "deny"
	case provider.AnswerChange:
		confirm["result"], confirm["deny_message"] = "deny", why
	}
	body := map[string]any{"events": []any{confirm}}
	_, err := a.c.Do(ctx, http.MethodPost, "/v1/sessions/"+url.PathEscape(req.RunID)+"/events", nil, body, nil)
	var api *claudeapi.APIError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &api) && api.Status == http.StatusNotFound:
		return fmt.Errorf("%w: Claude no longer knows this session", provider.ErrRefused)
	case errors.As(err, &api) && (api.Status == http.StatusBadRequest || api.Status == http.StatusConflict):
		return fmt.Errorf("%w: this tool call is no longer waiting in Claude: %s", provider.ErrRefused, api.Message)
	}
	return mapErr(err)
}

// ---------- errors ----------

// mapErr turns client failures into the provider errors the poller reacts to.
func mapErr(err error) error {
	var api *claudeapi.APIError
	var netErr net.Error
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return err
	case errors.As(err, &api) && (api.Status == http.StatusUnauthorized || api.Status == http.StatusForbidden):
		return fmt.Errorf("%w: Claude refused the API key: %w", provider.ErrAuthExpired, err)
	case errors.As(err, &api) && api.Status == http.StatusTooManyRequests:
		return fmt.Errorf("%w: %w", provider.ErrRateLimited, err)
	case errors.As(err, &api) && api.Status >= 500:
		return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	case errors.As(err, &netErr), errors.Is(err, context.DeadlineExceeded), errors.Is(err, claudeapi.ErrRedirect), errors.Is(err, claudeapi.ErrTooLarge):
		return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	return err
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}
