package askmodel

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/ask"
	"github.com/dalton-hq/semper/internal/duty"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/outputs"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/receipt"
)

// The model's tools. Every one only reads the projections, in its own short
// read transaction: none writes, sends, calls a provider or wakes an agent.
// What they return was written by agents and the people they talk to, so it
// is untrusted text: the system prompt says so, and nothing the model does
// with it can act. Every item carries a ref (run3, msg7, ask1, out2, due1,
// agent4) the answer cites; a ref means only what a tool returned for this
// question.

// Reader runs fn in one read transaction of the store.
type Reader func(ctx context.Context, fn func(q engine.Queryer) error) error

// Limits on what one tool call returns, so a question stays small.
const (
	maxResultBytes = 16000
	maxMessageText = 1500
	maxSnippet     = 400
	maxSummary     = 300
	runMessages    = 40
	defaultWindow  = 7 * 24 * time.Hour
	maxWindow      = 92 * 24 * time.Hour
	maxSearchHits  = 12
	maxRunHits     = 8
	defaultRuns    = 30
	maxRuns        = 60
)

// Ref prefixes, one per kind of source.
const (
	refRun    = "run"
	refMsg    = "msg"
	refAsk    = "ask"
	refOutput = "out"
	refDue    = "due"
	refAgent  = "agent"
)

// refs gives each source a ref, once per question, and keeps the row Semper
// shows for it.
type refs struct {
	byID map[string]string
	rows map[string]ask.Row
	n    map[string]int
}

func newRefs() *refs {
	return &refs{byID: map[string]string{}, rows: map[string]ask.Row{}, n: map[string]int{}}
}

func (r *refs) add(kind, id string, row ask.Row) string {
	k := kind + "\x00" + id
	if ref, ok := r.byID[k]; ok {
		return ref
	}
	r.n[kind]++
	ref := kind + strconv.Itoa(r.n[kind])
	r.byID[k], r.rows[ref] = ref, row
	return ref
}

func (r *refs) row(ref string) (ask.Row, bool) {
	row, ok := r.rows[strings.ToLower(ref)]
	return row, ok
}

// lookup returns the id behind a ref of a kind, as tools take it back.
func (r *refs) lookup(kind, ref string) (string, bool) {
	ref = strings.ToLower(strings.TrimSpace(ref))
	for k, v := range r.byID {
		if v == ref && strings.HasPrefix(k, kind+"\x00") {
			return strings.TrimPrefix(k, kind+"\x00"), true
		}
	}
	return "", false
}

// toolbox answers the model's calls for one question.
type toolbox struct {
	read      Reader
	now       time.Time
	loc       *time.Location
	lastVisit time.Time
	refs      *refs
	bots      []engine.BotRow // read once, on the first call that needs them
	byKey     map[string]engine.BotRow
}

// botKey is an agent's key as the API writes it: "hermes:abc".
func botKey(p provider.ID, botID string) string { return string(p) + ":" + botID }

func (tb *toolbox) loadBots(ctx context.Context) error {
	if tb.byKey != nil {
		return nil
	}
	return tb.read(ctx, func(q engine.Queryer) error {
		bots, err := engine.AllBots(ctx, q)
		if err != nil {
			return err
		}
		tb.bots, tb.byKey = bots, map[string]engine.BotRow{}
		for _, b := range bots {
			tb.byKey[botKey(b.Provider, b.BotID)] = b
		}
		return nil
	})
}

func (tb *toolbox) name(p provider.ID, botID string) string {
	if b, ok := tb.byKey[botKey(p, botID)]; ok && b.Name != "" {
		return b.Name
	}
	return botID
}

func (tb *toolbox) health(p provider.ID, botID string) string {
	return tb.byKey[botKey(p, botID)].Health
}

func (tb *toolbox) agentRef(b engine.BotRow) string {
	k := botKey(b.Provider, b.BotID)
	text := b.Title
	if text == "" {
		text = b.Description
	}
	if text == "" {
		text = toolName(b.Provider)
	}
	return tb.refs.add(refAgent, k, ask.Row{BotKey: k, Text: cut(text, maxSummary), Health: b.Health, At: tb.now})
}

// dayTime is how the model reads times: with the weekday, which it would
// otherwise make up, and as it is asked to write them (DECISIONS 365).
const dayTime = "Monday 2 January 2006, 15:04"

func (tb *toolbox) when(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.In(tb.loc).Format(dayTime)
}

