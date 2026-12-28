package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// The tests' own provider: what every provider shares, in no provider's shape.
func init() { SetNormalizer(enginetest.Provider, enginetest.Normalizer) }

var t0 = time.Date(2026, 11, 13, 6, 0, 0, 0, time.UTC)

const bot = "b1"

// sim feeds inputs through Reduce and applies the events to an in-memory model.
type sim struct {
	t   *testing.T
	m   *Model
	seq int64
}

func newSim(t *testing.T) *sim { return &sim{t: t, m: NewModel(nil)} }

func (s *sim) feed(in Input) []Event {
	s.t.Helper()
	s.seq++
	in.Seq = s.seq
	if in.Provider == "" {
		in.Provider = "testbot"
	}
	events := Reduce(s.m, in)
	for _, e := range events {
		s.m.Apply(e)
	}
	return events
}

// entry feeds one entry written at `at` and seen a second later.
func (s *sim) entry(at time.Time, e map[string]any) []Event {
	return s.entrySeen(at, at.Add(time.Second), e)
}

func (s *sim) entrySeen(at, seen time.Time, e map[string]any) []Event {
	s.t.Helper()
	e["at_ms"] = at.UnixMilli()
	raw, _ := json.Marshal(e)
	sum := sha256.Sum256(raw)
	id, _ := e["id"].(string)
	return s.feed(Input{At: seen, Kind: InputRaw, BotID: bot, Entry: &RawInput{EntryID: id, ContentHash: hex.EncodeToString(sum[:]), JSON: raw}})
}

func prompt(id, text string) map[string]any { return enginetest.Prompt(id, text) }

func say(id, text string) map[string]any { return enginetest.Say(id, text) }

func withReceipt(text, status, summary, needs string, artifacts ...map[string]string) string {
	r := map[string]any{"v": 1, "status": status, "summary": summary}
	if needs != "" {
		r["needs"] = needs
	}
	if len(artifacts) > 0 {
		r["artifacts"] = artifacts
	}
	b, _ := json.Marshal(r)
	return text + "\n```semper-receipt\n" + string(b) + "\n```"
}

// choice is an open question of the agent's that Semper cannot answer: a
// provider that hands it off to its own app.
func choice(id, q string) map[string]any { return enginetest.Choice(id, q) }

// answeredChoice is the same question once someone answered it.
func answeredChoice(id, q, answer string) map[string]any {
	return enginetest.Ask(id, fact.Ask{Kind: fact.AskChoice, Title: q, Answer: answer})
}

func (s *sim) runs() []RunRow {
	var out []RunRow
	for _, r := range s.m.runs {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].OpenedAt.Before(out[j].OpenedAt) })
	return out
}

func (s *sim) interrupts(kind string) []InterruptRow {
	var out []InterruptRow
	for _, in := range s.m.interrupts {
		if in.Kind == kind {
			out = append(out, in)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *sim) bot() BotRow {
	b, _ := s.m.Bot("testbot", bot)
	return b
}

func types(events []Event) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.Type
	}
	return out
}

func TestPromptReplyAndReceiptMakeOneSucceededRun(t *testing.T) {
	s := newSim(t)
	s.entry(t0, prompt("t1u", "Write the post"))
	s.entry(t0.Add(time.Minute), say("t1s1", "Drafting it now.\nMore detail."))
	s.entry(t0.Add(5*time.Minute), say("t1s2", withReceipt("Done.", "ok", "Opened a PR", "",
		map[string]string{"kind": "github_pr", "url": "https://github.com/x/y/pull/1", "title": "PR"})))

	runs := s.runs()
	if len(runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(runs))
	}
	r := runs[0]
	if r.ID != ID("run", "testbot", bot, "t1u") {
		t.Errorf("run id = %s, want the id of its first entry", r.ID)
	}
	if r.State != RunSucceeded || r.Source != "receipt" || r.Trigger != "user" || r.Summary != "Opened a PR" || r.MessageCount != 3 {
		t.Errorf("run = %+v", r)
	}
	if r.ClosedAt == nil || !r.ClosedAt.Equal(t0.Add(5*time.Minute)) {
		t.Errorf("closed at %v, want the receipt's time", r.ClosedAt)
	}
	if len(s.m.artifacts) != 1 {
		t.Errorf("artifacts = %v", s.m.artifacts)
	}
	if b := s.bot(); b.Health != HealthIdle || b.OpenRunID != "" {
		t.Errorf("bot = %+v, want idle with no open run", b)
	}
}

