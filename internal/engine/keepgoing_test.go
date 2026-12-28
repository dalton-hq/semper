package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/suggest"
)

// Keep going (DECISIONS 288 to 293).

// keepGoing turns the test bot's Keep going on or off.
func (s *sim) keepGoing(at time.Time, on bool, extra ...func(*KeepGoingCommand)) []Event {
	s.t.Helper()
	kc := &KeepGoingCommand{On: on}
	for _, f := range extra {
		f(kc)
	}
	return s.feed(Input{At: at, Kind: InputCommand, BotID: bot, Command: &CommandInput{Kind: CommandKeepGoing, KeepGoing: kc}})
}

func withCap(n int) func(*KeepGoingCommand) { return func(c *KeepGoingCommand) { c.Cap = n } }

func inZone(tz string) func(*KeepGoingCommand) { return func(c *KeepGoingCommand) { c.TimeZone = tz } }

func (s *sim) kg() KeepGoingRow {
	s.t.Helper()
	k, ok := s.m.KeepGoing("testbot", bot)
	if !ok {
		s.t.Fatalf("no keep going row")
	}
	return k
}

// kgSend records the send the daemon makes for a ready step, as
// api.KeepGoingSend records it, and returns its nonce.
func (s *sim) kgSend(at time.Time, step KeepGoingStep) string {
	s.t.Helper()
	if step.State != StepReady {
		s.t.Fatalf("step %s is %s, want ready", step.ID, step.State)
	}
	nonce := FireNonce(step.ID)
	c := &CommandInput{Kind: CommandSend, Nonce: nonce, ClientRequestID: step.ID, Text: step.Text,
		KeepGoingStep: step.ID, KeepGoingKind: step.Kind, SuggestionID: step.SuggestionID, Suggest: step.Kind == StepSuggest}
	s.feed(Input{At: at, Kind: InputCommand, BotID: bot, Command: c})
	return nonce
}

// tick fires the bot's Keep going timer due at `at`, run a second late.
func (s *sim) tick(at time.Time) []Event {
	s.t.Helper()
	return s.feed(Input{At: at.Add(time.Second), Kind: InputClock, BotID: bot, Clock: &ClockInput{Reason: ClockKeepGoing, BotID: bot, Due: at}})
}

// runDone is a person's run that the agent closes with a receipt.
func (s *sim) runDone(at time.Time, id, status, summary string) {
	s.t.Helper()
	s.entry(at, prompt(id+"u", "Do the thing"))
	s.entry(at.Add(time.Minute), say(id+"s", withReceipt("Over.", status, summary, "")))
}

// landed is the agent taking a sent step: its message, then its own reply.
func (s *sim) landed(at time.Time, id, nonce, text, replyText string) {
	s.t.Helper()
	s.entry(at, sentPrompt(id+"u", nonce, text))
	if replyText != "" {
		s.entry(at.Add(time.Second), say(id+"s", replyText))
	}
}

func (s *sim) gbMessage(entryID string) MessageRow {
	s.t.Helper()
	m, ok := s.m.Message("testbot", bot, entryID)
	if !ok {
		s.t.Fatalf("no message %s", entryID)
	}
	return m
}

func notes(evs []Event) []string {
	var out []string
	for _, e := range evs {
		if e.Type == EvMessageRecorded && e.Message != nil && e.Message.KeepGoing == StepNote {
			out = append(out, e.Message.Text)
		}
	}
	return out
}

const twoTasks = "Here is what I would take on.\n- Suggested: Write the launch post - The draft is half done\n- Suggested: Fix the flaky test - It failed twice today"

func TestKeepGoingIsOffUntilThePersonTurnsItOn(t *testing.T) {
	s := newSim(t)
	s.runDone(t0, "t1", "ok", "Shipped")
	if _, ok := s.m.KeepGoing("testbot", bot); ok {
		t.Fatalf("a row with Keep going never turned on")
	}
	evs := s.keepGoing(t0.Add(time.Hour), true)
	k := s.kg()
	if !k.On || k.Cap != KeepGoingCap || k.TimeZone != "UTC" || !k.ChangedAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("row = %+v", k)
	}
	// Idle when turned on: it starts right away, with Suggest tasks (no open suggestion).
	if k.Step == nil || k.Step.Kind != StepSuggest || k.Step.State != StepReady || k.Step.Text != suggest.Prompt(false) {
		t.Fatalf("step = %+v, want Suggest tasks ready", k.Step)
	}
	if !hasEvent(evs, EvKeepGoingUpdated) {
		t.Errorf("events = %v", types(evs))
	}
	if len(k.Ready()) != 1 {
		t.Errorf("ready = %v", k.Ready())
	}
	s.keepGoing(t0.Add(time.Hour+time.Minute), false)
	k = s.kg()
	if k.On || k.Off != "" || k.Step.State != StepDropped || len(k.Ready()) != 0 || k.WakeAt != nil {
		t.Errorf("after off = %+v step %+v", k, k.Step)
	}
}

