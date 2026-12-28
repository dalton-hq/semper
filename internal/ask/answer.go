package ask

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/dalton-hq/semper/internal/duty"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/outputs"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/receipt"
)

// View is what Answer reads: the projections as they are now, for the last
// 31 days (Load builds it from the store).
type View struct {
	Now        time.Time
	Loc        *time.Location
	Bots       []engine.BotRow
	Runs       []engine.RunRow // open runs, and runs closed in the window Load read
	Interrupts []engine.InterruptRow
	Duties     []engine.DutyRow
	Windows    map[string][]engine.DutyWindowRow // decided windows by duty id
	Artifacts  map[string][]engine.ArtifactRow   // by run id
	Groups     []engine.GroupRow
	Providers  []Provider
	// Away are the names of the platforms Semper does not read now (LeaveOut).
	Away []string
	// HistoryFrom is when Semper's history starts: its first input.
	HistoryFrom time.Time
}

// Provider is one provider Semper reads, for the coverage line.
type Provider struct {
	ID       provider.ID
	Name     string
	Health   string     // ok | degraded | auth_expired | disconnected; empty while unknown
	Since    *time.Time // when the health last changed
	LastRead time.Time  // the poller's last read; zero when unknown
	Knows    Knows
}

// Knows is how Semper knows what a platform's agents do.
type Knows int

const (
	KnowsRead    Knows = iota // Semper reads the platform
	KnowsReports              // its agents tell Semper, as much as they choose to
	KnowsAll                  // they run in Semper
)

// LocalAnswer is what Semper says: a title that names what it answered, rows
// taken from what it holds, and a coverage line that says what it does not.
type LocalAnswer struct {
	Kind       Kind      `json:"kind"`
	Title      string    `json:"title"`
	Rows       []Row     `json:"rows"`
	Empty      string    `json:"empty,omitempty"` // what to say when there are no rows
	Coverage   string    `json:"coverage"`
	Understood bool      `json:"understood"`
	Start      time.Time `json:"start,omitempty"`
	End        time.Time `json:"end,omitempty"`
}

// Row is one line of an answer. Text is always taken from a summary, a
// report, an ask or a deadline's name: never invented.
type Row struct {
	BotKey      string    `json:"bot_key"`
	Text        string    `json:"text"`
	RunID       string    `json:"run_id,omitempty"`
	RunState    string    `json:"run_state,omitempty"`
	Health      string    `json:"health,omitempty"`
	Inferred    bool      `json:"inferred,omitempty"`
	InterruptID string    `json:"interrupt_id,omitempty"`
	URL         string    `json:"url,omitempty"`
	At          time.Time `json:"at"`
	// Count is how many rows like this one it stands for: an agent's runs
	// with the same summary, or the same link made again. 0 or 1 is one.
	Count int `json:"count,omitempty"`
}

// The words of DESIGN 9.
const (
	notUnderstood = "Semper answers questions about what agents did and what needs you. It cannot answer this from what it has seen."
	longRun       = 2 * time.Hour
	maxRows       = 50
)

func key(p provider.ID, id string) string { return string(p) + ":" + id }

// Answer answers a query from the view. It reads no clock and sends nothing.
func Answer(q Query, v View) LocalAnswer {
	if v.Loc == nil {
		v.Loc = time.UTC
	}
	a := &answerer{q: q, v: v, bots: map[string]engine.BotRow{}}
	for _, b := range v.Bots {
		a.bots[key(b.Provider, b.BotID)] = b
	}
	a.scope()
	out := LocalAnswer{Kind: q.Kind, Understood: q.Kind != Unknown, Start: q.Start, End: q.End}
	switch q.Kind {
	case NeedsYou:
		out.Title, out.Empty, out.Rows = "Needs you now", "Nothing needs you.", a.needsYou()
	case Since, Agent, Group:
		out.Title, out.Empty, out.Rows = a.title(), a.seen("No runs ended in this window.", "No runs ended that Semper has seen."), a.since()
	case Stuck:
		out.Title, out.Empty, out.Rows = "Stuck now", "Nobody is stuck.", a.stuck()
	case Working:
		out.Title, out.Empty, out.Rows = "Working now", "No agent is working right now.", a.working()
	case Deadlines:
		out.Title, out.Empty, out.Rows = a.title(), "No deadline came due in this window.", a.deadlines()
	case Made:
		out.Title, out.Empty, out.Rows = a.title(), a.seen("Nothing with a link in this window.", "No links that Semper has seen."), a.made()
	case Find:
		out.Title, out.Empty, out.Rows = a.title(), "No run mentions that.", a.find(q.Words)
	default:
		out.Title = notUnderstood
		if len(q.Words) > 0 {
			a.q.Start, a.q.End = v.Now.Add(-defaultDays*24*time.Hour), v.Now
			out.Rows = a.find(q.Words)
		}
	}
	if len(out.Rows) > maxRows {
		out.Rows = out.Rows[:maxRows]
	}
	if out.Rows == nil {
		out.Rows = []Row{}
	}
	out.Coverage = a.coverage(out.Rows)
	return out
}