func TestSummaryIsTheFirstBotLineWithoutAReceipt(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("t1s1", "Checking the inbox.\nSecond line."))
	if r := s.runs()[0]; r.Summary != "Checking the inbox." || r.Source != "inferred" || r.Trigger != "unknown" {
		t.Errorf("run = %+v", r)
	}
}

func TestQuietCloseOnTheNextEntry(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("t1s1", "First"))
	s.entry(t0.Add(15*time.Minute), say("t2s1", "Second"))
	runs := s.runs()
	if len(runs) != 2 {
		t.Fatalf("runs = %d, want 2", len(runs))
	}
	if runs[0].State != RunSettled || !runs[0].ClosedAt.Equal(t0.Add(QuietClose)) {
		t.Errorf("first run = %s closed %v, want settled at last activity + 10 min", runs[0].State, runs[0].ClosedAt)
	}
	if runs[1].State != RunRunning {
		t.Errorf("second run = %s, want running", runs[1].State)
	}
}

func TestQuietCloseByTimerDoesNotDependOnWhenTheTimerArrives(t *testing.T) {
	for _, late := range []time.Duration{0, time.Minute, 3 * time.Hour} {
		t.Run(late.String(), func(t *testing.T) {
			s := newSim(t)
			s.entry(t0, say("t1s1", "Working"))
			runID := s.runs()[0].ID
			due := t0.Add(QuietClose)
			s.feed(Input{At: due.Add(late), Kind: InputClock, Clock: &ClockInput{Reason: ClockQuiet, RunID: runID, Due: due}})
			r, _ := s.m.Run(runID)
			if r.State != RunSettled || !r.ClosedAt.Equal(due) {
				t.Errorf("run = %s closed %v, want settled at %v", r.State, r.ClosedAt, due)
			}
		})
	}
}

func TestAnEarlyTimerDoesNothing(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("t1s1", "Working"))
	s.entry(t0.Add(5*time.Minute), say("t1s2", "Still working"))
	runID := s.runs()[0].ID
	ev := s.feed(Input{At: t0.Add(QuietClose), Kind: InputClock, Clock: &ClockInput{Reason: ClockQuiet, RunID: runID, Due: t0.Add(QuietClose)}})
	if len(ev) != 0 {
		t.Errorf("events = %v, want none: activity moved the deadline", types(ev))
	}
}

func TestBlockedReceiptWaitsForALateReply(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("t1s1", withReceipt("I need you.", "blocked", "Found duplicates", "Merge the two issues?")))
	q := s.interrupts(KindQuestion)
	if len(q) != 1 || q[0].Title != "Merge the two issues?" || q[0].State != IntOpen {
		t.Fatalf("questions = %+v", q)
	}
	if r := s.runs()[0]; r.State != RunWaitingHuman {
		t.Fatalf("run = %s, want waiting_human", r.State)
	}
	if s.bot().Health != HealthNeedsYou {
		t.Errorf("health = %s, want needs_you", s.bot().Health)
	}
	s.entry(t0.Add(3*time.Hour), prompt("t2u", "Yes, merge them"))
	if runs := s.runs(); len(runs) != 1 || runs[0].State != RunRunning || runs[0].MessageCount != 2 {
		t.Errorf("runs = %+v, want the reply in the same run, back to running", runs)
	}
	if q := s.interrupts(KindQuestion); q[0].State != IntResolved || q[0].Resolution != "replied" {
		t.Errorf("question = %+v, want resolved by the reply", q[0])
	}
}

func TestBlockedWithoutNeedsStillAsks(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("t1s1", withReceipt("Stuck.", "blocked", "Stuck", "")))
	if q := s.interrupts(KindQuestion); len(q) != 1 || q[0].Title != "Is blocked and did not say why." {
		t.Errorf("questions = %+v", q)
	}
}

func TestNeedsOnASuccessfulReceiptAsksToo(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("t1s1", withReceipt("Posted.", "ok", "Posted", "Should I also post on X?")))
	if q := s.interrupts(KindQuestion); len(q) != 1 {
		t.Errorf("questions = %+v, want one (DECISIONS 025)", q)
	}
	if r := s.runs()[0]; r.State != RunSucceeded {
		t.Errorf("run = %s, want succeeded", r.State)
	}
}

