// Package hermes is the Hermes Agent provider adapter (docs/HERMES_API.md,
// DECISIONS 058). One Semper agent is one Hermes profile: its API server, on
// this computer or on another machine over https (DECISIONS 109), and that
// profile's API_SERVER_KEY. Every session of the profile (Telegram, CLI, cron,
// API) is read into the agent's one thread, in message order. Semper writes
// only in its own API session, and answers only the approvals and questions of
// runs it started: Approve is Hermes's "once", never "session" or "always".
package hermes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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
	"github.com/dalton-hq/semper/internal/provider/endpoint"
	hnorm "github.com/dalton-hq/semper/internal/provider/hermes/normalize"
	"github.com/dalton-hq/semper/internal/secrets"
)

// ID is this provider's id.
const ID provider.ID = "hermes"

// DefaultURL is where Hermes's API server listens unless told otherwise.
const DefaultURL = "http://127.0.0.1:8642"

// Paging limits from the API server (docs/HERMES_API.md 3).
const (
	sessionsPage   = 50  // GET /api/sessions default; max 200
	sessionPages   = 10  // how far a backfill pages through sessions
	messagesMax    = 500 // GET /api/sessions/{id}/messages max limit
	ensureScan     = 2000
	rememberHashes = 4000
)

// Profile is one connected Hermes profile.
type Profile struct {
	ID        string            // the Semper agent id: the profile's model id when it was connected
	Endpoint  endpoint.Endpoint // on this computer, or on another machine over https
	Key       string
	SessionID string // the Hermes session Semper talks in
	// ApprovalTimeout is the profile's approvals.timeout when the person told
	// Semper; 0 means Hermes's default (300 s). The API does not send it.
	ApprovalTimeout time.Duration
}

// Options configures an Adapter.
type Options struct {
	Registry *secrets.Registry // where keys are registered for redaction; default secrets.Default
	Now      func() time.Time  // default time.Now; the adapter's only clock
	Logger   *slog.Logger      // default discards
}

// Adapter implements provider.Provider for Hermes Agent.
type Adapter struct {
	opt        Options
	retryAfter time.Duration // the first wait before a dropped stream is opened again
	mu         sync.Mutex
	profiles   []*profile
	follower   *follower // while Follow runs
}

// profile is one profile's client and what the adapter remembers about it.
// Memory is an optimization and lets Semper notice rows edited in place; after
// a restart the adapter reads again and loses nothing it must not lose.
type profile struct {
	Profile
	c *Client

	mu         sync.Mutex
	name       string // the model id /v1/models advertises
	asked      bool   // this Hermes said what it supports since it last answered (learn)
	idempotent bool   // features.runs_idempotency.supported
	stops      bool   // features.run_stop: POST /v1/runs/{id}/stop (DECISIONS 204)
	sigs       map[string]string
	hashes     map[string]string // entry id: content hash of what Semper last returned
	hashOrder  []string
	where      map[string]string // message entry id: its session
	runs       map[string]*trackedRun
	byNonce    map[string]string
	prompts    map[string]*trackedPrompt // entry id: prompt

	// Cron jobs as routines (jobs.go): as last listed, by id and in order,
	// and when they were read; zero means read on the next roster read.
	jobs       map[string]provider.Routine
	jobList    []provider.Routine
	jobsReadAt time.Time
}

type trackedRun struct {
	id, status, tool string
	done             bool
	// The live follow (follow.go): following while its stream is read, lost
	// once Semper gave the stream up; end is the stream's run.failed,
	// run.cancelled or run.interrupted event, untouched; endedAt is when
	// Semper learned the run was over.
	following, lost bool
	end             json.RawMessage
	endedAt         time.Time
}

// trackedPrompt is a pending control of a run Semper started, and what became
// of it. Hermes keeps none of this once settled (docs/HERMES_API.md 4.5).
type trackedPrompt struct {
	runID, session string
	raw            json.RawMessage
	kind           string
	seenAt         time.Time
	timeout        time.Duration
	state          string // pending | approved | denied | answered | skipped | expired | settled
	answer         string
	answered       string // what Semper sent, until the prompt settles
	// sending is what Semper is sending while its call is out; a read in that
	// window leaves the prompt pending (gone notes it went) instead of calling
	// it settled somewhere Semper cannot see. The call's end settles it.
	sending string
	gone    bool
}

