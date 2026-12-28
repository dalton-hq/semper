package engine

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// A Claude session whose turn failed (DECISIONS 378), as the adapter records
// it: one agent, many sessions, one thread.

type claudeSession struct {
	s          *sim
	id, deploy string
	n          int
}

func (c *claudeSession) say(at time.Time, ev map[string]any) []Event {
	c.s.t.Helper()
	c.n++
	id := "sevt_" + itoa(c.n)
	ev["id"], ev["processed_at"] = id, at.UTC().Format(time.RFC3339Nano)
	session := map[string]any{"id": c.id}
	if c.deploy != "" {
		session["deployment_id"] = c.deploy
	}
	return c.s.claude(at.Add(time.Second), map[string]any{"kind": "event", "id": c.id + ":" + id, "seq": at.UnixMilli(), "session": session, "event": ev})
}

func (c *claudeSession) user(at time.Time, text string) []Event {
	return c.say(at, map[string]any{"type": "user.message", "content": []any{map[string]any{"type": "text", "text": text}}})
}

func (c *claudeSession) agent(at time.Time, text string) []Event {
	return c.say(at, map[string]any{"type": "agent.message", "content": []any{map[string]any{"type": "text", "text": text}}})
}

func (c *claudeSession) tool(at time.Time) []Event {
	return c.say(at, map[string]any{"type": "agent.tool_use", "name": "bash", "input": map[string]any{"command": "make report"}, "evaluated_permission": "allow"})
}

// dies is what Claude writes when a turn's retries ran out: the error, then the idle.
func (c *claudeSession) dies(at time.Time, why string) {
	c.say(at, map[string]any{"type": "session.error", "error": map[string]any{"type": "model_overloaded_error", "message": why, "retry_status": map[string]any{"type": "exhausted"}}})
	c.idle(at.Add(20*time.Millisecond), "retries_exhausted")
}

func (c *claudeSession) idle(at time.Time, reason string) []Event {
	return c.say(at, map[string]any{"type": "session.status_idle", "stop_reason": map[string]any{"type": reason}})
}

func (s *sim) claudeRoster(at time.Time, running bool) {
	s.t.Helper()
	s.feed(Input{At: at, Kind: InputRoster, Provider: "claude", Roster: []provider.Bot{{ID: "agent_1", Name: "Reporter", Running: running,
		Routines: []provider.Routine{{ID: "depl_daily", Name: "Daily report", State: provider.RoutineActive}, {ID: "depl_week", Name: "Weekly report", State: provider.RoutineActive}}}}})
}

// quiet fires the timers of the runs that went quiet by at, as the daemon does.
func (s *sim) quiet(at time.Time) {
	s.t.Helper()
	for _, run := range s.runs() {
		if due := run.LastActivityAt.Add(QuietCloseFor(run.Provider)); run.State == RunRunning && !due.After(at) {
			s.feed(Input{At: at, Kind: InputClock, Provider: run.Provider, Clock: &ClockInput{Reason: ClockQuiet, RunID: run.ID, Due: due}})
		}
	}
}

func (s *sim) states() (out []string) {
	for _, r := range s.runs() {
		out = append(out, r.State)
	}
	return out
}

func wantStates(t *testing.T, s *sim, want ...string) {
	t.Helper()
	got, _ := json.Marshal(s.states())
	if w, _ := json.Marshal(want); string(got) != string(w) {
		t.Fatalf("runs = %s, want %s", got, w)
	}
}

func wantFailing(t *testing.T, s *sim, titles ...string) {
	t.Helper()
	var got []string
	for _, in := range s.failing(IntOpen) {
		got = append(got, in.Title)
	}
	a, _ := json.Marshal(got)
	if b, _ := json.Marshal(titles); string(a) != string(b) {
		t.Fatalf("failing = %s, want %s", a, b)
	}
}