func TestFailedRunUntilTheNextSuccess(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("t1s1", withReceipt("API down.", "failed", "Could not read alerts", "")))
	f := s.interrupts(KindFailedRun)
	if len(f) != 1 || f[0].Title != "Could not read alerts" || s.runs()[0].State != RunFailed {
		t.Fatalf("failed runs = %+v, run %s", f, s.runs()[0].State)
	}
	s.entry(t0.Add(time.Hour), say("t2s1", withReceipt("Fine now.", "ok", "Checked alerts", "")))
	if f := s.interrupts(KindFailedRun); f[0].State != IntResolved || f[0].Resolution != "next_run_succeeded" {
		t.Errorf("failed run = %+v", f[0])
	}
}

func TestPartialSucceedsWithAFlag(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("t1s1", withReceipt("Half.", "partial", "Did half", "")))
	if r := s.runs()[0]; r.State != RunSucceeded || !r.Partial {
		t.Errorf("run = %+v", r)
	}
}

func TestUnreadableReceiptIsKeptOnTheRun(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("t1s1", "Done.\n```semper-receipt\n{\"v\":2}\n```"))
	if r := s.runs()[0]; r.ReceiptError == "" || r.Source != "inferred" || r.State != RunRunning {
		t.Errorf("run = %+v", r)
	}
}

func TestAnOpenAskNeedsYouUntilAnswered(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("t1s1", "Drafted the post."))
	s.entry(t0.Add(time.Minute), choice("t1s2", "Publish it?"))
	a := s.interrupts(KindApproval)
	if len(a) != 1 || a[0].Resolvable || a[0].DeadlineAt != nil || a[0].Title != "Publish it?" || a[0].ApprovalKind != "choice" {
		t.Fatalf("asks = %+v", a)
	}
	if r := s.runs()[0]; r.State != RunWaitingHuman {
		t.Errorf("run = %s, want waiting_human", r.State)
	}
	if s.bot().Health != HealthNeedsYou {
		t.Errorf("health = %s", s.bot().Health)
	}

	answered := answeredChoice("t1s2", "Publish it?", "Yes")
	s.entry(t0.Add(time.Minute), answered) // the same entry, changed in place
	if a := s.interrupts(KindApproval); a[0].State != IntResolved || a[0].Resolution != "by_provider" {
		t.Errorf("ask = %+v, want resolved by the provider", a[0])
	}
	if r := s.runs()[0]; r.State != RunRunning || r.MessageCount != 2 {
		t.Errorf("run = %+v, want running again and the change not counted as a message", r)
	}
}

func TestEmailDraftsCountFor24Hours(t *testing.T) {
	draft := func(id string) map[string]any {
		return enginetest.Email(id, "a@example.com", "Hello", "Hi", "")
	}
	// Backfill: an old draft, then the agent kept working two days later.
	s := newSim(t)
	s.entrySeen(t0.Add(-48*time.Hour), t0, draft("t1s1"))
	if a := s.interrupts(KindApproval); len(a) != 1 || a[0].State != IntOpen {
		t.Fatalf("asks = %+v, want the draft raised from its own time", a)
	}
	s.entrySeen(t0.Add(-time.Hour), t0, say("t2s1", "Later work"))
	a := s.interrupts(KindApproval)
	if a[0].State != IntExpired || !a[0].ResolvedAt.Equal(t0.Add(-24*time.Hour)) {
		t.Errorf("old draft = %s at %v, want expired at its time + 24 h", a[0].State, a[0].ResolvedAt)
	}

	// Live: a fresh draft expires through its timer, at its due time however late the timer runs.
	s2 := newSim(t)
	s2.entry(t0, draft("t1s1"))
	b := s2.interrupts(KindApproval)
	due := t0.Add(24 * time.Hour)
	s2.feed(Input{At: due.Add(time.Hour), Kind: InputClock, Clock: &ClockInput{Reason: ClockAskExpiry, InterruptID: b[0].ID, Due: due}})
	if b := s2.interrupts(KindApproval); b[0].State != IntExpired || !b[0].ResolvedAt.Equal(due) {
		t.Errorf("draft ask = %s at %v, want expired at %v", b[0].State, b[0].ResolvedAt, due)
	}
}