// New returns an adapter over the given profiles.
func New(profiles []Profile, o Options) *Adapter {
	if o.Registry == nil {
		o.Registry = secrets.Default
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	a := &Adapter{opt: o, retryAfter: time.Second}
	for _, p := range profiles {
		a.AddProfile(p)
	}
	return a
}

// AddProfile connects one more profile. A profile with the same id is replaced.
func (a *Adapter) AddProfile(p Profile) {
	np := &profile{Profile: p, c: NewClient(p.Endpoint, p.Key, a.opt.Registry), sigs: map[string]string{}, hashes: map[string]string{},
		where: map[string]string{}, runs: map[string]*trackedRun{}, byNonce: map[string]string{}, prompts: map[string]*trackedPrompt{}}
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, old := range a.profiles {
		if old.ID == p.ID {
			a.profiles[i] = np
			return
		}
	}
	a.profiles = append(a.profiles, np)
}

// Profiles returns the connected profiles.
func (a *Adapter) Profiles() []Profile {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]Profile, len(a.profiles))
	for i, p := range a.profiles {
		out[i] = p.Profile
	}
	return out
}

func (a *Adapter) profile(botID string) (*profile, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.profiles {
		if p.ID == botID {
			return p, nil
		}
	}
	return nil, fmt.Errorf("no connected Hermes profile %q", botID)
}

func (a *Adapter) all() []*profile {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*profile(nil), a.profiles...)
}

func (a *Adapter) ID() provider.ID { return ID }

// ToolVersion is the version Hermes Agent gives in its health answer (GET
// /health, HERMES_API 7), read from the first profile's address
// (provider.Versioner, DECISIONS 149). "" when it gives none.
func (a *Adapter) ToolVersion(ctx context.Context) (string, error) {
	ps := a.all()
	if len(ps) == 0 {
		return "", nil
	}
	var h struct {
		Version string `json:"version"`
	}
	if err := ps[0].c.do(ctx, http.MethodGet, "/health", nil, nil, "", &h); err != nil {
		return "", mapErr(err)
	}
	return strings.TrimSpace(h.Version), nil
}

// Capabilities: Hermes has no app Semper can open, so nothing is handed off.
// Semper approves once or denies, and answers a clarify with an option, words
// or skip. Cron jobs are the agent's routines.
func (a *Adapter) Capabilities() provider.Capabilities {
	return provider.Capabilities{ListBots: true, ReadHistory: true, Send: true, Approvals: true, LiveStatus: true, Routines: true,
		Stop: a.stops(),
		Asks: map[string][]string{
			fact.AskPermission: {provider.AnswerApprove, provider.AnswerDeny},
			fact.AskChoice:     {provider.AnswerChoose, provider.AnswerCustom, provider.AnswerSkip},
		},
		Attach: attachLimits}
}

// attachLimits: a Hermes run takes text only. POST /v1/runs reads input as a
// string (or the last item's content of a list), and nothing in the API server
// reads an image or a file from it (HERMES_API 4.5, DECISIONS 135).
var attachLimits = provider.AttachLimits{Name: "Hermes",
	WhyNot: "Hermes takes text only through its API, so Semper cannot send it files. Paste the words instead, or send the file in Hermes's own chat."}

// Connect checks every profile's key and learns what its server supports.
func (a *Adapter) Connect(ctx context.Context) error {
	for _, p := range a.all() {
		if err := p.connect(ctx); err != nil {
			return err
		}
	}
	return nil
}

// capabilities is the part of GET /v1/capabilities Semper reads.
type capabilities struct {
	Model    string `json:"model"`
	Features struct {
		RunsIdempotency struct {
			Supported bool `json:"supported"`
		} `json:"runs_idempotency"`
		RunStop bool `json:"run_stop"`
	} `json:"features"`
}