// TestKeepGoingSuggestsThenStartsTheFirstSuggestion: a run ends done, Semper
// sends Suggest tasks, and starts the first task that comes back, no sooner
// than 2 minutes after its last start.
func TestKeepGoingSuggestsThenStartsTheFirstSuggestion(t *testing.T) {
	s := newSim(t)
	s.entry(t0, prompt("t1u", "Write the post"))
	s.keepGoing(t0.Add(time.Second), true)
	if k := s.kg(); k.Step != nil {
		t.Fatalf("working: no step yet, got %+v", k.Step)
	}
	s.entry(t0.Add(time.Minute), say("t1s", withReceipt("Done.", "ok", "Wrote it", "")))
	k := s.kg()
	if k.Step == nil || k.Step.Kind != StepSuggest || k.Step.State != StepReady || !k.Step.DueAt.Equal(t0.Add(time.Minute+time.Second)) {
		t.Fatalf("after done = %+v", k.Step)
	}
	if k.Step.ID != KeepGoingStepID("testbot", bot, StepSuggest, s.seq) {
		t.Errorf("step id = %s", k.Step.ID)
	}
	sentAt := t0.Add(2 * time.Minute)
	nonce := s.kgSend(sentAt, *k.Step)
	k = s.kg()
	if k.Step.State != StepSent || k.Starts != 1 || !k.LastStartAt.Equal(sentAt) || k.Day != "2026-11-13" || k.Step.Nonce != nonce {
		t.Fatalf("after send = %+v step %+v", k, k.Step)
	}
	if s.sendRow(nonce).KeepGoing != StepSuggest || !s.sendRow(nonce).Suggest {
		t.Errorf("send = %+v", s.sendRow(nonce))
	}
	s.landed(sentAt.Add(10*time.Second), "t2", nonce, suggest.Prompt(false), twoTasks)
	if m := s.gbMessage("t2u"); m.KeepGoing != StepSuggest {
		t.Errorf("thread message = %+v, want marked as Keep going's", m)
	}
	s.entry(sentAt.Add(30*time.Second), say("t2r", withReceipt("That is my list.", "ok", "Listed two tasks", "")))
	k = s.kg()
	if k.Step.Kind != StepStart || k.Step.State != StepPlanned || !k.Step.DueAt.Equal(sentAt.Add(KeepGoingSpacing)) {
		t.Fatalf("next = %+v, want a start planned 2 minutes after the last", k.Step)
	}
	if k.Step.Title != "Write the launch post" || k.Step.Text != suggest.StartText("Write the launch post", "The draft is half done") {
		t.Errorf("start = %+v", k.Step)
	}
	if k.WakeAt == nil || !k.WakeAt.Equal(sentAt.Add(KeepGoingSpacing)) {
		t.Errorf("wake = %v", k.WakeAt)
	}
	s.tick(*k.WakeAt)
	k = s.kg()
	if k.Step.State != StepReady {
		t.Fatalf("after the timer = %+v", k.Step)
	}
	start := s.kgSend(sentAt.Add(KeepGoingSpacing+2*time.Second), *k.Step)
	if sug, _ := s.m.Suggestion(k.Step.SuggestionID); sug.State != SuggestionStarted {
		t.Errorf("suggestion = %+v, want started", sug)
	}
	if k := s.kg(); k.Starts != 2 {
		t.Errorf("starts = %d", k.Starts)
	}
	_ = start
}

// TestKeepGoingActsOnAnEarlyTimer: Go's timers run on the monotonic clock
// while due times are wall times, so a timer can fire a few milliseconds
// before its due time by the wall clock (seen live on 2026-12-15, a run's
// quiet close 16 ms early). Keep going acts at the clock input's due time,
// so an early fire still readies the planned start: no wake-up is lost and
// nothing waits for another input to come by.
func TestKeepGoingActsOnAnEarlyTimer(t *testing.T) {
	s := newSim(t)
	s.keepGoing(t0, true)
	k := s.kg()
	sentAt := t0.Add(time.Minute)
	nonce := s.kgSend(sentAt, *k.Step)
	s.landed(sentAt.Add(10*time.Second), "t2", nonce, suggest.Prompt(false), twoTasks)
	s.entry(sentAt.Add(30*time.Second), say("t2r", withReceipt("That is my list.", "ok", "Listed two tasks", "")))
	k = s.kg()
	if k.Step.Kind != StepStart || k.Step.State != StepPlanned || k.WakeAt == nil || !k.WakeAt.Equal(k.Step.DueAt) {
		t.Fatalf("before the timer = %+v, wake %v: want a planned start with its wake armed", k.Step, k.WakeAt)
	}
	due := *k.WakeAt
	s.feed(Input{At: due.Add(-16 * time.Millisecond), Kind: InputClock, BotID: bot, Clock: &ClockInput{Reason: ClockKeepGoing, BotID: bot, Due: due}})
	if k := s.kg(); k.Step.State != StepReady {
		t.Fatalf("after a timer 16 ms early = %+v, want ready", k.Step)
	}
}

// TestKeepGoingDropsAStepWhenTheAgentGetsBusy: the person sends work first.
func TestKeepGoingDropsAStepWhenTheAgentGetsBusy(t *testing.T) {
	s := newSim(t)
	s.keepGoing(t0, true)
	if k := s.kg(); k.Step == nil || k.Step.State != StepReady {
		t.Fatalf("step = %+v", k.Step)
	}
	s.entry(t0.Add(time.Second), prompt("p1", "Something else first"))
	k := s.kg()
	if k.Step.State != StepDropped || len(k.Ready()) != 0 {
		t.Fatalf("step = %+v, want dropped", k.Step)
	}
}