// A permission without a deadline of the provider's gets none from Semper.
func TestAPermissionIsResolvableWithNoGuessedDeadline(t *testing.T) {
	s := newSim(t)
	s.entry(t0, enginetest.Permission("e3", "r1", "rm -rf /tmp/build", "pending"))
	a := s.interrupts(KindApproval)
	if len(a) != 1 || !a[0].Resolvable || a[0].DeadlineAt != nil || a[0].ApprovalRequestID != "r1" || a[0].ApprovalEntryID != "e3" {
		t.Errorf("card = %+v", a)
	}
}

func TestTriggers(t *testing.T) {
	tests := []struct {
		name  string
		entry map[string]any
		want  string
	}{
		{"typed", prompt("t1u", "x"), "user"},
		{"another agent", map[string]any{"id": "i1", "role": "user", "text": "x", "trigger": "bot", "from_agent": "a2"}, "bot"},
		{"a wake-up", map[string]any{"id": "i2", "role": "user", "text": "x", "trigger": "event"}, "event"},
		{"the bot first", say("t1s1", "Routine started"), "unknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSim(t)
			s.entry(t0, tt.entry)
			if r := s.runs()[0]; r.Trigger != tt.want {
				t.Errorf("trigger = %s, want %s", r.Trigger, tt.want)
			}
		})
	}
}

func TestSystemNotesNeverOpenARun(t *testing.T) {
	s := newSim(t)
	s.entry(t0, enginetest.Note("event-1", "Created the routine Daily"))
	s.entry(t0, enginetest.Note("notice-1", "A task stopped."))
	if len(s.m.runs) != 0 {
		t.Errorf("runs = %d, want none", len(s.m.runs))
	}
	if len(s.m.messages) != 2 {
		t.Errorf("messages = %d, want the notes recorded", len(s.m.messages))
	}
}

func TestLinksAreArtifactsOnlyWithoutAReceipt(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("t1s1", "See https://example.com/a and https://example.com/b."))
	if len(s.m.artifacts) != 2 {
		t.Fatalf("artifacts = %d, want 2 links", len(s.m.artifacts))
	}
	s2 := newSim(t)
	s2.entry(t0, say("t1s1", withReceipt("Done", "ok", "Done", "")))
	s2.entry(t0.Add(time.Minute), say("t2s1", withReceipt("See https://example.com/c", "ok", "Linked", "")))
	if len(s2.m.artifacts) != 0 {
		t.Errorf("artifacts = %d, want none: a run with a receipt lists its own", len(s2.m.artifacts))
	}
}

// TestArtifactsKeepTheirWordsAndWhereTheyCameFrom: a link keeps the words it
// was linked with and its line; a report's artifact says a report named it,
// and takes over a link its run already showed (DECISIONS 152).
func TestArtifactsKeepTheirWordsAndWhereTheyCameFrom(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("t1s1", "Asked [whether 15:30 works](https://mail.example.com/t/1) and opened [the PR](https://github.com/o/r/pull/7)."))
	pr := ID("art", s.runs()[0].ID, "https://github.com/o/r/pull/7")
	mail := ID("art", s.runs()[0].ID, "https://mail.example.com/t/1")
	if a := s.m.artifacts[mail]; a.Title != "whether 15:30 works" || a.Source != ArtifactFromMessage || a.Kind != "link" ||
		a.Context != "Asked whether 15:30 works and opened the PR." {
		t.Errorf("mail link = %+v", a)
	}
	s.entry(t0.Add(time.Minute), say("t1s2", withReceipt("Done", "ok", "Opened a PR", "",
		map[string]string{"kind": "github_pr", "url": "https://github.com/o/r/pull/7", "title": "Fix the OOM"},
		map[string]string{"kind": "doc", "url": "https://docs.example.com/d"})))
	if a := s.m.artifacts[pr]; a.Source != ArtifactFromReceipt || a.Kind != "github_pr" || a.Title != "Fix the OOM" ||
		a.Context != "Asked whether 15:30 works and opened the PR." || !a.At.Equal(t0) {
		t.Errorf("the PR the report named = %+v, want the report's, with the link's line and time", a)
	}
	if a := s.m.artifacts[ID("art", s.runs()[0].ID, "https://docs.example.com/d")]; a.Source != ArtifactFromReceipt || a.Title != "" {
		t.Errorf("doc = %+v", a)
	}
	if a := s.m.artifacts[mail]; a.Source != ArtifactFromMessage {
		t.Errorf("a link the report did not name = %+v, want it kept as a link", a)
	}
}