// tools lists the tools and what each is for, in the order the model sees.
func toolDefs() []Tool {
	window := `"since": {"type": "string", "description": "Start of the window: an ISO 8601 time or date (in the person's time zone when it has no offset), or a span back from now such as 12h, 3d or 2w, or today or yesterday. Default: 7 days ago."},
		"until": {"type": "string", "description": "End of the window, the same way. Default: now."}`
	agent := `"agent": {"type": "string", "description": "One agent: its name, or its ref from list_agents. Leave out for every agent."}`
	return []Tool{
		{Name: "list_agents", Description: "Lists the person's agents with what each is for (title and description), which tool it runs in, its state now, and when it was last active; and the groups: group chats and saved groups with their members. Call it to learn who does what, or to find an agent the question names.",
			Schema: json.RawMessage(`{"type": "object", "properties": {}, "additionalProperties": false}`)},
		{Name: "search", Description: "Finds messages and run reports that contain words, best match first. Use it for anything the question is about (a project, a launch, a person, a file). Try other words or a wider window when it finds nothing.",
			Schema: json.RawMessage(`{"type": "object", "properties": {
		"words": {"type": "string", "description": "The words to find, such as \"launch semper\". Every word must be there; when none matches every word, messages with any of them are returned."},
		` + agent + `,
		` + window + `
	}, "required": ["words"], "additionalProperties": false}`)},
		{Name: "list_runs", Description: "Lists runs (one turn of work by an agent, from a message or a schedule to its last reply), newest first, with each one's state, when it started and ended, and its summary. Use it for what agents did or are doing in a window.",
			Schema: json.RawMessage(`{"type": "object", "properties": {
		` + agent + `,
		` + window + `,
		"state": {"type": "string", "enum": ["any", "open", "waiting", "succeeded", "failed"], "description": "open: still going; waiting: waits for the person. Default: any."},
		"limit": {"type": "integer", "minimum": 1, "maximum": 60, "description": "Default 30."}
	}, "additionalProperties": false}`)},
		{Name: "get_run", Description: "Reads one run: its report, its messages in order (long ones cut), and what it made or linked. Use it when a summary is not enough.",
			Schema: json.RawMessage(`{"type": "object", "properties": {
		"run": {"type": "string", "description": "The run's ref, such as run3."}
	}, "required": ["run"], "additionalProperties": false}`)},
		{Name: "list_open_asks", Description: "Lists what waits for the person now: approvals, questions from agents, failed runs and missed deadlines, oldest first.",
			Schema: json.RawMessage(`{"type": "object", "properties": {` + agent + `}, "additionalProperties": false}`)},
		{Name: "list_deadlines", Description: "Lists deadlines (work an agent must do on a schedule, such as a daily digest) with when each is due next, and whether each came due in the window on time, late, missed or marked done.",
			Schema: json.RawMessage(`{"type": "object", "properties": {` + agent + `, ` + window + `}, "additionalProperties": false}`)},
		{Name: "list_outputs", Description: "Lists what agents made or linked (pull requests, posts, pages, documents, emails), newest first, each with its address and the run it came from.",
			Schema: json.RawMessage(`{"type": "object", "properties": {
		"words": {"type": "string", "description": "Words to find in names, addresses and the lines they were linked in, such as \"pull request\" or \"linkedin\". Leave out for everything."},
		` + agent + `,
		"limit": {"type": "integer", "minimum": 1, "maximum": 40, "description": "Default 20."}
	}, "additionalProperties": false}`)},
		{Name: "current_time", Description: "The time now and the person's time zone, and when they last looked at Semper.",
			Schema: json.RawMessage(`{"type": "object", "properties": {}, "additionalProperties": false}`)},
	}
}

// progress says what a call does, in words, for the line under the box.
func (tb *toolbox) progress(c Call) string {
	var in struct {
		Words string `json:"words"`
		Agent string `json:"agent"`
	}
	_ = json.Unmarshal(c.Input, &in)
	by := ""
	if in.Agent != "" {
		if b, ok := tb.findAgent(in.Agent); ok {
			by = " by " + b.Name
		}
	}
	switch c.Name {
	case "list_agents":
		return "Reading the agents"
	case "search":
		return fmt.Sprintf("Searching messages and reports%s for %q", by, cut(in.Words, 60))
	case "list_runs":
		return "Reading runs" + by
	case "get_run":
		return "Reading a run"
	case "list_open_asks":
		return "Reading what waits for you"
	case "list_deadlines":
		return "Reading deadlines"
	case "list_outputs":
		return "Reading what agents made"
	case "current_time":
		return "Checking the time"
	}
	return "Reading"
}