// TestKeepGoingRestsWhenNoTaskComesBack: an answer in the agent's own words.
func TestKeepGoingRestsWhenNoTaskComesBack(t *testing.T) {
	s := newSim(t)
	s.keepGoing(t0, true)
	nonce := s.kgSend(t0.Add(time.Second), *s.kg().Step)
	s.landed(t0.Add(time.Minute), "t1", nonce, suggest.Prompt(false), "")
	evs := s.entry(t0.Add(2*time.Minute), say("t1s", withReceipt("Nothing comes to mind.", "ok", "No ideas", "")))
	k := s.kg()
	if k.Rest != RestOwnWords || k.Step.State != StepDone || k.Step.Outcome != "ok" {
		t.Fatalf("row = %+v step %+v", k, k.Step)
	}
	if got := notes(evs); len(got) != 1 || !strings.HasPrefix(got[0], "Keep going rests:") {
		t.Errorf("notes = %q", got)
	}
	// Resting: nothing new while the agent stays idle.
	s.tick(t0.Add(3 * time.Hour))
	if k := s.kg(); k.Step.State != StepDone || k.Rest != RestOwnWords {
		t.Errorf("resting = %+v", k.Step)
	}
	// More work since: it goes on.
	s.runDone(t0.Add(4*time.Hour), "t2", "ok", "Did more")
	if k := s.kg(); k.Rest != "" || k.Step.State != StepReady || k.Step.Kind != StepSuggest {
		t.Errorf("after more work = %+v step %+v", k, k.Step)
	}
}

// TestKeepGoingRestsWhenItsStartReachesNoRun: sent, never landed.
func TestKeepGoingRestsWhenItsStartReachesNoRun(t *testing.T) {
	s := newSim(t)
	s.keepGoing(t0, true)
	s.kgSend(t0.Add(time.Second), *s.kg().Step)
	k := s.kg()
	if k.WakeAt == nil || !k.WakeAt.Equal(t0.Add(time.Second+KeepGoingNoAnswer)) {
		t.Fatalf("wake = %v", k.WakeAt)
	}
	s.tick(*k.WakeAt)
	k = s.kg()
	if k.Rest != RestNoAnswer || k.Step.Outcome != "no_run" {
		t.Fatalf("row = %+v step %+v", k, k.Step)
	}
}

// TestKeepGoingRetriesAnErrorOnceThenPausesAfterThree.
func TestKeepGoingRetriesAnErrorOnceThenPausesAfterThree(t *testing.T) {
	s := newSim(t)
	s.entry(t0, prompt("t1u", "Build it"))
	s.keepGoing(t0.Add(time.Second), true)
	s.entry(t0.Add(time.Minute), say("t1s", withReceipt("Broke.", "failed", "Build broke", "")))
	k := s.kg()
	if k.Step == nil || k.Step.Kind != StepRetry || k.Step.State != StepReady || k.Errors != 0 {
		t.Fatalf("after a failed run = %+v step %+v", k, k.Step)
	}
	want := "Your last run ended with an error: Build broke. Try again, or pick your next task."
	if k.Step.Text != want || RetryText("") != "Your last run ended with an error: it did not say why. Try again, or pick your next task." {
		t.Errorf("retry text = %q", k.Step.Text)
	}

	// 1: the retry fails too. It is not retried again: Suggest tasks next.
	at := t0.Add(5 * time.Minute)
	nonce := s.kgSend(at, *k.Step)
	s.landed(at.Add(time.Second), "r1", nonce, k.Step.Text, withReceipt("Still broke.", "failed", "Still broke", ""))
	k = s.kg()
	if k.Errors != 1 || k.Step.Kind != StepSuggest || k.Step.State != StepPlanned {
		t.Fatalf("after error 1 = %+v step %+v", k, k.Step)
	}
	// 2: Suggest tasks' run fails: that run gets its one retry.
	s.tick(k.Step.DueAt)
	at = s.kg().Step.DueAt.Add(time.Second)
	nonce = s.kgSend(at, *s.kg().Step)
	s.landed(at.Add(time.Second), "r2", nonce, suggest.Prompt(false), withReceipt("Broke.", "failed", "Tool down", ""))
	k = s.kg()
	if k.Errors != 2 || k.Step.Kind != StepRetry || !strings.Contains(k.Step.Text, "Tool down") {
		t.Fatalf("after error 2 = %+v step %+v", k, k.Step)
	}
	// 3: the third start in a row that ends in an error pauses it.
	s.tick(k.Step.DueAt)
	at = s.kg().Step.DueAt.Add(time.Second)
	nonce = s.kgSend(at, *s.kg().Step)
	s.entry(at.Add(time.Second), sentPrompt("r3u", nonce, s.kg().Step.Text))
	evs := s.entry(at.Add(2*time.Second), say("r3s", withReceipt("Broke.", "failed", "Tool down", "")))
	k = s.kg()
	if k.On || k.Off != KeepGoingOffErrors || k.Errors != 3 || len(k.Ready()) != 0 || k.WakeAt != nil {
		t.Fatalf("after error 3 = %+v", k)
	}
	if got := notes(evs); len(got) != 1 || !strings.HasPrefix(got[0], "Keep going paused: 3 starts in a row") {
		t.Errorf("notes = %q", got)
	}
	// Turned on again: a fresh count, and the old error is not retried.
	s.keepGoing(at.Add(time.Hour), true)
	if k := s.kg(); !k.On || k.Errors != 0 || k.Off != "" || k.Step.Kind != StepSuggest {
		t.Errorf("on again = %+v step %+v", k, k.Step)
	}
}