func (p *profile) connect(ctx context.Context) error {
	var c capabilities
	if err := p.c.do(ctx, http.MethodGet, "/v1/capabilities", nil, nil, "", &c); err != nil {
		return mapErr(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked = true
	p.idempotent = c.Features.RunsIdempotency.Supported
	p.stops = c.Features.RunStop
	if c.Model != "" {
		p.name = c.Model
	}
	return nil
}

// learn asks this Hermes what it supports when Semper does not know: Hermes
// was not up when Semper started, as after a restart of the computer, or it
// was away and may have been updated meanwhile (DECISIONS 326). A Hermes with
// no such page is not asked on every read.
func (p *profile) learn(ctx context.Context) error {
	p.mu.Lock()
	asked := p.asked
	p.mu.Unlock()
	if asked {
		return nil
	}
	err := p.connect(ctx)
	var api *APIError
	if errors.As(err, &api) && (api.Status == http.StatusNotFound || api.Status == http.StatusMethodNotAllowed || api.Status == http.StatusNotImplemented) {
		p.mu.Lock()
		p.asked = true
		p.mu.Unlock()
		return nil
	}
	return err
}

// Discover reads the model id a profile advertises: Semper uses it as the
// agent's id when the profile is connected (docs/HERMES_API.md 5).
func Discover(ctx context.Context, ep endpoint.Endpoint, key string, reg *secrets.Registry) (string, error) {
	c := NewClient(ep, key, reg)
	var models struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodGet, "/v1/models", nil, nil, "", &models); err != nil {
		return "", mapErr(err)
	}
	if len(models.Data) == 0 || models.Data[0].ID == "" {
		return "", errors.New("hermes did not say which profile this is")
	}
	return models.Data[0].ID, nil
}

// DisplayName is how Semper names a profile: its model id, or "Hermes" for the
// default profile, which advertises "hermes-agent".
func DisplayName(model string) string {
	if model == "" || model == "hermes-agent" {
		return "Hermes"
	}
	return model
}

// ---------- roster and live state ----------

type sessionRow struct {
	ID         string  `json:"id"`
	Source     string  `json:"source"`
	Title      string  `json:"title"`
	Count      int     `json:"message_count"`
	LastActive float64 `json:"last_active"`
	StartedAt  float64 `json:"started_at"`
}

func (s sessionRow) sig() string {
	return fmt.Sprintf("%d|%.6f", s.Count, s.LastActive)
}

// ListBots returns one agent per profile, with its live state from the runs
// Semper started (Hermes has no stream of all activity).
func (a *Adapter) ListBots(ctx context.Context) ([]provider.Bot, error) {
	var bots []provider.Bot
	for _, p := range a.all() {
		b, err := a.bot(ctx, p)
		if err != nil {
			// The next Hermes to answer may lack a capabilities endpoint.
			// Do not retry an uncertain send on the old server's promise.
			p.mu.Lock()
			p.asked = false
			p.idempotent = false
			p.stops = false
			p.mu.Unlock()
			return nil, err
		}
		bots = append(bots, b)
	}
	return bots, nil
}

func (a *Adapter) bot(ctx context.Context, p *profile) (provider.Bot, error) {
	if err := p.learn(ctx); err != nil {
		return provider.Bot{}, err
	}
	var models struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := p.c.do(ctx, http.MethodGet, "/v1/models", nil, nil, "", &models); err != nil {
		return provider.Bot{}, mapErr(err)
	}
	var raw json.RawMessage = []byte(`{}`)
	if len(models.Data) > 0 {
		raw = models.Data[0]
		var m struct{ ID string }
		if json.Unmarshal(raw, &m) == nil && m.ID != "" {
			p.mu.Lock()
			p.name = m.ID
			p.mu.Unlock()
		}
	}
	var list struct {
		Data []sessionRow `json:"data"`
	}
	if err := p.c.do(ctx, http.MethodGet, "/api/sessions", url.Values{"limit": {"1"}}, nil, "", &list); err != nil {
		return provider.Bot{}, mapErr(err)
	}
	if err := a.refreshRuns(ctx, p); err != nil {
		return provider.Bot{}, err
	}
	routines := a.routines(ctx, p)

	p.mu.Lock()
	defer p.mu.Unlock()
	b := provider.Bot{ID: p.ID, Name: DisplayName(p.name), Title: "Hermes Agent", Raw: raw, Routines: routines}
	newest := []string{}
	if len(list.Data) > 0 {
		s := list.Data[0]
		newest = append(newest, s.ID, s.sig())
		if s.LastActive > 0 {
			b.LastActivityAt = time.UnixMilli(int64(s.LastActive * 1000)).UTC()
		}
	}
	for _, r := range p.runs {
		if !r.done {
			b.Running = true
			if r.tool != "" {
				b.Activity = r.tool
			}
		}
	}
	ids := make([]string, 0, len(p.prompts))
	for id, pr := range p.prompts {
		if pr.state == "pending" {
			b.AwaitingUser = true
		}
		ids = append(ids, id+"="+pr.state)
	}
	sort.Strings(ids)
	b.NewestEntryID = shortHash(strings.Join(append(newest, ids...), "\x00"))
	return b, nil
}

// refreshRuns reads every run Semper started that is not over, and records
// its pending prompts: new ones, and ones that settled.
func (a *Adapter) refreshRuns(ctx context.Context, p *profile) error {
	p.mu.Lock()
	var ids []string
	for id, r := range p.runs {
		if !r.done {
			ids = append(ids, id)
		}
	}
	p.mu.Unlock()
	sort.Strings(ids)
	for _, id := range ids {
		if err := a.refreshRun(ctx, p, id); err != nil {
			return err
		}
		a.follow(p, id) // a run found again after a restart, or before Follow ran
	}
	return nil
}

type runStatus struct {
	RunID      string            `json:"run_id"`
	Status     string            `json:"status"`
	SessionID  string            `json:"session_id"`
	Tool       string            `json:"tool"`
	Generation *int64            `json:"execution_generation"`
	Pending    []json.RawMessage `json:"pending_controls"`
}

func (a *Adapter) refreshRun(ctx context.Context, p *profile, runID string) error {
	var st runStatus
	err := p.c.do(ctx, http.MethodGet, "/v1/runs/"+url.PathEscape(runID), nil, nil, "", &st)
	var api *APIError
	if errors.As(err, &api) && api.Status == http.StatusNotFound {
		// Hermes no longer knows the run: it is over for Semper.
		p.mu.Lock()
		if r := p.runs[runID]; r != nil {
			r.done = true
		}
		a.settleGone(p, runID, nil)
		p.mu.Unlock()
		return nil
	}
	if err != nil {
		return mapErr(err)
	}
	now := a.opt.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.runs[runID]
	if r == nil {
		r = &trackedRun{id: runID}
		p.runs[runID] = r
	}
	r.status = st.Status
	if st.Tool != "" || !r.following {
		r.tool = st.Tool
	}
	switch st.Status {
	case "completed", "failed", "cancelled", "interrupted":
		if !r.done {
			r.endedAt = now
		}
		r.done = true
	}
	live := map[string]bool{}
	for _, raw := range st.Pending {
		var c struct {
			Kind     string `json:"kind"`
			PromptID string `json:"prompt_id"`
		}
		if json.Unmarshal(raw, &c) != nil || c.PromptID == "" {
			continue
		}
		id := askEntryID(runID, c.PromptID)
		live[id] = true
		pr := p.prompts[id]
		if pr == nil || pr.state != "pending" {
			timeout := hnorm.DefaultApprovalTimeout
			switch {
			case c.Kind == "clarify":
				timeout = hnorm.DefaultClarifyTimeout
			case p.ApprovalTimeout > 0:
				timeout = p.ApprovalTimeout
			}
			pr = &trackedPrompt{runID: runID, session: st.SessionID, kind: c.Kind, seenAt: now, timeout: timeout, state: "pending"}
			p.prompts[id] = pr
		}
		pr.raw = raw // a new generation of the same prompt is a new version of its entry
	}
	a.settleGone(p, runID, live)
	return nil
}

// settleGone closes the pending prompts of a run that are no longer pending:
// with what Semper sent, else expired when their deadline passed, else
// settled somewhere Semper cannot see. Call with p.mu held.
func (a *Adapter) settleGone(p *profile, runID string, live map[string]bool) {
	now := a.opt.Now()
	for id, pr := range p.prompts {
		if pr.runID != runID || pr.state != "pending" || live[id] {
			continue
		}
		if pr.sending != "" && pr.answered == "" {
			pr.gone = true // Semper's answer is on its way: its call says how it ended
			continue
		}
		pr.settle(now)
	}
}

// settle closes a prompt that is no longer pending: with what Semper sent,
// else expired when its deadline passed, else settled where Semper cannot see.
func (pr *trackedPrompt) settle(now time.Time) {
	switch {
	case pr.answered != "":
		pr.state = pr.answered
	case !now.Before(pr.seenAt.Add(pr.timeout)):
		pr.state = "expired"
	default:
		pr.state = "settled"
	}
}

func askEntryID(runID, promptID string) string { return "ask:" + runID + ":" + promptID }

// parseAskEntryID returns the run of an ask entry id, or false.
func parseAskEntryID(id string) (string, bool) {
	rest, ok := strings.CutPrefix(id, "ask:")
	if !ok {
		return "", false
	}
	run, _, ok := strings.Cut(rest, ":")
	return run, ok && run != ""
}

// askEntry is what Semper records for a prompt (docs/HERMES_API.md 2.2).
func (pr *trackedPrompt) entry(id string) provider.RawEntry {
	m := map[string]any{"kind": "ask", "id": id, "run_id": pr.runID, "session_id": pr.session,
		"seen_at_ms": pr.seenAt.UnixMilli(), "timeout_s": int(pr.timeout / time.Second), "state": pr.state, "prompt": pr.raw}
	if pr.state == "answered" {
		m["answer"] = pr.answer
	}
	b, _ := json.Marshal(m)
	return provider.RawEntry{Provider: ID, EntryID: id, JSON: b}
}

// ---------- history ----------

type message struct {
	ID        int64   `json:"id"`
	Timestamp float64 `json:"timestamp"`
	raw       json.RawMessage
}

type readMessage struct {
	m       message
	session sessionRow
}

// Fetch reads what is new since the cursor (ARCHITECTURE 9.3). A message's id
// is one counter for the whole profile, so it is the seq. Sessions whose
// count or last activity changed are read newest first, page by page, until
// the cursor, the start, Since, or MaxWalk; then come the prompts of runs
// Semper started. Rows edited in place come back when their session is read.
func (a *Adapter) Fetch(ctx context.Context, botID string, cur provider.Cursor, opt provider.FetchOptions) (provider.Page, error) {
	p, err := a.profile(botID)
	if err != nil {
		return provider.Page{}, err
	}
	size := opt.PageSize
	if size <= 0 {
		size = 50
	}
	if size > messagesMax {
		size = messagesMax
	}
	maxWalk := opt.MaxWalk
	if maxWalk <= 0 {
		maxWalk = 1000
	}
	ensure := map[string]bool{}
	for _, id := range opt.EnsureIDs {
		ensure[id] = true
	}

	// Runs first: an ask entry the poller wants again names its run, so a
	// fresh adapter finds the prompts of runs it did not start itself.
	for id := range ensure {
		if run, ok := parseAskEntryID(id); ok {
			p.mu.Lock()
			if p.runs[run] == nil {
				p.runs[run] = &trackedRun{id: run}
			}
			p.mu.Unlock()
		}
	}
	if err := a.refreshRuns(ctx, p); err != nil {
		return provider.Page{}, err
	}

	sessions, err := a.sessions(ctx, p, cur, opt.Since)
	if err != nil {
		return provider.Page{}, err
	}
	var read []readMessage
	gap := false
	sigs := map[string]string{}
	for _, s := range sessions {
		p.mu.Lock()
		known, seen := p.sigs[s.ID]
		p.mu.Unlock()
		if seen && known == s.sig() {
			continue
		}
		msgs, reached, err := a.walk(ctx, p, s.ID, cur, opt.Since, size, maxWalk)
		if err != nil {
			return provider.Page{}, err
		}
		if !reached {
			gap = true
		}
		for _, m := range msgs {
			read = append(read, readMessage{m, s})
		}
		sigs[s.ID] = s.sig()
	}

	// Entries the poller asks for again (an open ask, a changed entry).
	for id := range ensure {
		if _, ok := parseAskEntryID(id); ok || containsMsg(read, id) {
			continue
		}
		m, s, ok, err := a.find(ctx, p, id, sessions)
		if err != nil {
			return provider.Page{}, err
		}
		if ok {
			read = append(read, readMessage{m, s})
		}
	}

	sort.Slice(read, func(i, j int) bool { return read[i].m.ID < read[j].m.ID })
	if cur.Empty() && opt.Since.IsZero() && len(read) > size {
		read = read[len(read)-size:] // a first read without Since: the newest page
	}

	page := provider.Page{Next: cur, GapWalk: gap}
	p.mu.Lock()
	defer p.mu.Unlock()
	seenID := map[string]bool{}
	var newest int64
	for _, rm := range read {
		id := "m" + strconv.FormatInt(rm.m.ID, 10)
		if seenID[id] {
			continue
		}
		seenID[id] = true
		e := p.messageEntry(id, rm)
		hash := shortHash(string(e.JSON))
		p.where[id] = rm.session.ID
		isNew := cur.LastSeq == nil || rm.m.ID > *cur.LastSeq
		changed := !isNew && p.hashes[id] != "" && p.hashes[id] != hash
		if isNew || changed || ensure[id] {
			page.Entries = append(page.Entries, e)
			p.remember(id, hash)
		}
		if rm.m.ID > newest {
			newest = rm.m.ID
		}
	}
	if newest > 0 && (cur.LastSeq == nil || newest > *cur.LastSeq) {
		n := newest
		page.Next = provider.Cursor{LastEntryID: "m" + strconv.FormatInt(n, 10), LastSeq: &n}
	}
	for id, sig := range sigs {
		p.sigs[id] = sig
	}

	// Prompts: new or changed since Semper last returned them, and any asked for.
	ids := make([]string, 0, len(p.prompts))
	for id := range p.prompts {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		e := p.prompts[id].entry(id)
		e.BotID = botID
		hash := shortHash(string(e.JSON))
		if p.hashes[id] != hash || ensure[id] {
			page.Entries = append(page.Entries, e)
			p.remember(id, hash)
		}
	}
	// How runs Semper started ended, when they did not complete.
	runIDs := make([]string, 0, len(p.runs))
	for id, r := range p.runs {
		if r.done && endsBadly(r.status) {
			runIDs = append(runIDs, id)
		}
	}
	sort.Strings(runIDs)
	for _, id := range runIDs {
		e := p.runs[id].endEntry(p.SessionID)
		if hash := shortHash(string(e.JSON)); p.hashes[e.EntryID] != hash {
			page.Entries = append(page.Entries, e)
			p.remember(e.EntryID, hash)
		}
	}
	for i := range page.Entries {
		page.Entries[i].BotID = botID
	}
	return page, nil
}

func containsMsg(read []readMessage, id string) bool {
	for _, rm := range read {
		if "m"+strconv.FormatInt(rm.m.ID, 10) == id {
			return true
		}
	}
	return false
}

// messageEntry is what Semper records for one row (docs/HERMES_API.md 2.1): the
// row untouched, with its session. Call with p.mu held.
func (p *profile) messageEntry(id string, rm readMessage) provider.RawEntry {
	session := map[string]any{"id": rm.session.ID, "source": rm.session.Source}
	if rm.session.Title != "" {
		session["title"] = rm.session.Title
	}
	m := map[string]any{"kind": "message", "id": id, "seq": rm.m.ID, "session": session, "message": rm.m.raw}
	if rm.session.ID == p.SessionID {
		m["via"] = "semper"
	}
	b, _ := json.Marshal(m)
	seq := rm.m.ID
	return provider.RawEntry{Provider: ID, EntryID: id, Seq: &seq, JSON: b}
}

// remember keeps the hash of what Semper returned, for the newest few thousand
// entries. Call with p.mu held.
func (p *profile) remember(id, hash string) {
	if _, ok := p.hashes[id]; !ok {
		p.hashOrder = append(p.hashOrder, id)
	}
	p.hashes[id] = hash
	for len(p.hashOrder) > rememberHashes {
		delete(p.hashes, p.hashOrder[0])
		p.hashOrder = p.hashOrder[1:]
	}
}

// sessions lists the profile's sessions, freshest first, every surface. A
// backfill (Since) pages on while sessions are recent enough.
func (a *Adapter) sessions(ctx context.Context, p *profile, cur provider.Cursor, since time.Time) ([]sessionRow, error) {
	var out []sessionRow
	seen := map[string]bool{}
	pages := 1
	if cur.Empty() && !since.IsZero() {
		pages = sessionPages
	}
	for i := 0; i < pages; i++ {
		var list struct {
			Data    []sessionRow `json:"data"`
			HasMore bool         `json:"has_more"`
		}
		q := url.Values{"limit": {strconv.Itoa(sessionsPage)}, "offset": {strconv.Itoa(i * sessionsPage)}}
		if err := p.c.do(ctx, http.MethodGet, "/api/sessions", q, nil, "", &list); err != nil {
			return nil, mapErr(err)
		}
		old := false
		for _, s := range list.Data {
			if seen[s.ID] { // pinned sessions come back on every page
				continue
			}
			seen[s.ID] = true
			out = append(out, s)
			if !since.IsZero() && s.LastActive > 0 && s.LastActive < float64(since.UnixMilli())/1000 {
				old = true
			}
		}
		if !list.HasMore || old {
			break
		}
	}
	return out, nil
}

// walk reads one session newest first until it reaches the cursor, the
// start, Since, or maxWalk. It reports whether it reached the cursor (or
// the start, or Since).
func (a *Adapter) walk(ctx context.Context, p *profile, sessionID string, cur provider.Cursor, since time.Time, size, maxWalk int) ([]message, bool, error) {
	var out []message
	for offset := 0; ; offset += size {
		page, err := a.messages(ctx, p, sessionID, size, offset)
		if err != nil {
			return nil, false, err
		}
		out = append(out, page...)
		switch {
		case len(page) < size:
			return out, true, nil // the start of the session
		case cur.LastSeq != nil && page[0].ID <= *cur.LastSeq:
			return out, true, nil
		case cur.Empty() && since.IsZero():
			return out, true, nil // a first read: the newest page is enough
		case cur.Empty() && page[0].Timestamp > 0 && page[0].Timestamp < float64(since.UnixMilli())/1000:
			return out, true, nil
		case len(out) >= maxWalk:
			return out, false, nil
		}
	}
}

// messages reads one page of a session, newest rows first by offset, oldest
// first inside the page.
func (a *Adapter) messages(ctx context.Context, p *profile, sessionID string, limit, offset int) ([]message, error) {
	var res struct {
		Data []json.RawMessage `json:"data"`
	}
	q := url.Values{"order": {"latest"}, "limit": {strconv.Itoa(limit)}, "offset": {strconv.Itoa(offset)}}
	err := p.c.do(ctx, http.MethodGet, "/api/sessions/"+url.PathEscape(sessionID)+"/messages", q, nil, "", &res)
	var api *APIError
	if errors.As(err, &api) && api.Status == http.StatusNotFound {
		return nil, nil // deleted since it was listed
	}
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]message, 0, len(res.Data))
	for _, raw := range res.Data {
		var m message
		if json.Unmarshal(raw, &m) != nil || m.ID == 0 {
			continue
		}
		m.raw = raw
		out = append(out, m)
	}
	return out, nil
}