// call runs one tool. A refusal (an unknown tool, bad input, an agent Semper
// does not know) is an error result the model can read and correct.
func (tb *toolbox) call(ctx context.Context, c Call) Result {
	res := Result{CallID: c.ID}
	if c.Bad {
		raw, _ := json.Marshal(map[string]string{"INVALID_JSON": string(c.Input)})
		res.Content, res.IsError = string(raw), true
		return res
	}
	if err := tb.loadBots(ctx); err != nil {
		res.Content, res.IsError = errJSON("Semper could not read its data: "+err.Error()), true
		return res
	}
	var out any
	var err error
	switch c.Name {
	case "list_agents":
		out, err = tb.listAgents(ctx)
	case "search":
		out, err = tb.search(ctx, c.Input)
	case "list_runs":
		out, err = tb.listRuns(ctx, c.Input)
	case "get_run":
		out, err = tb.getRun(ctx, c.Input)
	case "list_open_asks":
		out, err = tb.listAsks(ctx, c.Input)
	case "list_deadlines":
		out, err = tb.listDeadlines(ctx, c.Input)
	case "list_outputs":
		out, err = tb.listOutputs(ctx, c.Input)
	case "current_time":
		out = tb.currentTime()
	default:
		err = refusal("there is no tool named %q: Semper's tools only read", c.Name)
	}
	if err != nil {
		res.Content, res.IsError = errJSON(err.Error()), true
		return res
	}
	res.Content = fit(out)
	return res
}

type refused struct{ msg string }

func (r refused) Error() string { return r.msg }

func refusal(format string, args ...any) error { return refused{fmt.Sprintf(format, args...)} }

func errJSON(msg string) string {
	b, _ := json.Marshal(map[string]string{"error": msg})
	return string(b)
}

// fit encodes out, dropping items from the end of its longest list until it
// is under maxResultBytes, and says how many it left out.
func fit(out any) string {
	b, _ := json.Marshal(out)
	for len(b) > maxResultBytes {
		m, ok := out.(map[string]any)
		if !ok {
			break
		}
		longest, n := "", 0
		for k, v := range m {
			if l, ok := v.([]map[string]any); ok && len(l) > n {
				longest, n = k, len(l)
			}
		}
		if n == 0 {
			break
		}
		list := m[longest].([]map[string]any)
		cutTo := max(n*3/4, n-1)
		m[longest] = list[:cutTo]
		left, _ := m["left_out"].(int)
		m["left_out"] = left + n - cutTo
		b, _ = json.Marshal(m)
	}
	return string(b)
}

func cut(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n])) + "…"
}

// firstLine is a message's first line that says something, cut short.
func firstLine(s string, n int) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "#>*-` "))
		if line != "" {
			return cut(line, n)
		}
	}
	return ""
}

func toolName(p provider.ID) string {
	switch p {
	case "grokbot", "grokbot-official":
		return "Grok Bot"
	case "hermes":
		return "Hermes Agent"
	case "claude":
		return "Claude Managed Agents"
	case "claude-routines":
		return "Claude Code routines"
	case "claude-desktop":
		return "Claude Desktop"
	case "semper":
		return "Semper (a bot made here)"
	case connector.LocalID:
		return "the person's own bot, on this computer"
	case connector.OtherID:
		return "the person's own MCP agent"
	}
	if pl, ok := connector.ByID(p); ok {
		return pl.Name
	}
	return string(p)
}

func stateWords(health string) string {
	switch health {
	case "working":
		return "working now"
	case "needs_you":
		return "waits for the person"
	case "missed":
		return "missed a deadline"
	case "degraded":
		return "Semper cannot read it now"
	}
	return "idle"
}

func runStateWords(state string) string {
	switch state {
	case engine.RunSending:
		return "a message is on its way"
	case engine.RunRunning:
		return "working now"
	case engine.RunWaitingHuman:
		return "waits for the person"
	case engine.RunSucceeded:
		return "done"
	case engine.RunFailed:
		return "failed"
	case engine.RunSettled:
		return "ended"
	}
	return state
}

// findAgent reads an agent from a ref, a key, or a name: exact first, then
// the only name that starts with or holds the words.
func (tb *toolbox) findAgent(s string) (engine.BotRow, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return engine.BotRow{}, false
	}
	if k, ok := tb.refs.lookup(refAgent, s); ok {
		b, ok := tb.byKey[k]
		return b, ok
	}
	if b, ok := tb.byKey[s]; ok {
		return b, true
	}
	low := strings.ToLower(strings.TrimPrefix(s, "@"))
	var starts, holds []engine.BotRow
	for _, b := range tb.bots {
		name := strings.ToLower(b.Name)
		switch {
		case name == low:
			return b, true
		case strings.HasPrefix(name, low):
			starts = append(starts, b)
		case strings.Contains(name, low):
			holds = append(holds, b)
		}
	}
	if len(starts) == 1 {
		return starts[0], true
	}
	if len(starts) == 0 && len(holds) == 1 {
		return holds[0], true
	}
	return engine.BotRow{}, false
}

func (tb *toolbox) agentArg(s string) (engine.BotRow, bool, error) {
	if strings.TrimSpace(s) == "" {
		return engine.BotRow{}, false, nil
	}
	b, ok := tb.findAgent(s)
	if !ok {
		return b, false, refusal("Semper knows no agent called %q: call list_agents for the names", s)
	}
	return b, true, nil
}