// TestKeepGoingAnOKRunResetsTheErrorCount.
func TestKeepGoingAnOKRunResetsTheErrorCount(t *testing.T) {
	s := newSim(t)
	s.keepGoing(t0, true)
	nonce := s.kgSend(t0.Add(time.Second), *s.kg().Step)
	s.landed(t0.Add(time.Minute), "a", nonce, suggest.Prompt(false), withReceipt("Broke.", "failed", "Broke", ""))
	if k := s.kg(); k.Errors != 1 {
		t.Fatalf("errors = %d", k.Errors)
	}
	s.tick(s.kg().Step.DueAt)
	at := s.kg().Step.DueAt.Add(time.Second)
	nonce = s.kgSend(at, *s.kg().Step)
	s.landed(at.Add(time.Second), "b", nonce, s.kg().Step.Text, twoTasks)
	s.entry(at.Add(time.Minute), say("bs2", withReceipt("Fixed.", "ok", "Fixed", "")))
	// A retry's reply is not read for tasks: Suggest tasks is next.
	if k := s.kg(); k.Errors != 0 || k.Step.Kind != StepSuggest || k.Retried == "" {
		t.Errorf("after ok = %+v step %+v", k, k.Step)
	}
}

// TestKeepGoingRestsAtTheDailyCapUntilThePersonsNextDay, in their time zone.
func TestKeepGoingRestsAtTheDailyCapUntilThePersonsNextDay(t *testing.T) {
	s := newSim(t)
	// 03:00 UTC is 22:00 the day before in New York.
	at := time.Date(2026, 11, 13, 3, 0, 0, 0, time.UTC)
	s.keepGoing(at, true, withCap(2), inZone("America/New_York"))
	for i, id := range []string{"a", "b"} {
		k := s.kg()
		if k.Step.State == StepPlanned {
			s.tick(k.Step.DueAt)
			k = s.kg()
		}
		sent := k.Step.DueAt.Add(time.Second)
		nonce := s.kgSend(sent, *k.Step)
		s.landed(sent.Add(time.Second), id, nonce, k.Step.Text, withReceipt("No ideas.", "ok", "No ideas", ""))
		if k := s.kg(); k.Starts != i+1 || k.Day != "2026-11-12" {
			t.Fatalf("start %d = %+v", i+1, k)
		}
		if i == 0 {
			// Resting on its own words: more work lets it go on.
			s.runDone(sent.Add(time.Minute), "w"+id, "ok", "More")
		}
	}
	// Its own words again, then more work: at the cap now.
	evs := []Event{}
	evs = append(evs, s.entry(at.Add(20*time.Minute), prompt("wbu", "One more"))...)
	evs = append(evs, s.entry(at.Add(21*time.Minute), say("wbs", withReceipt("Done.", "ok", "Done", "")))...)
	k := s.kg()
	if k.Rest != RestCap || k.RestUntil == nil || !k.RestUntil.Equal(time.Date(2026, 11, 13, 5, 0, 0, 0, time.UTC)) {
		t.Fatalf("at the cap = %+v", k)
	}
	if got := notes(evs); len(got) != 1 || got[0] != "Kept going 2 times today. Starts again tomorrow, or raise the cap." {
		t.Errorf("notes = %q", got)
	}
	if !k.WakeAt.Equal(*k.RestUntil) {
		t.Errorf("wake = %v, want the next day", k.WakeAt)
	}
	// Midnight in New York (05:00 UTC), still the same day in UTC: it starts again.
	s.tick(*k.RestUntil)
	k = s.kg()
	if k.Rest != "" || k.Starts != 0 || k.Day != "2026-11-13" || k.Step.State != StepReady {
		t.Errorf("next day = %+v step %+v", k, k.Step)
	}
}

// TestKeepGoingRaisingTheCapEndsTheRest.
func TestKeepGoingRaisingTheCapEndsTheRest(t *testing.T) {
	s := newSim(t)
	s.keepGoing(t0, true, withCap(1))
	nonce := s.kgSend(t0.Add(time.Second), *s.kg().Step)
	s.landed(t0.Add(time.Minute), "a", nonce, suggest.Prompt(false), twoTasks)
	s.entry(t0.Add(2*time.Minute), say("a2", withReceipt("Listed.", "ok", "Listed", "")))
	if k := s.kg(); k.Rest != RestCap {
		t.Fatalf("row = %+v", k)
	}
	s.keepGoing(t0.Add(3*time.Minute), true, withCap(5))
	k := s.kg()
	if k.Rest != "" || k.Cap != 5 || k.Step.Kind != StepStart || k.Step.State != StepReady {
		t.Errorf("after raising = %+v step %+v", k, k.Step)
	}
	// Out of range: the cap stays.
	s.keepGoing(t0.Add(4*time.Minute), true, withCap(KeepGoingMaxCap+1))
	if k := s.kg(); k.Cap != 5 {
		t.Errorf("cap = %d", k.Cap)
	}
}