// find looks for one message the poller asked for again: in the session Semper
// saw it in, else in the recent sessions, at most ensureScan rows.
func (a *Adapter) find(ctx context.Context, p *profile, entryID string, sessions []sessionRow) (message, sessionRow, bool, error) {
	n, err := strconv.ParseInt(strings.TrimPrefix(entryID, "m"), 10, 64)
	if err != nil || !strings.HasPrefix(entryID, "m") {
		return message{}, sessionRow{}, false, nil
	}
	p.mu.Lock()
	where := p.where[entryID]
	p.mu.Unlock()
	order := sessions
	if where != "" {
		for _, s := range sessions {
			if s.ID == where {
				order = append([]sessionRow{s}, sessions...)
				break
			}
		}
	}
	scanned := 0
	for _, s := range order {
		for offset := 0; scanned < ensureScan; offset += messagesMax {
			page, err := a.messages(ctx, p, s.ID, messagesMax, offset)
			if err != nil {
				return message{}, sessionRow{}, false, err
			}
			scanned += len(page)
			for _, m := range page {
				if m.ID == n {
					return m, s, true, nil
				}
			}
			if len(page) < messagesMax || (len(page) > 0 && page[0].ID < n) {
				break
			}
		}
	}
	return message{}, sessionRow{}, false, nil
}