type answerer struct {
	q    Query
	v    View
	bots map[string]engine.BotRow
	in   map[string]bool // the agents in scope, by key; nil is every agent
}

// scope keeps the agents the question names, or a group's members.
func (a *answerer) scope() {
	switch {
	case a.q.Group != "":
		a.in = map[string]bool{}
		for _, g := range a.v.Groups {
			if g.ID == a.q.Group {
				for _, k := range g.Members {
					a.in[k] = true
				}
			}
		}
	case len(a.q.Agents) > 0:
		a.in = map[string]bool{}
		for _, k := range a.q.Agents {
			a.in[k] = true
		}
	}
}

func (a *answerer) inScope(p provider.ID, id string) bool {
	return a.in == nil || a.in[key(p, id)]
}

func (a *answerer) name(k string) string {
	if b, ok := a.bots[k]; ok && b.Name != "" {
		return b.Name
	}
	return k[strings.Index(k, ":")+1:]
}

func (a *answerer) groupName() string {
	for _, g := range a.v.Groups {
		if g.ID == a.q.Group {
			return g.Name
		}
	}
	return "The group"
}

// title names what was answered and the window: "blog, today".
func (a *answerer) title() string {
	window := a.q.Window
	lower := strings.ToLower(window[:1]) + window[1:]
	switch a.q.Kind {
	case Agent:
		names := make([]string, len(a.q.Agents))
		for i, k := range a.q.Agents {
			names[i] = a.name(k)
		}
		return strings.Join(names, " and ") + ", " + lower
	case Group:
		return a.groupName() + ", " + lower
	case Deadlines:
		return "Deadlines, " + lower
	case Made:
		return "Made, " + lower
	case Find:
		return "Runs that mention " + strings.Join(a.q.Words, " ") + ", " + lower
	}
	return window
}

// RunText is a run's line as an answer shows it: its summary, or what
// Semper can say without one.
func RunText(r engine.RunRow) string {
	text := r.Summary
	switch {
	case r.State == engine.RunWaitingHuman && text != "":
		text = "Waits for you: " + text
	case r.State == engine.RunWaitingHuman:
		text = "Waits for you."
	case text == "" && r.Open():
		text = "Working, nothing said yet."
	case text == "":
		text = "Ended without a report."
	}
	return text
}

// RunRow is a run as an answer's row, with its agent's health.
func RunRow(r engine.RunRow, health string) Row {
	at := r.LastActivityAt
	if r.ClosedAt != nil {
		at = *r.ClosedAt
	}
	return Row{BotKey: key(r.Provider, r.BotID), Text: RunText(r), RunID: r.ID, RunState: r.State, Inferred: r.Source != "receipt", At: at,
		Health: health}
}

func (a *answerer) runRow(r engine.RunRow) Row {
	return RunRow(r, a.bots[key(r.Provider, r.BotID)].Health)
}

func (a *answerer) inWindow(t time.Time) bool {
	return !t.Before(a.q.Start) && !t.After(a.q.End)
}