// TestKeepGoingStopTurnsItOff: Stop on the agent, and Stop all.
func TestKeepGoingStopTurnsItOff(t *testing.T) {
	cases := []struct {
		name string
		cmd  CommandInput
		bot  string
		want string
	}{
		{"stop", CommandInput{Kind: CommandStop, Nonce: "s1"}, bot, KeepGoingOffStop},
		{"stop all's stop", CommandInput{Kind: CommandStop, Nonce: "s1", TogetherID: "stop-all:1"}, bot, KeepGoingOffStopAll},
		{"stop all", CommandInput{Kind: CommandKeepGoing, KeepGoing: &KeepGoingCommand{AllOff: true}}, "", KeepGoingOffStopAll},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSim(t)
			s.entry(t0, prompt("t1u", "Go"))
			s.keepGoing(t0.Add(time.Second), true)
			cmd := c.cmd
			s.feed(Input{At: t0.Add(time.Minute), Kind: InputCommand, BotID: c.bot, Command: &cmd})
			k := s.kg()
			if k.On || k.Off != c.want {
				t.Fatalf("row = %+v", k)
			}
			// The run ends: nothing starts.
			s.entry(t0.Add(2*time.Minute), say("t1s", withReceipt("Done.", "ok", "Done", "")))
			if k := s.kg(); k.Step != nil {
				t.Errorf("step = %+v", k.Step)
			}
		})
	}
}

// TestKeepGoingNudgesARunWithNoProgressOnceThenShowsItStuck.
func TestKeepGoingNudgesARunWithNoProgressOnceThenShowsItStuck(t *testing.T) {
	s := newSim(t)
	s.entry(t0, prompt("t1u", "Long job"))
	s.entry(t0.Add(time.Minute), say("t1s", "Starting."))
	s.keepGoing(t0.Add(2*time.Minute), true)
	k := s.kg()
	if k.WakeAt == nil || !k.WakeAt.Equal(t0.Add(2*time.Minute+KeepGoingStuck)) {
		t.Fatalf("wake = %v, want 30 minutes after it was seen at work", k.WakeAt)
	}
	// Progress moves the deadline.
	s.entry(t0.Add(10*time.Minute), say("t1s2", "Still going."))
	if k := s.kg(); !k.WakeAt.Equal(t0.Add(40 * time.Minute)) {
		t.Fatalf("wake = %v, want 30 minutes after its last entry", k.WakeAt)
	}
	s.tick(t0.Add(40 * time.Minute))
	k = s.kg()
	run := s.runs()[0].ID
	if k.Poke == nil || k.Poke.Kind != StepNudge || k.Poke.State != StepReady || k.Poke.Text != NudgeText || k.NudgedRun != run {
		t.Fatalf("poke = %+v", k.Poke)
	}
	nonce := s.kgSend(t0.Add(41*time.Minute), *k.Poke)
	s.entry(t0.Add(41*time.Minute+time.Second), sentPrompt("n1u", nonce, NudgeText))
	m := s.gbMessage("n1u")
	if m.KeepGoing != StepNudge {
		t.Errorf("message = %+v", m)
	}
	// The run went quiet meanwhile: the nudge opened the next one, and
	// that run is the one it watches now.
	run = m.RunID
	// One nudge a run: no second one at the next deadline; stuck instead.
	k = s.kg()
	if !k.WakeAt.Equal(t0.Add(71 * time.Minute)) {
		t.Fatalf("wake = %v", k.WakeAt)
	}
	s.tick(t0.Add(71 * time.Minute))
	k = s.kg()
	if k.StuckRun != run || !k.StuckSince.Equal(t0.Add(71*time.Minute)) || k.Poke.State != StepSent || len(k.Ready()) != 0 {
		t.Fatalf("stuck = %+v poke %+v", k, k.Poke)
	}
	if k.WakeAt != nil {
		t.Errorf("wake = %v, want nothing more", k.WakeAt)
	}
	// It moves again: no longer stuck.
	s.entry(t0.Add(80*time.Minute), say("t1s3", "Back."))
	if k := s.kg(); k.StuckRun != "" || k.StuckSince != nil {
		t.Errorf("after progress = %+v", k)
	}
}