func TestAClaudeTurnThatFailedIsAFailedRun(t *testing.T) {
	for _, tt := range []struct {
		name string
		end  func(c *claudeSession, at time.Time)
		want string
	}{
		{"its retries ran out", func(c *claudeSession, at time.Time) { c.dies(at, "The model is overloaded.") }, "The model is overloaded"},
		{"only the idle was read", func(c *claudeSession, at time.Time) { c.idle(at, "retries_exhausted") }, "Stopped after its retries ran out"},
		{"the budget", func(c *claudeSession, at time.Time) { c.idle(at, "budget_reached") }, "This session reached its budget. Raise it in Claude to go on"},
		{"refused", func(c *claudeSession, at time.Time) { c.idle(at, "refusal") }, "Claude refused this and did not say why"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newSim(t)
			s.claudeRoster(t0, false)
			c := &claudeSession{s: s, id: "sesn_1"}
			c.user(t0, "Write the report.")
			c.agent(t0.Add(time.Minute), "On it.")
			tt.end(c, t0.Add(2*time.Minute))
			wantStates(t, s, RunFailed)
			if r := s.runs()[0]; r.ClosedAt == nil || !r.ClosedAt.Equal(t0.Add(2*time.Minute)) {
				t.Errorf("closed at %v, want when the turn failed", r.ClosedAt)
			}
			wantFailing(t, s, tt.want)
			if b, _ := s.m.Bot("claude", "agent_1"); b.Health != HealthNeedsYou {
				t.Errorf("health = %s, want it to need you", b.Health)
			}
		})
	}
}

// TestMessagesThatFailAreCounted: with no job to name, the item says how many
// messages failed.
func TestMessagesThatFailAreCounted(t *testing.T) {
	s := newSim(t)
	c := &claudeSession{s: s, id: "sesn_1"}
	for i := range 2 {
		at := t0.Add(time.Duration(i) * time.Hour)
		c.user(at, "Write the report.")
		c.idle(at.Add(time.Minute), "budget_reached")
	}
	wantStates(t, s, RunFailed, RunFailed)
	wantFailing(t, s, "2 messages. This session reached its budget. Raise it in Claude to go on")
}

// TestAClaudeTurnYouStoppedDidNotFail, and neither did one Claude tries
// again, nor a session somebody archived.
func TestAClaudeTurnYouStoppedDidNotFail(t *testing.T) {
	s := newSim(t)
	c := &claudeSession{s: s, id: "sesn_1"}
	c.user(t0, "Write the report.")
	c.say(t0.Add(time.Minute), map[string]any{"type": "session.error", "error": map[string]any{"type": "model_overloaded_error", "message": "Overloaded.", "retry_status": map[string]any{"type": "retrying"}}})
	wantStates(t, s, RunRunning)
	c.agent(t0.Add(2*time.Minute), "Half of it.")
	c.say(t0.Add(3*time.Minute), map[string]any{"type": "user.interrupt"})
	wantStates(t, s, RunSettled)
	c.say(t0.Add(time.Hour), map[string]any{"type": "session.status_terminated"})
	wantStates(t, s, RunSettled)
	wantFailing(t, s)
}

// TestAClaudeRunThatWentQuietFirstStillFails: an agent can work for longer
// than the quiet spell with only tool calls, and then fail. The run read as
// ended; it failed.
func TestAClaudeRunThatWentQuietFirstStillFails(t *testing.T) {
	s := newSim(t)
	s.claudeRoster(t0, true)
	c := &claudeSession{s: s, id: "sesn_1", deploy: "depl_daily"}
	c.user(t0, "Write the report.")
	c.agent(t0.Add(time.Minute), "Reading the numbers.")
	c.tool(t0.Add(5 * time.Minute))
	s.quiet(t0.Add(15 * time.Minute))
	wantStates(t, s, RunSettled)
	c.tool(t0.Add(20 * time.Minute))

	// Another session of the same agent works meanwhile: its run is its own.
	other := &claudeSession{s: s, id: "sesn_2"}
	other.user(t0.Add(25*time.Minute), "And the logo?")
	c.tool(t0.Add(26 * time.Minute)) // a note joins the run that is open
	c.dies(t0.Add(30*time.Minute), "The model is overloaded.")
	wantStates(t, s, RunFailed, RunRunning)
	wantFailing(t, s, "Daily report. The model is overloaded")
	if runs := s.runs(); !runs[0].ClosedAt.Equal(t0.Add(30 * time.Minute)) {
		t.Errorf("closed at %v, want when it failed", runs[0].ClosedAt)
	}
	// The failed run holds the words that say why.
	if m, _ := s.m.Message("claude", "agent_1", "sesn_1:sevt_"+itoa(c.n-1)); m.RunID != s.runs()[0].ID {
		t.Errorf("the error is in run %q, want the failed one", m.RunID)
	}
}