// since lists the runs that ended in the window, grouped by agent: the agent
// with the newest run first, each agent's runs newest first. An agent or a
// group's answer starts with what it is doing now.
func (a *answerer) since() []Row {
	byAgent := map[string][]engine.RunRow{}
	for _, r := range a.v.Runs {
		if !a.inScope(r.Provider, r.BotID) {
			continue
		}
		if r.ClosedAt != nil && a.inWindow(*r.ClosedAt) || r.ClosedAt == nil && a.q.Kind != Since && a.inWindow(r.LastActivityAt) {
			k := key(r.Provider, r.BotID)
			byAgent[k] = append(byAgent[k], r)
		}
	}
	end := func(r engine.RunRow) time.Time {
		if r.ClosedAt != nil {
			return *r.ClosedAt
		}
		return r.LastActivityAt
	}
	agents := make([]string, 0, len(byAgent))
	for k, rs := range byAgent {
		sort.SliceStable(rs, func(i, j int) bool {
			if rs[i].Open() != rs[j].Open() {
				return rs[i].Open()
			}
			return end(rs[i]).After(end(rs[j])) || end(rs[i]).Equal(end(rs[j])) && rs[i].ID < rs[j].ID
		})
		agents = append(agents, k)
	}
	sort.Slice(agents, func(i, j int) bool {
		a, b := end(byAgent[agents[i]][0]), end(byAgent[agents[j]][0])
		return a.After(b) || a.Equal(b) && agents[i] < agents[j]
	})
	var out []Row
	for _, k := range agents {
		var rows []Row
		for _, r := range byAgent[k] {
			rows = append(rows, a.runRow(r))
		}
		out = append(out, fold(rows, func(r Row) string { return r.Text + "\x00" + r.RunState })...)
	}
	return out
}

// fold keeps the first of the rows that share a key, counting the rest:
// "Checked alerts, nothing new" ten times is one row of 10.
func fold(rows []Row, key func(Row) string) []Row {
	var out []Row
	at := map[string]int{}
	for _, r := range rows {
		k := key(r)
		if i, ok := at[k]; ok {
			if out[i].Count == 0 {
				out[i].Count = 1
			}
			out[i].Count++
			continue
		}
		at[k] = len(out)
		out = append(out, r)
	}
	return out
}

var kindOrder = map[string]int{engine.KindApproval: 0, engine.KindMissedDuty: 1, engine.KindQuestion: 2, engine.KindFailedRun: 3, engine.KindProviderDown: 4}

// needsYou lists what the Inbox lists, in its order (ARCHITECTURE 8.5).
func (a *answerer) needsYou() []Row {
	var ins []engine.InterruptRow
	for _, in := range a.v.Interrupts {
		if in.State == engine.IntSnoozed || !in.Active() || in.BotID != "" && !a.inScope(in.Provider, in.BotID) {
			continue
		}
		ins = append(ins, in)
	}
	sort.SliceStable(ins, func(i, j int) bool {
		x, y := ins[i], ins[j]
		switch {
		case (x.DeadlineAt == nil) != (y.DeadlineAt == nil):
			return x.DeadlineAt != nil
		case x.DeadlineAt != nil && !x.DeadlineAt.Equal(*y.DeadlineAt):
			return x.DeadlineAt.Before(*y.DeadlineAt)
		case kindOrder[x.Kind] != kindOrder[y.Kind]:
			return kindOrder[x.Kind] < kindOrder[y.Kind]
		}
		return x.CreatedAt.Before(y.CreatedAt)
	})
	out := make([]Row, 0, len(ins))
	for _, in := range ins {
		out = append(out, Row{BotKey: a.botKeyOf(in), Text: a.interruptText(in), RunID: in.RunID, InterruptID: in.ID, At: in.CreatedAt,
			Health: a.bots[a.botKeyOf(in)].Health})
	}
	return out
}

func (a *answerer) botKeyOf(in engine.InterruptRow) string {
	if in.BotID == "" {
		return ""
	}
	return key(in.Provider, in.BotID)
}

func (a *answerer) dutyName(id string) string {
	for _, d := range a.v.Duties {
		if d.ID == id {
			return d.Name
		}
	}
	return id
}

func (a *answerer) interruptText(in engine.InterruptRow) string {
	return AskText(in, a.dutyName(in.DutyID), a.v.Loc)
}

// AskText is an ask's line as an answer shows it: what it waits for, in
// Semper's words around the agent's. dutyName names a missed deadline.
func AskText(in engine.InterruptRow, dutyName string, loc *time.Location) string {
	switch in.Kind {
	case engine.KindMissedDuty:
		due := ""
		if in.DutyDueAt != nil {
			due = " at " + in.DutyDueAt.In(loc).Format("15:04")
		}
		return "Missed " + dutyName + due + "."
	case engine.KindFailedRun:
		return "Failed: " + sentence(in.Title, "it did not say why")
	case engine.KindQuestion:
		return "Asks: " + sentence(in.Title, "it is blocked and did not say why")
	case engine.KindProviderDown:
		return sentence(in.Title, "Semper cannot read it")
	}
	return "Waits for you: " + sentence(in.Title, "an ask")
}