// TestKeepGoingTellsTheAgentToGoOnPastAnUnansweredQuestion: once, and the
// question stays open.
func TestKeepGoingTellsTheAgentToGoOnPastAnUnansweredQuestion(t *testing.T) {
	s := newSim(t)
	s.keepGoing(t0.Add(-time.Hour), true)
	s.keepGoing(t0.Add(-time.Hour), false) // nothing sent: just a row
	s.keepGoing(t0.Add(-time.Minute), true)
	s.entry(t0, say("t1s1", withReceipt("I need you.", "blocked", "Found duplicates", "Merge the two issues?")))
	q := s.interrupts(KindQuestion)[0]
	k := s.kg()
	if !k.WakeAt.Equal(t0.Add(KeepGoingUnanswered)) {
		t.Fatalf("wake = %v", k.WakeAt)
	}
	evs := s.tick(t0.Add(KeepGoingUnanswered))
	k = s.kg()
	if k.Poke == nil || k.Poke.Kind != StepUnanswered || k.Poke.Text != UnansweredText || k.Poke.InterruptID != q.ID || k.Poke.State != StepReady {
		t.Fatalf("poke = %+v", k.Poke)
	}
	q = s.interrupts(KindQuestion)[0]
	if q.RemindedAt == nil || !q.RemindedAt.Equal(t0.Add(KeepGoingUnanswered)) || q.State != IntOpen {
		t.Fatalf("question = %+v, want open and reminded", q)
	}
	if !hasEvent(evs, EvInterruptUpdated) {
		t.Errorf("events = %v", types(evs))
	}
	nonce := s.kgSend(t0.Add(KeepGoingUnanswered+2*time.Second), *k.Poke)
	s.entry(t0.Add(KeepGoingUnanswered+3*time.Second), sentPrompt("u1", nonce, UnansweredText))
	if q := s.interrupts(KindQuestion)[0]; q.State != IntOpen {
		t.Errorf("question = %+v, want still open: Keep going's words are not the answer", q)
	}
	// Once: nothing more for it.
	s.tick(t0.Add(5 * time.Hour))
	if k := s.kg(); k.Poke.ID != s.kg().Poke.ID || k.Poke.State != StepSent {
		t.Errorf("poke = %+v", k.Poke)
	}
}

// TestKeepGoingNeverTouchesAnApproval: it only reminds the person once, and
// starts nothing while one waits.
func TestKeepGoingNeverTouchesAnApproval(t *testing.T) {
	cases := []struct {
		name  string
		entry map[string]any
	}{
		{"email draft", enginetest.Email("a1", "a@example.com", "Hello", "Hi", "")},
		{"permission", enginetest.Permission("a1", "r1", "rm -rf /tmp/build", "pending")},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := newSim(t)
			s.runDone(t0.Add(-time.Hour), "t0", "ok", "Earlier")
			s.entry(t0, c.entry)
			a := s.interrupts(KindApproval)
			if len(a) != 1 || isQuestion(a[0]) {
				t.Fatalf("approvals = %+v", a)
			}
			s.keepGoing(t0.Add(time.Minute), true)
			k := s.kg()
			if k.Step != nil {
				t.Fatalf("an approval waits: step = %+v", k.Step)
			}
			evs := s.tick(t0.Add(KeepGoingUnanswered))
			k = s.kg()
			if k.Poke != nil {
				t.Fatalf("poke = %+v: nothing goes to the agent about an approval", k.Poke)
			}
			a = s.interrupts(KindApproval)
			if a[0].State != IntOpen || a[0].RemindedAt == nil || a[0].Resolution != "" {
				t.Fatalf("approval = %+v, want open, untouched, reminded once", a[0])
			}
			for _, e := range evs {
				if e.Action != nil || e.Send != nil {
					t.Errorf("event %s acts: %+v", e.Type, e)
				}
			}
			before := a[0]
			s.tick(t0.Add(5 * KeepGoingUnanswered))
			if a := s.interrupts(KindApproval); !a[0].RemindedAt.Equal(*before.RemindedAt) {
				t.Errorf("reminded again: %+v", a[0])
			}
		})
	}
}

// TestKeepGoingQuestionKinds: only an agent's question gets the words.
func TestKeepGoingQuestionKinds(t *testing.T) {
	cases := []struct {
		in   InterruptRow
		want bool
	}{
		{InterruptRow{Kind: KindQuestion}, true},
		{InterruptRow{Kind: KindApproval, ApprovalKind: fact.AskChoice}, true},
		{InterruptRow{Kind: KindApproval, ApprovalKind: fact.AskChoice, Details: []Detail{{Key: "in_app", Value: "yes"}}}, false},
		{InterruptRow{Kind: KindApproval, ApprovalKind: fact.AskPermission}, false},
		{InterruptRow{Kind: KindApproval, ApprovalKind: fact.AskSignIn}, false},
		{InterruptRow{Kind: KindApproval, ApprovalKind: fact.AskSecret}, false},
		{InterruptRow{Kind: KindApproval, ApprovalKind: fact.AskEmailDraft}, false},
		{InterruptRow{Kind: KindApproval, ApprovalKind: fact.AskConnect}, false},
		{InterruptRow{Kind: KindFailedRun}, false},
	}
	for _, c := range cases {
		if got := isQuestion(c.in); got != c.want {
			t.Errorf("isQuestion(%s %s) = %v, want %v", c.in.Kind, c.in.ApprovalKind, got, c.want)
		}
	}
}