// ---------- sends ----------

// Send starts a run in Semper's own session, with the nonce as its
// Idempotency-Key: a retry with the same nonce is the same run.
func (a *Adapter) Send(ctx context.Context, req provider.SendRequest) (provider.Delivery, error) {
	if len(req.Attachments) > 0 { // the API refuses these first; nothing goes out without the files
		return provider.DeliveryRejected, provider.Words(attachLimits.WhyNot)
	}
	p, err := a.profile(req.BotID)
	if err != nil {
		return provider.DeliveryRejected, err
	}
	var res struct {
		RunID string `json:"run_id"`
	}
	err = p.c.do(ctx, http.MethodPost, "/v1/runs", nil, map[string]any{"input": req.Text, "session_id": p.SessionID}, req.Nonce, &res)
	var api *APIError
	switch {
	case err == nil && res.RunID != "":
		p.mu.Lock()
		p.byNonce[req.Nonce] = res.RunID
		if p.runs[res.RunID] == nil {
			p.runs[res.RunID] = &trackedRun{id: res.RunID, status: "queued"}
		}
		p.mu.Unlock()
		a.follow(p, res.RunID)
		return provider.DeliveryAccepted, nil
	case err == nil:
		return provider.DeliveryUnknown, errors.New("hermes took the run but did not say its id")
	case errors.As(err, &api) && api.Status == http.StatusServiceUnavailable && api.Code == "admission_queued":
		return provider.DeliveryAccepted, nil // "your input is saved and will run once": never resend
	case errors.As(err, &api) && (api.Status == http.StatusBadRequest || api.Status == http.StatusConflict || api.Status == http.StatusRequestEntityTooLarge):
		return provider.DeliveryRejected, fmt.Errorf("hermes refused the prompt: %s", refusal(api))
	}
	return provider.DeliveryUnknown, mapErr(err)
}