func sentence(s, fallback string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		s = fallback
	}
	if !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, "?") && !strings.HasSuffix(s, "!") {
		s += "."
	}
	return s
}

// stuck lists one row per agent with the first reason it is stuck: an ask it
// waits on, a question, a failed run, a missed deadline, a provider Semper
// cannot read, or a run open for more than 2 h.
func (a *answerer) stuck() []Row {
	type reason struct {
		rank int
		row  Row
	}
	best := map[string]reason{}
	consider := func(k string, rank int, row Row) {
		if cur, ok := best[k]; !ok || rank < cur.rank {
			best[k] = reason{rank, row}
		}
	}
	for _, in := range a.v.Interrupts {
		if !in.Active() || in.BotID == "" || !a.inScope(in.Provider, in.BotID) {
			continue
		}
		rank := map[string]int{engine.KindApproval: 0, engine.KindQuestion: 1, engine.KindFailedRun: 2, engine.KindMissedDuty: 3}[in.Kind]
		if in.Kind == engine.KindProviderDown {
			continue
		}
		k := a.botKeyOf(in)
		consider(k, rank, Row{BotKey: k, Text: a.interruptText(in), RunID: in.RunID, InterruptID: in.ID, At: in.CreatedAt, Health: a.bots[k].Health})
	}
	down := map[provider.ID]Provider{}
	for _, p := range a.v.Providers {
		if p.Health == "auth_expired" || p.Health == "disconnected" || p.Health == "degraded" {
			down[p.ID] = p
		}
	}
	for _, b := range a.v.Bots {
		if b.Gone || b.IsGroup || !a.inScope(b.Provider, b.BotID) {
			continue
		}
		if p, ok := down[b.Provider]; ok {
			k := key(b.Provider, b.BotID)
			at := a.v.Now
			if p.Since != nil {
				at = *p.Since
			}
			consider(k, 4, Row{BotKey: k, Text: "Semper cannot read it: " + strings.ToLower(healthWords(p)) + ".", At: at, Health: b.Health})
		}
	}
	for _, r := range a.v.Runs {
		if r.State == engine.RunRunning && a.v.Now.Sub(r.OpenedAt) > longRun && a.inScope(r.Provider, r.BotID) {
			k := key(r.Provider, r.BotID)
			text := fmt.Sprintf("Working for %s with no report.", span(a.v.Now.Sub(r.OpenedAt)))
			consider(k, 5, Row{BotKey: k, Text: text, RunID: r.ID, RunState: r.State, Inferred: true, At: r.OpenedAt, Health: a.bots[k].Health})
		}
	}
	out := make([]Row, 0, len(best))
	keys := make([]string, 0, len(best))
	for k := range best {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		x, y := best[keys[i]], best[keys[j]]
		if x.rank != y.rank {
			return x.rank < y.rank
		}
		return x.row.At.Before(y.row.At) || x.row.At.Equal(y.row.At) && keys[i] < keys[j]
	})
	for _, k := range keys {
		out = append(out, best[k].row)
	}
	return out
}

// working lists the agents with a run going now, newest first.
func (a *answerer) working() []Row {
	var out []Row
	seen := map[string]bool{}
	runs := append([]engine.RunRow(nil), a.v.Runs...)
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].OpenedAt.After(runs[j].OpenedAt) })
	for _, r := range runs {
		k := key(r.Provider, r.BotID)
		if r.State != engine.RunRunning || seen[k] || !a.inScope(r.Provider, r.BotID) {
			continue
		}
		seen[k] = true
		row := a.runRow(r)
		row.At = r.OpenedAt
		out = append(out, row)
	}
	for _, b := range a.v.Bots {
		k := key(b.Provider, b.BotID)
		if b.Running && !seen[k] && !b.Gone && a.inScope(b.Provider, b.BotID) {
			seen[k] = true
			at := a.v.Now
			if b.LastActivityAt != nil {
				at = *b.LastActivityAt
			}
			out = append(out, Row{BotKey: k, Text: "Working, nothing said yet.", RunState: engine.RunRunning, At: at, Health: b.Health})
		}
	}
	return out
}