// TestKeepGoingAStepThatCannotGoTurnsItOff.
func TestKeepGoingAStepThatCannotGoTurnsItOff(t *testing.T) {
	s := newSim(t)
	s.keepGoing(t0, true)
	step := s.kg().Step
	evs := s.feed(Input{At: t0.Add(time.Second), Kind: InputProvider, BotID: bot,
		KeepGoing: &KeepGoingInput{StepID: step.ID, Why: "testbot is off here: Semper sends nothing."}})
	k := s.kg()
	if k.On || k.Off != KeepGoingOffCannot || k.OffDetail == "" || k.Step.State != StepFailed {
		t.Fatalf("row = %+v step %+v", k, k.Step)
	}
	if got := notes(evs); len(got) != 1 || !strings.HasPrefix(got[0], "Keep going is off: testbot is off") {
		t.Errorf("notes = %q", got)
	}
}

// TestKeepGoingARefusedSendCountsAsAnError, and waits 2 minutes from the
// refusal to go on.
func TestKeepGoingARefusedSendCountsAsAnError(t *testing.T) {
	s := newSim(t)
	s.keepGoing(t0, true)
	nonce := s.kgSend(t0.Add(time.Second), *s.kg().Step)
	s.outbox(t0.Add(2*time.Second), nonce, "rejected")
	k := s.kg()
	if k.Errors != 1 || k.Step.Kind != StepSuggest || k.Step.State != StepPlanned || !k.Step.DueAt.Equal(t0.Add(2*time.Second+KeepGoingSpacing)) {
		t.Fatalf("row = %+v step %+v", k, k.Step)
	}
}

// TestKeepGoingReplaysTheSame: the same inputs give the same rows.
func TestKeepGoingReplaysTheSame(t *testing.T) {
	run := func() []KeepGoingRow {
		s := newSim(t)
		s.entry(t0, prompt("t1u", "Write the post"))
		s.keepGoing(t0.Add(time.Second), true)
		s.entry(t0.Add(time.Minute), say("t1s", withReceipt("Done.", "ok", "Wrote it", "")))
		nonce := s.kgSend(t0.Add(2*time.Minute), *s.kg().Step)
		s.landed(t0.Add(3*time.Minute), "t2", nonce, suggest.Prompt(false), twoTasks)
		return s.m.KeepGoingAll()
	}
	a, b := run(), run()
	if len(a) != 1 || len(b) != 1 || a[0].Step.ID != b[0].Step.ID || a[0].Step.Nonce != b[0].Step.Nonce {
		t.Fatalf("a = %+v\nb = %+v", a, b)
	}
}

func TestNextDayIsThePersonsMidnight(t *testing.T) {
	cases := []struct {
		at   time.Time
		tz   string
		want time.Time
		day  string
	}{
		{time.Date(2026, 11, 13, 3, 0, 0, 0, time.UTC), "America/New_York", time.Date(2026, 11, 13, 5, 0, 0, 0, time.UTC), "2026-11-12"},
		{time.Date(2026, 11, 13, 23, 0, 0, 0, time.UTC), "Asia/Jerusalem", time.Date(2026, 11, 14, 22, 0, 0, 0, time.UTC), "2026-11-14"},
		{time.Date(2026, 11, 13, 23, 0, 0, 0, time.UTC), "UTC", time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC), "2026-11-13"},
		{time.Date(2026, 11, 13, 23, 0, 0, 0, time.UTC), "Nowhere/Else", time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC), "2026-11-13"},
	}
	for _, c := range cases {
		if got := nextDay(c.at, c.tz); !got.Equal(c.want) {
			t.Errorf("nextDay(%v, %s) = %v, want %v", c.at, c.tz, got, c.want)
		}
		if got := localDay(c.at, c.tz); got != c.day {
			t.Errorf("localDay(%v, %s) = %s, want %s", c.at, c.tz, got, c.day)
		}
	}
}

const keepGoingGolden = "../../testdata/golden/engine/keep_going.json"

// keepGoingDay is one morning of Keep going: a run ends, Semper asks for
// tasks and starts the first; a question waits 2 hours and the agent is told
// to go on; the person's Stop turns it off.
func keepGoingDay(t *testing.T) *sim {
	t.Helper()
	s := newSim(t)
	s.feed(Input{At: t0, Kind: InputRoster, Roster: []provider.Bot{{ID: bot, Name: "blog"}}})
	s.entry(t0, prompt("t1u", "Write the post"))
	s.keepGoing(t0.Add(time.Second), true, withCap(3), inZone("Asia/Jerusalem"))
	s.entry(t0.Add(time.Minute), say("t1s", withReceipt("Done.", "ok", "Wrote it", "")))
	nonce := s.kgSend(t0.Add(2*time.Minute), *s.kg().Step)
	s.landed(t0.Add(3*time.Minute), "t2", nonce, suggest.Prompt(false), twoTasks)
	s.entry(t0.Add(3*time.Minute+30*time.Second), say("t2r", withReceipt("Listed.", "ok", "Listed two", "")))
	s.tick(s.kg().Step.DueAt)
	step := *s.kg().Step
	nonce = s.kgSend(step.DueAt.Add(time.Second), step)
	s.landed(t0.Add(5*time.Minute), "t3", nonce, step.Text, withReceipt("Need you.", "blocked", "Half done", "Which title?"))
	s.tick(t0.Add(5*time.Minute + time.Second + KeepGoingUnanswered))
	nonce = s.kgSend(t0.Add(5*time.Minute+5*time.Second+KeepGoingUnanswered), *s.kg().Poke)
	s.entry(t0.Add(5*time.Minute+6*time.Second+KeepGoingUnanswered), sentPrompt("t4u", nonce, UnansweredText))
	s.feed(Input{At: t0.Add(3 * time.Hour), Kind: InputCommand, BotID: bot, Command: &CommandInput{Kind: CommandStop, Nonce: "stop1"}})
	return s
}