func TestRosterSeenChangedGoneAndQuietOnNoise(t *testing.T) {
	s := newSim(t)
	roster := func(bots ...provider.Bot) []Event {
		return s.feed(Input{At: t0, Kind: InputRoster, Roster: bots})
	}
	ev := roster(provider.Bot{ID: "b1", Name: "standup", Raw: json.RawMessage(`{"snapshotSeq":1}`)}, provider.Bot{ID: "b2", Name: "blog"})
	if fmt.Sprint(types(ev)) != "[bot.seen bot.seen]" {
		t.Errorf("first roster = %v", types(ev))
	}
	if ev := roster(provider.Bot{ID: "b1", Name: "standup", Raw: json.RawMessage(`{"snapshotSeq":2}`)}, provider.Bot{ID: "b2", Name: "blog"}); len(ev) != 0 {
		t.Errorf("a roster that only changed counters gave %v, want nothing", types(ev))
	}
	ev = roster(provider.Bot{ID: "b1", Name: "standup notes", Running: true})
	if fmt.Sprint(types(ev)) != "[bot.changed update.recorded bot.gone update.recorded bot.changed]" {
		t.Errorf("rename, b2 gone, b1 working = %v", types(ev))
	}
	if b, _ := s.m.Bot("testbot", "b1"); b.Health != HealthWorking {
		t.Errorf("a running bot's health = %s, want working", b.Health)
	}
}

func TestProviderHealthRaisesAndClearsProviderDown(t *testing.T) {
	s := newSim(t)
	s.feed(Input{At: t0, Kind: InputRoster, Roster: []provider.Bot{{ID: "b1"}}})
	s.feed(Input{At: t0, Kind: InputProvider, Health: &HealthInput{Health: "auth_expired", Reason: "the sign-in expired"}})
	down := s.interrupts(KindProviderDown)
	if len(down) != 1 || down[0].State != IntOpen {
		t.Fatalf("provider down = %+v", down)
	}
	p, _ := s.m.Provider("testbot")
	if p.Health != "auth_expired" {
		t.Errorf("provider = %+v", p)
	}
	if ev := s.feed(Input{At: t0, Kind: InputProvider, Health: &HealthInput{Health: "auth_expired", Reason: "the sign-in expired"}}); len(ev) != 0 {
		t.Errorf("the same health again gave %v, want nothing", types(ev))
	}
	s.feed(Input{At: t0.Add(time.Minute), Kind: InputProvider, Health: &HealthInput{Health: "ok"}})
	if down := s.interrupts(KindProviderDown); down[0].State != IntResolved || down[0].Resolution != "recovered" {
		t.Errorf("provider down = %+v", down[0])
	}
}

// Every outage clears when the provider answers again, not just the first,
// and there is never more than one open at a time (an Inbox once
// kept five stale ones).
func TestProviderDownClearsEveryTimeAndNeverStacks(t *testing.T) {
	s := newSim(t)
	s.feed(Input{At: t0, Kind: InputRoster, Roster: []provider.Bot{{ID: "b1"}}})
	at := t0
	health := func(h, reason string) {
		at = at.Add(time.Minute)
		s.feed(Input{At: at, Kind: InputProvider, Health: &HealthInput{Health: h, Reason: reason}})
	}
	open := func() []InterruptRow {
		var out []InterruptRow
		for _, in := range s.interrupts(KindProviderDown) {
			if in.Active() {
				out = append(out, in)
			}
		}
		return out
	}
	for round := range 3 {
		health("auth_expired", "the sign-in expired")
		health("degraded", "timeout")
		if o := open(); len(o) != 1 {
			t.Fatalf("round %d: %d open, want 1: %+v", round, len(o), o)
		}
		health("ok", "")
		if o := open(); len(o) != 0 {
			t.Fatalf("round %d: %d still open after the provider answered: %+v", round, len(o), o)
		}
	}
}