// TestAClaudeJobThatWorksAgainLeavesTheItem: Semper does not record that a
// turn of Claude's ended well, so a run that ends on the agent's words, with
// the agent no longer at work, is how it knows.
func TestAClaudeJobThatWorksAgainLeavesTheItem(t *testing.T) {
	s := newSim(t)
	s.claudeRoster(t0, false)
	day := 24 * time.Hour
	job := func(n int, deploy string) *claudeSession {
		c := &claudeSession{s: s, id: "sesn_" + deploy + itoa(n), deploy: deploy}
		c.user(t0.Add(time.Duration(n)*day), "Write the report.")
		return c
	}
	job(0, "depl_daily").dies(t0.Add(time.Minute), "The model is overloaded.")
	job(1, "depl_daily").dies(t0.Add(day+time.Minute), "The model is overloaded.")
	job(2, "depl_week").dies(t0.Add(2*day+time.Minute), "The model is overloaded.")
	wantFailing(t, s, "2 jobs, 3 runs. The model is overloaded")

	// It says something, goes quiet, and still works: not known to work yet.
	s.claudeRoster(t0.Add(3*day-time.Minute), true)
	c := job(3, "depl_daily")
	c.agent(t0.Add(3*day+time.Minute), "Reading the numbers.")
	s.quiet(t0.Add(3*day + 15*time.Minute))
	wantFailing(t, s, "2 jobs, 3 runs. The model is overloaded")
	c.agent(t0.Add(3*day+30*time.Minute), "The report is written.")
	s.claudeRoster(t0.Add(3*day+31*time.Minute), false)
	s.quiet(t0.Add(3*day + 45*time.Minute))
	wantFailing(t, s, "Weekly report. The model is overloaded")

	job(9, "depl_week").agent(t0.Add(9*day+time.Minute), "The week is written.")
	// The next message closes a quiet run too, with no timer.
	job(10, "depl_daily")
	wantFailing(t, s)
}

// TestAJobsRunThatFailedSaysSo: Claude's list says only that a deployment
// started its session. How the session ended is for Semper to know.
func TestAJobsRunThatFailedSaysSo(t *testing.T) {
	s := newSim(t)
	roster := func(at time.Time) []Event {
		return s.feed(Input{At: at, Kind: InputRoster, Provider: "claude", Roster: []provider.Bot{{ID: "agent_1", Name: "Reporter", Routines: []provider.Routine{
			{ID: "depl_daily", Name: "Daily report", State: provider.RoutineActive, Runs: []provider.RoutineRun{
				{ID: "drun_2", At: t0, State: provider.RunStarted, SessionID: "sesn_2"}, {ID: "drun_1", At: t0, State: provider.RunStarted, SessionID: "sesn_1"}}}}}}})
	}
	want := func(when string, states ...string) {
		t.Helper()
		b, _ := s.m.Bot("claude", "agent_1")
		for i, run := range b.Routines[0].Runs {
			if run.State != states[i] {
				t.Errorf("%s: %s = %s, want %s", when, run.ID, run.State, states[i])
			}
		}
	}
	one, two := &claudeSession{s: s, id: "sesn_1", deploy: "depl_daily"}, &claudeSession{s: s, id: "sesn_2", deploy: "depl_daily"}
	roster(t0)
	one.user(t0, "Write the report.")
	want("at work", provider.RunStarted, provider.RunStarted)
	one.dies(t0.Add(time.Minute), "The model is overloaded.")
	want("failed", provider.RunStarted, provider.RunFailed)
	if ev := roster(t0.Add(2 * time.Minute)); hasType(ev, EvBotChanged) {
		t.Errorf("events = %v, want nothing new from the same list", types(ev))
	}
	want("read again", provider.RunStarted, provider.RunFailed)
	two.user(t0.Add(time.Hour), "Write the report.")
	two.agent(t0.Add(time.Hour+time.Minute), "The report is written.")
	s.quiet(t0.Add(2 * time.Hour))
	want("the next one worked", provider.RunStarted, provider.RunFailed)

	// The session first, then the list that names it.
	s = newSim(t)
	one = &claudeSession{s: s, id: "sesn_1"}
	one.user(t0, "Write the report.")
	one.dies(t0.Add(time.Minute), "The model is overloaded.")
	roster(t0.Add(2 * time.Minute))
	want("listed late", provider.RunStarted, provider.RunFailed)
}