// TestGoldenKeepGoing: the morning above, compared with
// testdata/golden/engine/keep_going.json. Run with -update after an
// intended change and read the diff.
func TestGoldenKeepGoing(t *testing.T) {
	got, err := keepGoingDay(t).m.Dump()
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(keepGoingGolden, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(keepGoingGolden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("projections differ from %s; run with -update and read the diff", keepGoingGolden)
		diffLines(t, string(want), string(got))
	}
	k := keepGoingDay(t).kg()
	if k.On || k.Off != KeepGoingOffStop || k.Starts != 2 || k.Poke.Kind != StepUnanswered {
		t.Errorf("end of the morning = %+v", k)
	}
}

// TestKeepGoingOnSQLiteReplayToTheSameRows: the rows read back from SQLite
// are the reducer's, a stale step is refused, and a replay rebuilds them
// byte for byte.
func TestKeepGoingOnSQLiteReplayToTheSameRows(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	*now = t0
	if err := w.RecordRoster(ctx, "testbot", []provider.Bot{{ID: bot, Name: "blog", Raw: json.RawMessage(`{}`)}}); err != nil {
		t.Fatal(err)
	}
	if err := w.RecordPage(ctx, "testbot", bot, page(rawEntry("e0", t0, prompt("e0", "Write the post")))); err != nil {
		t.Fatal(err)
	}
	*now = t0.Add(time.Second)
	k, err := w.RecordKeepGoing(ctx, "testbot", bot, CommandInput{Kind: CommandKeepGoing, KeepGoing: &KeepGoingCommand{On: true, Cap: 4, TimeZone: "Europe/London"}})
	if err != nil || !k.On || k.Cap != 4 || k.TimeZone != "Europe/London" || k.Step != nil {
		t.Fatalf("switch = %+v, %v", k, err)
	}
	*now = t0.Add(time.Minute)
	if err := w.RecordPage(ctx, "testbot", bot, page(rawEntry("e1", t0.Add(time.Minute), say("e1", withReceipt("Done.", "ok", "Done", ""))))); err != nil {
		t.Fatal(err)
	}
	k, ok, err := KeepGoingOf(ctx, db.Reader(), "testbot", bot)
	if err != nil || !ok || k.Step == nil || k.Step.State != StepReady || k.Ended == nil || k.Ended.State != RunSucceeded {
		t.Fatalf("after the run = %+v, %v, %v", k, ok, err)
	}
	step := *k.Step
	stale := CommandInput{Kind: CommandSend, Nonce: "x1", ClientRequestID: "x1", Text: "Go", KeepGoingStep: "kg_none", KeepGoingKind: StepStart}
	if _, err := w.RecordSend(ctx, "testbot", bot, stale); !errors.Is(err, ErrKeepGoingStale) {
		t.Fatalf("a stale step = %v, want ErrKeepGoingStale", err)
	}
	*now = t0.Add(2 * time.Minute)
	send := CommandInput{Kind: CommandSend, Nonce: FireNonce(step.ID), ClientRequestID: step.ID, Text: step.Text, Suggest: true,
		KeepGoingStep: step.ID, KeepGoingKind: step.Kind}
	if _, err := w.RecordSend(ctx, "testbot", bot, send); err != nil {
		t.Fatal(err)
	}
	if _, err := w.RecordSend(ctx, "testbot", bot, CommandInput{Kind: CommandSend, Nonce: "x2", ClientRequestID: "x2", Text: step.Text,
		KeepGoingStep: step.ID, KeepGoingKind: step.Kind}); !errors.Is(err, ErrKeepGoingStale) {
		t.Errorf("the same step twice = %v, want ErrKeepGoingStale", err)
	}
	*now = t0.Add(3 * time.Minute)
	if err := w.RecordPage(ctx, "testbot", bot, page(rawEntry("e2", t0.Add(3*time.Minute), sentPrompt("e2", send.Nonce, step.Text)),
		rawEntry("e3", t0.Add(3*time.Minute+time.Second), say("e3", twoTasks)))); err != nil {
		t.Fatal(err)
	}
	rows, err := KeepGoingRows(ctx, db.Reader())
	if err != nil || len(rows) != 1 || rows[0].Starts != 1 || rows[0].Step.State != StepSent || rows[0].Step.RunID == "" {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	*now = t0.Add(4 * time.Minute)
	if err := w.RecordKeepGoingInput(ctx, "testbot", bot, KeepGoingInput{StepID: "kg_none", Why: "nothing"}); err != nil {
		t.Fatal(err)
	}
	before := dumpSQL(t, db)
	if !bytes.Contains(before, []byte(`"keep_going"`)) {
		t.Fatal("the dump leaves out keep going")
	}
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		t.Error("replay changed the projections")
		diffLines(t, string(before), string(after))
	}
}