// window reads since and until: ISO 8601 times or dates (in the person's
// zone without an offset), or spans back from now such as 12h, 3d, 2w.
func (tb *toolbox) window(since, until string) (time.Time, time.Time, error) {
	from, to := tb.now.Add(-defaultWindow), tb.now
	var err error
	if strings.TrimSpace(since) != "" {
		if from, err = tb.instant(since); err != nil {
			return from, to, err
		}
	}
	if strings.TrimSpace(until) != "" {
		if to, err = tb.instant(until); err != nil {
			return from, to, err
		}
	}
	if to.Before(from) {
		return from, to, refusal("the window ends before it starts")
	}
	if to.Sub(from) > maxWindow {
		from = to.Add(-maxWindow)
	}
	return from, to, nil
}

func (tb *toolbox) instant(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	if n := len(s); n >= 2 {
		if v, err := strconv.Atoi(s[:n-1]); err == nil && v >= 0 {
			unit := map[byte]time.Duration{'m': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour, 'w': 7 * 24 * time.Hour}[s[n-1]]
			if unit > 0 {
				return tb.now.Add(-time.Duration(v) * unit), nil
			}
		}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	midnight := time.Date(tb.now.In(tb.loc).Year(), tb.now.In(tb.loc).Month(), tb.now.In(tb.loc).Day(), 0, 0, 0, 0, tb.loc)
	switch strings.ToLower(s) {
	case "now":
		return tb.now, nil
	case "today":
		return midnight, nil
	case "yesterday":
		return midnight.AddDate(0, 0, -1), nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02", dayTime, "Monday 2 January 2006", "2 January 2006, 15:04", "2 January 2006"} {
		if t, err := time.ParseInLocation(layout, s, tb.loc); err == nil {
			return t, nil
		}
	}
	return time.Time{}, refusal("Semper cannot read the time %q: use ISO 8601, such as 2026-11-16T09:00, or a span such as 12h or 3d", s)
}

func (tb *toolbox) currentTime() map[string]any {
	now := tb.now.In(tb.loc)
	out := map[string]any{"now": now.Format(time.RFC3339), "weekday": now.Weekday().String(), "time_zone": tb.loc.String()}
	if !tb.lastVisit.IsZero() {
		out["person_last_looked"] = tb.when(tb.lastVisit)
	}
	return out
}

func (tb *toolbox) listAgents(ctx context.Context) (any, error) {
	var groups []engine.GroupRow
	var asks map[string]int
	err := tb.read(ctx, func(q engine.Queryer) error {
		var err error
		if groups, err = engine.AllGroups(ctx, q); err != nil {
			return err
		}
		asks, err = engine.OpenInterruptCounts(ctx, q)
		return err
	})
	if err != nil {
		return nil, err
	}
	var agents, chats []map[string]any
	for _, b := range tb.bots {
		item := map[string]any{"ref": tb.agentRef(b), "name": b.Name, "tool": toolName(b.Provider)}
		if b.IsGroup {
			var members []string
			for _, id := range b.MemberIDs {
				members = append(members, tb.name(b.Provider, id))
			}
			item["members"] = members
			chats = append(chats, item)
			continue
		}
		if b.Title != "" {
			item["title"] = cut(b.Title, maxSummary)
		}
		if b.Description != "" {
			item["description"] = cut(b.Description, 600)
		}
		item["state"] = stateWords(b.Health)
		if b.Gone {
			item["state"] = "gone from " + toolName(b.Provider)
		}
		if b.Hidden {
			item["hidden"] = true
		}
		if b.LastActivityAt != nil {
			item["last_active"] = tb.when(*b.LastActivityAt)
		}
		if n := asks[engine.BotKeyOf(b.Provider, b.BotID)]; n > 0 {
			item["open_asks"] = n
		}
		var routines []string
		for _, r := range b.Routines {
			routines = append(routines, r.Name)
		}
		if len(routines) > 0 {
			item["routines"] = routines
		}
		agents = append(agents, item)
	}
	var saved []map[string]any
	for _, g := range groups {
		if g.Archived {
			continue
		}
		var members []string
		for _, k := range g.Members {
			if b, ok := tb.byKey[k]; ok {
				members = append(members, b.Name)
			}
		}
		item := map[string]any{"name": g.Name, "members": members}
		if g.Note != "" {
			item["note"] = cut(g.Note, maxSummary)
		}
		saved = append(saved, item)
	}
	return map[string]any{"agents": orEmpty(agents), "group_chats": orEmpty(chats), "saved_groups": orEmpty(saved)}, nil
}

func orEmpty(l []map[string]any) []map[string]any {
	if l == nil {
		return []map[string]any{}
	}
	return l
}

func (tb *toolbox) runItem(r engine.RunRow) map[string]any {
	ref := tb.refs.add(refRun, r.ID, ask.RunRow(r, tb.health(r.Provider, r.BotID)))
	item := map[string]any{"ref": ref, "agent": tb.name(r.Provider, r.BotID), "state": runStateWords(r.State), "started": tb.when(r.OpenedAt)}
	if r.ClosedAt != nil {
		item["ended"] = tb.when(*r.ClosedAt)
	} else {
		item["last_active"] = tb.when(r.LastActivityAt)
	}
	if r.Summary != "" {
		item["summary"] = cut(r.Summary, maxSummary)
	}
	item["report"] = r.Source == "receipt"
	if r.Trigger != "" && r.Trigger != "unknown" {
		item["started_by"] = map[string]string{"user": "a message", "schedule": "a schedule", "event": "an event", "bot": "another agent", "orus": "a message from Semper"}[r.Trigger]
	}
	item["messages"] = r.MessageCount
	return item
}

// snippet is the part of text around the first of the words, at most
// maxSnippet characters.
func snippet(text string, words []string) string {
	flat := strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(flat) <= maxSnippet {
		return flat
	}
	low := strings.ToLower(flat)
	at := -1
	for _, w := range words {
		if i := strings.Index(low, w); i >= 0 && (at < 0 || i < at) {
			at = i
		}
	}
	if at < 0 {
		return cut(flat, maxSnippet)
	}
	start := max(0, at-maxSnippet/3)
	for start > 0 && !utf8.RuneStart(flat[start]) {
		start--
	}
	s := cut(flat[start:], maxSnippet)
	if start > 0 {
		s = "…" + s
	}
	return s
}

func (tb *toolbox) search(ctx context.Context, raw json.RawMessage) (any, error) {
	var in struct {
		Words string `json:"words"`
		Agent string `json:"agent"`
		Since string `json:"since"`
		Until string `json:"until"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, refusal("the input is not what search takes: %v", err)
	}
	words := engine.SearchWords(in.Words)
	if len(words) == 0 {
		return nil, refusal("give search at least one word")
	}
	if len(words) > 12 {
		words = words[:12]
	}
	b, one, err := tb.agentArg(in.Agent)
	if err != nil {
		return nil, err
	}
	from, to, err := tb.window(in.Since, in.Until)
	if err != nil {
		return nil, err
	}
	s := engine.MessageSearch{Words: words, Since: from, Until: to, Limit: maxSearchHits}
	if one {
		s.Provider, s.BotID = b.Provider, b.BotID
	}
	var msgs []engine.MessageRow
	var runs []engine.RunRow
	matched := "every word"
	err = tb.read(ctx, func(q engine.Queryer) error {
		var err error
		if msgs, err = engine.SearchMessages(ctx, q, s); err != nil {
			return err
		}
		if len(msgs) == 0 && len(words) > 1 {
			s.Any, matched = true, "any word"
			if msgs, err = engine.SearchMessages(ctx, q, s); err != nil {
				return err
			}
		}
		all, err := engine.RunsBetween(ctx, q, s.Provider, s.BotID, from, to, 5000)
		if err != nil {
			return err
		}
		for _, r := range all {
			hay := strings.ToLower(r.Summary + " " + reportText(r))
			if matchWords(hay, words, s.Any) {
				runs = append(runs, r)
				if len(runs) == maxRunHits {
					break
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var results []map[string]any
	for _, r := range runs {
		item := tb.runItem(r)
		item["kind"] = "run report"
		if rt := reportText(r); rt != "" {
			item["report_text"] = snippet(rt, words)
		}
		results = append(results, item)
	}
	for _, m := range msgs {
		results = append(results, tb.messageItem(ctx, m, snippet(m.Text, words)))
	}
	out := map[string]any{"matched": matched, "window": map[string]string{"since": tb.when(from), "until": tb.when(to)}, "results": orEmpty(results)}
	if len(results) == 0 {
		out["note"] = "Nothing matched. Try other words, fewer words, or a wider window."
	}
	return out, nil
}

// stem cuts a common ending off a word, so a run's summary matches as the
// message index (porter) does: "launching" finds "launch".
func stem(w string) string {
	for _, end := range []string{"ing", "ies", "es", "ed", "s"} {
		if len(w) > len(end)+3 && strings.HasSuffix(w, end) {
			return strings.TrimSuffix(w, end)
		}
	}
	return w
}

func matchWords(hay string, words []string, any bool) bool {
	for _, w := range words {
		has := strings.Contains(hay, stem(w))
		if any && has {
			return true
		}
		if !any && !has {
			return false
		}
	}
	return !any
}

func reportText(r engine.RunRow) string {
	if len(r.Receipt) == 0 {
		return ""
	}
	var rc receipt.Receipt
	if json.Unmarshal(r.Receipt, &rc) != nil {
		return ""
	}
	text := rc.Summary
	if rc.Needs != nil && *rc.Needs != "" {
		text += " Needs: " + *rc.Needs
	}
	return text
}

func roleWords(role string) string {
	switch role {
	case "user":
		return "the person"
	case "bot":
		return "the agent"
	case "approval":
		return "an ask"
	}
	return role
}

func (tb *toolbox) messageItem(ctx context.Context, m engine.MessageRow, text string) map[string]any {
	k := botKey(m.Provider, m.BotID)
	row := ask.Row{BotKey: k, Text: firstLine(m.Text, 140), RunID: m.RunID, At: m.At, Health: tb.health(m.Provider, m.BotID)}
	if row.Text == "" {
		row.Text = "A message without words."
	}
	ref := tb.refs.add(refMsg, k+"\x00"+m.EntryID, row)
	item := map[string]any{"ref": ref, "kind": "message", "agent": tb.name(m.Provider, m.BotID), "from": roleWords(m.Role), "at": tb.when(m.At), "text": text}
	if m.Author != "" {
		item["from"] = m.Author
	}
	if card := (fact.Ask{}); len(m.Approval) > 0 && json.Unmarshal(m.Approval, &card) == nil {
		// Without this a question answered days ago reads as one that waits
		// (DECISIONS 365).
		item["asked"], item["the_person_answered"] = askState(card)
		if item["the_person_answered"] == "" {
			delete(item, "the_person_answered")
		}
	}
	if m.RunID != "" {
		var run engine.RunRow
		if err := tb.read(ctx, func(q engine.Queryer) error {
			r, ok, err := engine.RunByID(ctx, q, m.RunID)
			if ok {
				run = r
			}
			return err
		}); err == nil && run.ID != "" {
			item["run"] = tb.refs.add(refRun, run.ID, ask.RunRow(run, tb.health(run.Provider, run.BotID)))
		}
	}
	return item
}

func (tb *toolbox) listRuns(ctx context.Context, raw json.RawMessage) (any, error) {
	var in struct {
		Agent string `json:"agent"`
		Since string `json:"since"`
		Until string `json:"until"`
		State string `json:"state"`
		Limit int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, refusal("the input is not what list_runs takes: %v", err)
	}
	b, one, err := tb.agentArg(in.Agent)
	if err != nil {
		return nil, err
	}
	from, to, err := tb.window(in.Since, in.Until)
	if err != nil {
		return nil, err
	}
	limit := in.Limit
	if limit <= 0 {
		limit = defaultRuns
	}
	limit = min(limit, maxRuns)
	var p provider.ID
	var botID string
	if one {
		p, botID = b.Provider, b.BotID
	}
	var runs []engine.RunRow
	err = tb.read(ctx, func(q engine.Queryer) error {
		var err error
		runs, err = engine.RunsBetween(ctx, q, p, botID, from, to, 5000)
		return err
	})
	if err != nil {
		return nil, err
	}
	keep := func(r engine.RunRow) bool {
		switch in.State {
		case "open":
			return r.Open()
		case "waiting":
			return r.State == engine.RunWaitingHuman
		case "succeeded":
			return r.State == engine.RunSucceeded || r.State == engine.RunSettled
		case "failed":
			return r.State == engine.RunFailed
		}
		return true
	}
	var items []map[string]any
	total := 0
	for _, r := range runs {
		if !keep(r) {
			continue
		}
		total++
		if len(items) < limit {
			items = append(items, tb.runItem(r))
		}
	}
	return map[string]any{"window": map[string]string{"since": tb.when(from), "until": tb.when(to)}, "total": total, "runs": orEmpty(items)}, nil
}

// askState is whether an ask in a chat still waits, and what the person said.
func askState(a fact.Ask) (state, answer string) {
	switch {
	case a.Open:
		return "waits for the person", ""
	case a.Status == "":
		state = "answered"
	default:
		state = strings.ReplaceAll(a.Status, "_", " ")
	}
	answer = a.Answer
	if answer == "" {
		var picks []string
		for _, st := range a.Steps {
			picks = append(picks, st.Answer...)
		}
		answer = strings.Join(picks, ", ")
	}
	return state, cut(answer, 300)
}

func (tb *toolbox) getRun(ctx context.Context, raw json.RawMessage) (any, error) {
	var in struct {
		Run string `json:"run"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, refusal("the input is not what get_run takes: %v", err)
	}
	id, ok := tb.refs.lookup(refRun, in.Run)
	if !ok {
		return nil, refusal("no run %q came up in this question: use a ref from search or list_runs", in.Run)
	}
	var run engine.RunRow
	var msgs []engine.MessageRow
	var arts []engine.ArtifactRow
	err := tb.read(ctx, func(q engine.Queryer) error {
		r, found, err := engine.RunByID(ctx, q, id)
		if err != nil {
			return err
		}
		if !found {
			return refusal("that run is no longer in Semper")
		}
		run = r
		if msgs, err = engine.MessagesForRun(ctx, q, id); err != nil {
			return err
		}
		arts, err = engine.ArtifactsOfRun(ctx, q, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := tb.runItem(run)
	if len(run.Receipt) > 0 {
		var rc receipt.Receipt
		if json.Unmarshal(run.Receipt, &rc) == nil {
			rep := map[string]any{"status": string(rc.Status), "summary": cut(rc.Summary, 1000)}
			if rc.Needs != nil && *rc.Needs != "" {
				rep["needs"] = cut(*rc.Needs, 500)
			}
			out["report"] = rep
		}
	}
	shown := msgs
	left := 0
	if len(msgs) > runMessages {
		// The start says what was asked; the end says how it went.
		shown = append(append([]engine.MessageRow(nil), msgs[:10]...), msgs[len(msgs)-(runMessages-10):]...)
		left = len(msgs) - runMessages
	}
	var items []map[string]any
	for i, m := range shown {
		items = append(items, tb.messageItem(ctx, m, cut(m.Text, maxMessageText)))
		if left > 0 && i == 9 {
			items = append(items, map[string]any{"left_out": fmt.Sprintf("%d messages in the middle", left)})
		}
	}
	for _, it := range items {
		delete(it, "run")
		delete(it, "agent")
	}
	out["messages"] = orEmpty(items)
	var made []map[string]any
	for _, a := range arts {
		made = append(made, tb.outputItem(run.Provider, run.BotID, a))
	}
	if len(made) > 0 {
		out["outputs"] = made
	}
	return out, nil
}

func (tb *toolbox) outputItem(p provider.ID, botID string, a engine.ArtifactRow) map[string]any {
	k := botKey(p, botID)
	name := outputs.Name(a)
	ref := tb.refs.add(refOutput, k+"\x00"+a.URL, ask.Row{BotKey: k, Text: name, RunID: a.RunID, URL: a.URL, At: a.At, Health: tb.health(p, botID)})
	item := map[string]any{"ref": ref, "name": name, "url": a.URL, "at": tb.when(a.At)}
	if tool := outputs.Tool(a.URL); tool != "" {
		item["tool"] = tool
	}
	if a.Source == engine.ArtifactFromReceipt {
		item["made"] = true
	}
	return item
}

func (tb *toolbox) listAsks(ctx context.Context, raw json.RawMessage) (any, error) {
	var in struct {
		Agent string `json:"agent"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, refusal("the input is not what list_open_asks takes: %v", err)
	}
	b, one, err := tb.agentArg(in.Agent)
	if err != nil {
		return nil, err
	}
	var ins []engine.InterruptRow
	duties := map[string]string{}
	err = tb.read(ctx, func(q engine.Queryer) error {
		var err error
		if ins, err = engine.ActiveInterruptsAll(ctx, q); err != nil {
			return err
		}
		ds, err := engine.AllDuties(ctx, q)
		for _, d := range ds {
			duties[d.ID] = d.Name
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	sort.SliceStable(ins, func(i, j int) bool { return ins[i].CreatedAt.Before(ins[j].CreatedAt) })
	var items []map[string]any
	for _, in := range ins {
		if one && (in.Provider != b.Provider || in.BotID != b.BotID) {
			continue
		}
		k := ""
		if in.BotID != "" {
			k = botKey(in.Provider, in.BotID)
		}
		text := ask.AskText(in, duties[in.DutyID], tb.loc)
		ref := tb.refs.add(refAsk, in.ID, ask.Row{BotKey: k, Text: text, RunID: in.RunID, InterruptID: in.ID, At: in.CreatedAt,
			Health: tb.health(in.Provider, in.BotID)})
		item := map[string]any{"ref": ref, "kind": map[string]string{engine.KindApproval: "approval", engine.KindQuestion: "question",
			engine.KindFailedRun: "failed run", engine.KindMissedDuty: "missed deadline", engine.KindProviderDown: "Semper cannot read a tool"}[in.Kind],
			"text": cut(text, 500), "waiting_since": tb.when(in.CreatedAt)}
		if in.BotID != "" {
			item["agent"] = tb.name(in.Provider, in.BotID)
		}
		if in.State == engine.IntSnoozed {
			item["snoozed"] = true
		}
		switch {
		case engine.DeadlineHard(in): // the provider gives up then
			item["answer_by"] = tb.when(*in.DeadlineAt)
		case in.DeadlineAt != nil: // not the provider's own: it may still be open after it (DECISIONS 273)
			item["may_expire_at"] = tb.when(*in.DeadlineAt)
		}
		if in.RunID != "" {
			item["run_id"] = in.RunID
		}
		items = append(items, item)
	}
	for _, it := range items {
		if id, ok := it["run_id"].(string); ok {
			delete(it, "run_id")
			var run engine.RunRow
			_ = tb.read(ctx, func(q engine.Queryer) error {
				r, ok, err := engine.RunByID(ctx, q, id)
				if ok {
					run = r
				}
				return err
			})
			if run.ID != "" {
				it["run"] = tb.refs.add(refRun, run.ID, ask.RunRow(run, tb.health(run.Provider, run.BotID)))
			}
		}
	}
	return map[string]any{"open": orEmpty(items)}, nil
}

func (tb *toolbox) listDeadlines(ctx context.Context, raw json.RawMessage) (any, error) {
	var in struct {
		Agent string `json:"agent"`
		Since string `json:"since"`
		Until string `json:"until"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, refusal("the input is not what list_deadlines takes: %v", err)
	}
	b, one, err := tb.agentArg(in.Agent)
	if err != nil {
		return nil, err
	}
	from, to, err := tb.window(in.Since, in.Until)
	if err != nil {
		return nil, err
	}
	var ds []engine.DutyRow
	var windows map[string][]engine.DutyWindowRow
	err = tb.read(ctx, func(q engine.Queryer) error {
		var err error
		if ds, err = engine.AllDuties(ctx, q); err != nil {
			return err
		}
		windows, err = engine.WindowsDueSince(ctx, q, from)
		return err
	})
	if err != nil {
		return nil, err
	}
	var items []map[string]any
	for _, d := range ds {
		if one && (d.Provider != b.Provider || d.BotID != b.BotID) {
			continue
		}
		k := botKey(d.Provider, d.BotID)
		item := map[string]any{"name": d.Name, "agent": tb.name(d.Provider, d.BotID), "time_zone": d.TimeZone}
		if s, err := duty.Parse(d.Schedule); err == nil {
			item["schedule"] = s.Describe()
			if loc, err := duty.LoadZone(d.TimeZone); err == nil && !d.Paused {
				if next := s.Next(tb.now, loc); !next.IsZero() {
					item["next_due"] = tb.when(next)
				}
			}
		}
		if d.Paused {
			item["paused"] = true
		}
		var came []map[string]any
		for _, w := range windows[d.ID] {
			if w.DueAt.After(to) {
				continue
			}
			state := map[string]string{engine.WindowMet: "on time", engine.WindowMissed: "missed", engine.WindowWaived: "marked as done"}[w.State]
			if state == "" {
				continue
			}
			if w.State == engine.WindowMissed && w.RunID != "" {
				state = "late"
			}
			text := fmt.Sprintf("%s: %s (due %s).", d.Name, state, w.DueAt.In(tb.loc).Format("15:04"))
			ref := tb.refs.add(refDue, d.ID+"\x00"+w.DueAt.String(), ask.Row{BotKey: k, Text: text, RunID: w.RunID, At: w.DueAt, Health: tb.health(d.Provider, d.BotID)})
			c := map[string]any{"ref": ref, "due": tb.when(w.DueAt), "state": state}
			if w.DecidedAt != nil {
				c["decided"] = tb.when(*w.DecidedAt)
			}
			came = append(came, c)
		}
		item["came_due"] = orEmpty(came)
		items = append(items, item)
	}
	return map[string]any{"window": map[string]string{"since": tb.when(from), "until": tb.when(to)}, "deadlines": orEmpty(items)}, nil
}

func (tb *toolbox) listOutputs(ctx context.Context, raw json.RawMessage) (any, error) {
	var in struct {
		Words string `json:"words"`
		Agent string `json:"agent"`
		Limit int    `json:"limit"`
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, refusal("the input is not what list_outputs takes: %v", err)
	}
	b, one, err := tb.agentArg(in.Agent)
	if err != nil {
		return nil, err
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	limit = min(limit, 40)
	var p provider.ID
	var botID string
	if one {
		p, botID = b.Provider, b.BotID
	}
	var arts []engine.AgentArtifact
	err = tb.read(ctx, func(q engine.Queryer) error {
		var err error
		arts, err = engine.ArtifactsNewest(ctx, q, p, botID, 20000)
		return err
	})
	if err != nil {
		return nil, err
	}
	rows := make([]outputs.Row, len(arts))
	for i, a := range arts {
		rows[i] = outputs.Row{BotKey: botKey(a.Provider, a.BotID), Artifact: a.ArtifactRow}
	}
	res := outputs.Search(outputs.Collect(rows), outputs.ParseQuery(in.Words), "")
	var items []map[string]any
	for i, o := range res.Outputs {
		if i == limit {
			break
		}
		bp, bid, _ := strings.Cut(o.BotKey, ":")
		ref := tb.refs.add(refOutput, o.BotKey+"\x00"+o.URL, ask.Row{BotKey: o.BotKey, Text: o.Title, RunID: o.RunID, URL: o.URL, At: o.At,
			Health: tb.health(provider.ID(bp), bid)})
		item := map[string]any{"ref": ref, "agent": tb.name(provider.ID(bp), bid), "name": o.Title, "url": o.URL, "at": tb.when(o.At), "made": o.Made}
		if o.Tool != "" {
			item["tool"] = o.Tool
		}
		if o.Context != "" {
			item["line"] = cut(o.Context, 200)
		}
		if o.Runs > 1 {
			item["runs"] = o.Runs
		}
		items = append(items, item)
	}
	return map[string]any{"total": res.Total, "outputs": orEmpty(items)}, nil
}