// TestAHermesJobThatWentQuietFirstStillFails: the same for Hermes, whose
// chats are its sessions.
func TestAHermesJobThatWentQuietFirstStillFails(t *testing.T) {
	s := newSim(t)
	s.hermesRoster(t0, nil)
	s.hermes(t0, jobRow(1, "Morning Brief", t0, map[string]any{"role": "user", "content": "Write the brief."}))
	s.quiet(t0.Add(11 * time.Minute))
	wantStates(t, s, RunSettled)
	at := t0.Add(20 * time.Minute)
	s.hermes(at, jobRow(2, "Morning Brief", at, map[string]any{"role": "assistant", "content": "Your request was not processed.", "display_kind": "failed_turn"}))
	wantStates(t, s, RunFailed)
	wantFailing(t, s, "Morning Brief")

	// A run Hermes said was over is over: a failure after it is not its own.
	s = newSim(t)
	s.job(1, "Morning Brief", t0, "Three meetings today.")
	s.hermes(at, jobRow(3, "Morning Brief", at, map[string]any{"role": "assistant", "content": "Your request was not processed.", "display_kind": "failed_turn"}))
	wantStates(t, s, RunSettled)
}

// TestKeepGoingSaysWhyARunFailed: a run with no report failed for the reason
// the provider gives. The agent's first words are not an error.
func TestKeepGoingSaysWhyARunFailed(t *testing.T) {
	r := &reducer{m: NewModel(nil), in: Input{Provider: "claude"}}
	run := RunRow{ID: "run_1", Provider: "claude", BotID: "agent_1", State: RunFailed, Source: "inferred", Summary: "On it."}
	r.out = []Event{{Type: EvRunClosed, Run: &run, At: t0}}
	k := KeepGoingRow{Provider: "claude", BotID: "agent_1"}
	r.noteEnded(&k)
	if k.Ended == nil || k.Ended.Error != "" {
		t.Fatalf("ended = %+v, want no reason", k.Ended)
	}
	in := InterruptRow{ID: "int_1", Kind: KindFailedRun, Provider: "claude", BotID: "agent_1", RunID: "run_1", State: IntOpen,
		Details: []Detail{{Key: failWhy, Value: "The model is overloaded"}, {Key: failMessage, Value: "1 run"}}}
	r.m.Apply(Event{Type: EvInterruptRaised, Interrupt: &in})
	k.Ended = nil
	r.noteEnded(&k)
	if k.Ended.Error != "The model is overloaded" {
		t.Errorf("error = %q, want Claude's reason", k.Ended.Error)
	}
}

// TestLastRunInTheStore: SQLite finds the run a late failure belongs to, as
// the model does.
func TestLastRunInTheStore(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	feed := func(at time.Time, id, session string, ev map[string]any) {
		t.Helper()
		*now = at
		ev["id"], ev["processed_at"] = id, at.UTC().Format(time.RFC3339Nano)
		raw, _ := json.Marshal(map[string]any{"kind": "event", "id": session + ":" + id, "seq": at.UnixMilli(), "session": map[string]any{"id": session}, "event": ev})
		n := at.UnixMilli()
		if err := w.RecordPage(context.Background(), "claude", "agent_1", provider.Page{Entries: []provider.RawEntry{{Provider: "claude", BotID: "agent_1", EntryID: session + ":" + id, Seq: &n, JSON: raw}}}); err != nil {
			t.Fatal(err)
		}
	}
	text := func(typ, words string) map[string]any {
		return map[string]any{"type": typ, "content": []any{map[string]any{"type": "text", "text": words}}}
	}
	feed(t0, "sevt_1", "sesn_1", text("user.message", "Write the report."))
	feed(t0.Add(20*time.Minute), "sevt_2", "sesn_2", text("user.message", "And the logo?"))
	feed(t0.Add(21*time.Minute), "sevt_3", "sesn_1", map[string]any{"type": "session.status_idle", "stop_reason": map[string]any{"type": "retries_exhausted"}})
	rows, err := db.Reader().Query(`SELECT state FROM runs ORDER BY opened_at`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var st string
		if err := rows.Scan(&st); err != nil {
			t.Fatal(err)
		}
		got = append(got, st)
	}
	if len(got) != 2 || got[0] != RunFailed || got[1] != RunRunning {
		t.Errorf("runs = %v, want the first failed, the second at work", got)
	}
}