// Not answering puts nothing in the Inbox; a sign-in that expires then does,
// once, and it stays until the provider answers, whatever comes between.
func TestProviderDownIsOnlyForWhatNeedsYou(t *testing.T) {
	s := newSim(t)
	s.feed(Input{At: t0, Kind: InputRoster, Roster: []provider.Bot{{ID: "b1"}}})
	s.feed(Input{At: t0, Kind: InputProvider, Health: &HealthInput{Health: "degraded", Reason: "timeout"}})
	if down := s.interrupts(KindProviderDown); len(down) != 0 {
		t.Fatalf("not answering raised %+v", down)
	}
	s.feed(Input{At: t0.Add(time.Minute), Kind: InputProvider, Health: &HealthInput{Health: "auth_expired", Reason: "the sign-in expired"}})
	s.feed(Input{At: t0.Add(2 * time.Minute), Kind: InputProvider, Health: &HealthInput{Health: "degraded", Reason: "timeout"}})
	down := s.interrupts(KindProviderDown)
	if len(down) != 1 || !down[0].Active() || !strings.Contains(down[0].Title, "stopped accepting Semper") {
		t.Fatalf("provider down = %+v", down)
	}
	if down[0].CreatedAt != t0.Add(time.Minute) {
		t.Errorf("created %v, want when the sign-in expired", down[0].CreatedAt)
	}
}

// Sleeping agents are a quiet state: the provider says
// asleep, its agents keep their own health, nothing reaches the Inbox, and
// waking up is a recovery.
func TestAsleepIsQuiet(t *testing.T) {
	s := newSim(t)
	s.feed(Input{At: t0, Kind: InputRoster, Roster: []provider.Bot{{ID: "b1"}}})
	s.feed(Input{At: t0, Kind: InputProvider, Health: &HealthInput{Health: "ok"}})
	ev := s.feed(Input{At: t0.Add(time.Minute), Kind: InputProvider, Health: &HealthInput{Health: "asleep", Reason: "asleep"}})
	if fmt.Sprint(types(ev)) != "[provider.asleep]" {
		t.Errorf("events = %v, want [provider.asleep]", types(ev))
	}
	p, _ := s.m.Provider("testbot")
	if p.Health != "asleep" || p.Reason != "asleep" || p.Since == nil || !p.Since.Equal(t0.Add(time.Minute)) {
		t.Errorf("provider = %+v", p)
	}
	if b, _ := s.m.Bot("testbot", "b1"); b.Health != HealthIdle {
		t.Errorf("an agent's health while asleep = %s, want idle", b.Health)
	}
	if down := s.interrupts(KindProviderDown); len(down) != 0 {
		t.Errorf("asleep raised %+v", down)
	}
	if ev := s.feed(Input{At: t0.Add(2 * time.Minute), Kind: InputProvider, Health: &HealthInput{Health: "asleep", Reason: "asleep"}}); len(ev) != 0 {
		t.Errorf("asleep again gave %v, want nothing", types(ev))
	}
	// Asleep is an answer: the sign-in works, so a lost sign-in's alert clears.
	s.feed(Input{At: t0.Add(3 * time.Minute), Kind: InputProvider, Health: &HealthInput{Health: "auth_expired", Reason: "the sign-in expired"}})
	s.feed(Input{At: t0.Add(4 * time.Minute), Kind: InputProvider, Health: &HealthInput{Health: "asleep", Reason: "asleep"}})
	if down := s.interrupts(KindProviderDown); len(down) != 1 || down[0].Active() || down[0].Resolution != "recovered" {
		t.Errorf("provider down after asleep = %+v, want cleared", down)
	}
	ev = s.feed(Input{At: t0.Add(time.Hour), Kind: InputProvider, Health: &HealthInput{Health: "ok", Reason: "awake"}})
	if fmt.Sprint(types(ev)) != "[provider.recovered]" {
		t.Errorf("waking up = %v, want [provider.recovered]", types(ev))
	}
}

func TestAGapLeavesANoteInTheHistory(t *testing.T) {
	s := newSim(t)
	s.feed(Input{At: t0, Kind: InputProvider, BotID: bot, Health: &HealthInput{Health: "gap"}})
	if len(s.m.messages) != 1 || s.bot().BotID != bot {
		t.Errorf("messages = %v", s.m.messages)
	}
}

func TestReduceIsPure(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("t1s1", "Hello"))
	raw, _ := json.Marshal(say("t1s2", withReceipt("Done", "ok", "Did it", "")))
	in := Input{Seq: 99, At: t0.Add(time.Minute), Kind: InputRaw, Provider: "testbot", BotID: bot, Entry: &RawInput{EntryID: "t1s2", ContentHash: "h", JSON: raw}}
	a, _ := json.Marshal(Reduce(s.m, in))
	b, _ := json.Marshal(Reduce(s.m, in))
	if string(a) != string(b) {
		t.Error("the same view and input gave different events")
	}
	if r := s.runs()[0]; r.State != RunRunning {
		t.Error("Reduce changed the view it was given")
	}
}