// deadlines lists the windows that came due in the window, newest first,
// and for a deadline the question names with none, when it is due next.
func (a *answerer) deadlines() []Row {
	var out []Row
	for _, d := range a.v.Duties {
		if !a.inScope(d.Provider, d.BotID) || !matchesAll(strings.ToLower(d.Name+" "+d.ID), a.q.Words) {
			continue
		}
		k := key(d.Provider, d.BotID)
		found := false
		for _, w := range a.v.Windows[d.ID] {
			// A window met early counts when it was met.
			when := w.DueAt
			if w.DecidedAt != nil && w.DecidedAt.Before(when) {
				when = *w.DecidedAt
			}
			if !a.inWindow(when) {
				continue
			}
			found = true
			row := Row{BotKey: k, RunID: w.RunID, At: w.DueAt, Health: a.bots[k].Health}
			due := w.DueAt.In(a.v.Loc).Format("15:04")
			switch w.State {
			case engine.WindowMet:
				when := due
				if w.DecidedAt != nil {
					when = w.DecidedAt.In(a.v.Loc).Format("15:04")
				}
				row.Text = fmt.Sprintf("%s: on time, done at %s (due %s).", d.Name, when, due)
			case engine.WindowMissed:
				row.Text = fmt.Sprintf("%s: missed (due %s).", d.Name, due)
				if w.RunID != "" {
					row.Text = fmt.Sprintf("%s: late (due %s).", d.Name, due)
				}
			case engine.WindowWaived:
				row.Text = fmt.Sprintf("%s: marked as done (due %s).", d.Name, due)
			default:
				continue
			}
			out = append(out, row)
		}
		if !found && len(a.q.Words) > 0 && !d.Paused {
			if next, ok := nextDue(d, a.v.Now); ok {
				out = append(out, Row{BotKey: k, Text: fmt.Sprintf("%s: not due in this window. Next due %s.", d.Name, DayClock(next, a.v.Now.In(a.v.Loc))),
					At: next, Health: a.bots[k].Health})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	return out
}

func nextDue(d engine.DutyRow, now time.Time) (time.Time, bool) {
	s, err := duty.Parse(d.Schedule)
	if err != nil {
		return time.Time{}, false
	}
	loc, err := duty.LoadZone(d.TimeZone)
	if err != nil {
		return time.Time{}, false
	}
	next := duty.NextDue(s, loc, now, 1)
	if len(next) == 0 {
		return time.Time{}, false
	}
	return next[0], true
}

// made lists what runs that ended in the window made, newest first.
func (a *answerer) made() []Row {
	var out []Row
	for _, r := range a.v.Runs {
		if r.ClosedAt == nil || !a.inWindow(*r.ClosedAt) || !a.inScope(r.Provider, r.BotID) {
			continue
		}
		for _, art := range a.v.Artifacts[r.ID] {
			text := outputs.Name(art)
			k := key(r.Provider, r.BotID)
			out = append(out, Row{BotKey: k, Text: text, RunID: r.ID, URL: art.URL, At: art.At, Health: a.bots[k].Health,
				RunState: r.State, Inferred: r.Source != "receipt"})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].At.After(out[j].At) || out[i].At.Equal(out[j].At) && out[i].URL < out[j].URL
	})
	return fold(out, func(r Row) string { return r.BotKey + "\x00" + r.URL })
}

// find lists the runs active in the window whose summary, report or
// artifacts hold every word, newest first.
func (a *answerer) find(words []string) []Row {
	if len(words) == 0 {
		return nil
	}
	var out []Row
	for _, r := range a.v.Runs {
		if !a.inWindow(r.LastActivityAt) || !a.inScope(r.Provider, r.BotID) {
			continue
		}
		hay := strings.ToLower(r.Summary + " " + reportText(r))
		for _, art := range a.v.Artifacts[r.ID] {
			hay += " " + outputs.Words(art)
		}
		if matchesAll(hay, words) {
			out = append(out, a.runRow(r))
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].At.After(out[j].At) || out[i].At.Equal(out[j].At) && out[i].RunID < out[j].RunID
	})
	return out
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
	if rc.Needs != nil {
		text += " " + *rc.Needs
	}
	return text
}

func matchesAll(hay string, words []string) bool {
	for _, w := range words {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

// coverage says what the answer stands on and what it cannot see: how many
// agents, runs that ended without a report, providers and when they were
// read, and where Semper's history starts.
func (a *answerer) coverage(rows []Row) string {
	var parts []string
	agents := 0
	for _, b := range a.v.Bots {
		if !b.Gone && !b.IsGroup && a.inScope(b.Provider, b.BotID) {
			agents++
		}
	}
	if agents == 1 {
		parts = append(parts, "From 1 agent.")
	} else {
		parts = append(parts, fmt.Sprintf("From %d agents.", agents))
	}
	inferred := 0
	for _, r := range rows {
		if r.Inferred && r.RunID != "" && (r.RunState == engine.RunSucceeded || r.RunState == engine.RunFailed || r.RunState == engine.RunSettled) {
			inferred += max(r.Count, 1)
		}
	}
	switch n := inferred; {
	case n == 1:
		parts = append(parts, "1 run ended without a report, so Semper only has its first line.")
	case n > 1:
		parts = append(parts, fmt.Sprintf("%d runs ended without a report, so Semper only has their first line.", n))
	}
	if len(a.v.Providers) == 0 {
		parts = append(parts, "No provider is connected.")
	}
	if len(a.v.Away) > 0 {
		parts = append(parts, "Semper is not connected to "+strings.Join(a.v.Away, ", ")+", so what those agents do now is not here.")
	}
	now := a.v.Now.In(a.v.Loc)
	var report []string // the platforms whose agents tell Semper what they did
	for _, p := range a.v.Providers {
		switch p.Health {
		case "auth_expired", "disconnected", "degraded":
			s := healthWords(p)
			if p.Since != nil {
				s += " since " + DayClock(*p.Since, now)
			}
			parts = append(parts, s+", so what Semper has may be out of date.")
		case "asleep": // quiet, not a problem, but not "nothing happened" (297)
			if p.Since == nil {
				parts = append(parts, p.Name+"'s agents are asleep, so Semper has not read them. What they did shows once one runs or you open one.")
				break
			}
			parts = append(parts, p.Name+"'s agents are asleep since "+DayClock(*p.Since, now)+
				", so Semper has not read them since. What they did after that shows once one runs or you open one.")
		default:
			ago := a.v.Now.Sub(p.LastRead)
			switch {
			case p.Knows == KnowsAll:
			case p.Knows == KnowsReports:
				if a.has(p.ID) {
					report = append(report, p.Name)
				}
			case p.LastRead.IsZero():
				parts = append(parts, p.Name+" not read yet.")
			case ago < time.Second: // or read since: a slow model thought for a while
				parts = append(parts, p.Name+" read just now.")
			default:
				parts = append(parts, fmt.Sprintf("%s read %s ago.", p.Name, span(ago)))
			}
		}
	}
	if n := len(report); n > 0 {
		who, verb, they := report[0], "reports", "it leaves"
		if n > 1 {
			who = strings.Join(report[:n-1], ", ") + " and " + report[n-1]
		}
		if n > 1 || strings.HasSuffix(who, "bots") {
			verb, they = "report", "they leave"
		}
		parts = append(parts, strings.ToUpper(who[:1])+who[1:]+" "+verb+" to Semper: what "+they+" out is not here.")
	}
	if !a.q.Start.IsZero() && !a.v.HistoryFrom.IsZero() && a.q.Start.Before(a.v.HistoryFrom) {
		parts = append(parts, "Semper has history from "+a.v.HistoryFrom.In(a.v.Loc).Format("2 Jan")+".")
	}
	return strings.Join(parts, " ")
}

// has says whether the platform has an agent the question is about.
func (a *answerer) has(p provider.ID) bool {
	for _, b := range a.v.Bots {
		if b.Provider == p && !b.Gone && !b.IsGroup && a.inScope(b.Provider, b.BotID) {
			return true
		}
	}
	return false
}

// seen is the empty line: all, when Semper read every agent the question is
// about for the whole window, else some, which claims only what Semper has
// seen. Asleep, not answering or signed out for part of the window means an
// agent may have done things Semper reads later (DECISIONS 297).
func (a *answerer) seen(all, some string) string {
	if len(a.v.Away) > 0 {
		return some
	}
	for _, p := range a.v.Providers {
		switch p.Health {
		case "", "ok":
			continue
		}
		if p.Since != nil && !a.q.End.IsZero() && p.Since.After(a.q.End) {
			continue // it could still read them when the window ended
		}
		if a.has(p.ID) {
			return some
		}
	}
	return all
}

func healthWords(p Provider) string {
	switch p.Health {
	case "auth_expired":
		return p.Name + " refused Semper's key"
	case "disconnected":
		return "Semper cannot reach " + p.Name
	}
	return p.Name + " is not answering"
}

// span is a duration in a few words: "40 s", "3 min", "2 h", "3 days".
func span(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}