// refusal says in plain words why Hermes refused a run.
func refusal(api *APIError) string {
	switch api.Code {
	case "permission_denied":
		return "that conversation belongs to another Hermes surface, and Semper writes only in its own"
	case "not_found":
		return "Semper's conversation in Hermes was deleted. Connect Hermes again to start a new one"
	case "idempotency_key_conflict":
		return "it already took a different message under this key"
	}
	return api.Message
}

// SendStatus says what happened to a send. A run Semper knows is accepted. An
// unknown nonce (after a restart, or a send whose answer was lost) is "not
// found" only when Hermes keeps an Idempotency-Key ledger, so the outbox's
// resend with the same key is replayed and never runs twice; otherwise it
// is unknown and never resent.
func (a *Adapter) SendStatus(ctx context.Context, botID, nonce string) (provider.Delivery, error) {
	p, err := a.profile(botID)
	if err != nil {
		return provider.DeliveryUnknown, err
	}
	p.mu.Lock()
	runID, known := p.byNonce[nonce]
	idem := p.idempotent
	p.mu.Unlock()
	if !known {
		if idem {
			return provider.DeliveryNotFound, nil
		}
		return provider.DeliveryUnknown, nil
	}
	if err := a.refreshRun(ctx, p, runID); err != nil {
		return provider.DeliveryUnknown, err
	}
	return provider.DeliveryAccepted, nil
}

// ---------- answers ----------

var _ provider.Answerer = (*Adapter)(nil)

// AnswerAsk answers one prompt of a run Semper started. Approve is "once" and
// deny is "deny": Semper never sends "session" or "always", which would change
// Hermes's allowlist (PROVIDERS 5.4). A clarify takes an option, words, or
// "" to skip. The request quotes the prompt id and generation the person
// saw; Hermes refuses a stale one.
func (a *Adapter) AnswerAsk(ctx context.Context, req provider.AnswerRequest) error {
	p, err := a.profile(req.BotID)
	if err != nil {
		return fmt.Errorf("%w: %w", provider.ErrRefused, err)
	}
	if req.RunID == "" || req.RequestID == "" || req.Generation == nil {
		return fmt.Errorf("%w: Semper does not have this ask's ids", provider.ErrRefused)
	}
	var path, field, value, outcome, answer string
	switch {
	case req.AskKind == fact.AskPermission && req.Action == provider.AnswerApprove:
		path, field, value, outcome = "approval", "choice", "once", "approved"
	case req.AskKind == fact.AskPermission && req.Action == provider.AnswerDeny:
		path, field, value, outcome = "approval", "choice", "deny", "denied"
	case req.AskKind == fact.AskChoice && req.Action == provider.AnswerChoose && len(req.Values) == 1 && req.Values[0] != "":
		path, field, value, outcome, answer = "clarify", "answer", req.Values[0], "answered", req.Values[0]
	case req.AskKind == fact.AskChoice && req.Action == provider.AnswerCustom && strings.TrimSpace(req.Text) != "":
		path, field, value, outcome, answer = "clarify", "answer", req.Text, "answered", req.Text
	case req.AskKind == fact.AskChoice && req.Action == provider.AnswerSkip:
		path, field, value, outcome = "clarify", "answer", "", "skipped"
	default:
		return fmt.Errorf("%w: Semper does not %s a %s ask in Hermes", provider.ErrRefused, req.Action, req.AskKind)
	}
	body := map[string]any{"request_id": req.RequestID, "execution_generation": *req.Generation, field: value}
	var res struct {
		Status string `json:"status"`
	}
	id := askEntryID(req.RunID, req.RequestID)
	p.mu.Lock()
	if pr := p.prompts[id]; pr != nil {
		pr.sending = outcome // Hermes settles the prompt before it answers this call
	}
	p.mu.Unlock()
	err = p.c.do(ctx, http.MethodPost, "/v1/runs/"+url.PathEscape(req.RunID)+"/"+path, nil, body, "", &res)
	defer a.sent(p, id) // after the switch below records what Hermes took
	var api *APIError
	switch {
	case err == nil && res.Status == "already_resolved":
		return fmt.Errorf("%w: Hermes says this was already answered", provider.ErrRefused)
	case err == nil:
		p.mu.Lock()
		if p.runs[req.RunID] == nil {
			p.runs[req.RunID] = &trackedRun{id: req.RunID}
		}
		if pr := p.prompts[id]; pr != nil {
			pr.answered, pr.answer = outcome, answer
		}
		p.mu.Unlock()
		return nil
	case errors.As(err, &api) && api.Status == http.StatusNotFound:
		return fmt.Errorf("%w: Hermes no longer knows this run", provider.ErrRefused)
	case errors.As(err, &api) && api.Status == http.StatusConflict:
		return fmt.Errorf("%w: this ask is no longer waiting in Hermes (%s)", provider.ErrRefused, api.Code)
	case errors.As(err, &api) && api.Status == http.StatusBadRequest:
		return fmt.Errorf("%w: Hermes did not accept the answer: %s", provider.ErrRefused, api.Message)
	}
	return mapErr(err)
}

// sent ends Semper's call for a prompt: a prompt that went while the call was
// out settles now, with Semper's answer when Hermes took it (AnswerAsk
// recorded it), else by the usual rules.
func (a *Adapter) sent(p *profile, id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pr := p.prompts[id]
	if pr == nil {
		return
	}
	pr.sending = ""
	if pr.gone && pr.state == "pending" {
		pr.settle(a.opt.Now())
	}
	pr.gone = false
}

// ---------- errors ----------

// NeedsHTTPS is what Semper says about a plain http address for a Hermes on
// another machine (DECISIONS 109).
const NeedsHTTPS = "Use an https address for a Hermes on another machine. Tailscale Serve or a reverse proxy gives you one."

// RefusedAddress says in words why Semper will not send a key to a Hermes
// address endpoint.Parse refused, and what to use instead. It never repeats
// the address, which may carry a password.
func RefusedAddress(err error) string {
	if errors.Is(err, endpoint.ErrNeedsHTTPS) {
		return NeedsHTTPS
	}
	why := "it is not an address Semper can use"
	var r *endpoint.RefusedError
	if errors.As(err, &r) {
		why = r.Why
	}
	return "Semper cannot use that Hermes address: " + why + ". Use " + DefaultURL + " on this computer, or an https address for another machine."
}

// mapErr turns client failures into the provider errors the poller reacts to.
// A certificate that did not pass the check is unavailable, with the problem
// named (provider.CertificateError): nothing was sent.
func mapErr(err error) error {
	var api *APIError
	var netErr net.Error
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return err
	case endpoint.CertProblem(err) != "":
		return fmt.Errorf("%w: %w", provider.ErrUnavailable, &provider.CertificateError{Problem: endpoint.CertProblem(err), Err: err})
	case errors.As(err, &api) && (api.Status == http.StatusUnauthorized || api.Status == http.StatusForbidden):
		return fmt.Errorf("%w: hermes refused the key: %w", provider.ErrAuthExpired, err)
	case errors.As(err, &api) && api.Status == http.StatusTooManyRequests:
		return fmt.Errorf("%w: %w", provider.ErrRateLimited, err)
	case errors.As(err, &api) && api.Status >= 500:
		return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	case errors.As(err, &netErr), errors.Is(err, context.DeadlineExceeded), errors.Is(err, ErrRedirect), errors.Is(err, ErrTooLarge):
		return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	return err
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}
