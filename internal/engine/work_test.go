package engine

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

func claudeText(typ, text string) map[string]any {
	return map[string]any{"type": typ, "content": []any{map[string]any{"type": "text", "text": text}}}
}

func span(input, output int) map[string]any {
	return map[string]any{"type": "span.model_request_end", "model_usage": map[string]any{"input_tokens": input, "output_tokens": output}}
}

// TestToolStepsAreKeptOnTheirMessage: a tool call's step and its result's
// are on their note, in the run, so the thread can fold them (DECISIONS 215).
func TestToolStepsAreKeptOnTheirMessage(t *testing.T) {
	s := newSim(t)
	s.claude(t0, claudeEvent("sevt_1", t0, claudeText("user.message", "Rebuild."), nil))
	use := map[string]any{"type": "agent.tool_use", "name": "bash", "input": map[string]any{"command": "make build"}, "evaluated_permission": "allow"}
	s.claude(t0.Add(time.Second), claudeEvent("sevt_2", t0.Add(time.Second), use, nil))
	result := map[string]any{"type": "agent.tool_result", "tool_use_id": "sevt_2", "is_error": true}
	s.claude(t0.Add(2*time.Second), claudeEvent("sevt_3", t0.Add(2*time.Second), result, map[string]any{"tool": "bash"}))

	call, _ := s.m.Message("claude", "agent_1", "sesn_1:sevt_2")
	if want := []fact.ToolStep{{Tool: "bash", Target: "make build", CallID: "sevt_2"}}; !reflect.DeepEqual(call.Steps, want) || call.RunID == "" {
		t.Errorf("call = %+v, want steps %+v in a run", call, want)
	}
	end, _ := s.m.Message("claude", "agent_1", "sesn_1:sevt_3")
	if want := []fact.ToolStep{{Tool: "bash", CallID: "sevt_2", Result: true, Failed: true}}; !reflect.DeepEqual(end.Steps, want) || end.RunID != call.RunID {
		t.Errorf("result = %+v, want steps %+v in the same run", end, want)
	}
}

// TestTokensAddUpOnTheRun: each model request's usage adds to the open run,
// and is no message (DECISIONS 217). A run the provider reported nothing
// for has no usage, not a zero one.
func TestTokensAddUpOnTheRun(t *testing.T) {
	s := newSim(t)
	s.claude(t0, claudeEvent("sevt_1", t0, claudeText("user.message", "What changed?"), nil))
	s.claude(t0.Add(time.Second), claudeEvent("sevt_2", t0.Add(time.Second), span(3000, 200), nil))
	s.claude(t0.Add(2*time.Second), claudeEvent("sevt_3", t0.Add(2*time.Second), claudeText("agent.message", "Nothing much."), nil))
	ev := s.claude(t0.Add(3*time.Second), claudeEvent("sevt_4", t0.Add(3*time.Second), span(3400, 150), nil))

	runs := s.runs()
	if len(runs) != 1 {
		t.Fatalf("runs = %+v", runs)
	}
	if want := (fact.Tokens{Input: 6400, Output: 350}); runs[0].Usage == nil || *runs[0].Usage != want {
		t.Errorf("usage = %+v, want %+v", runs[0].Usage, want)
	}
	if !hasType(ev, EvRunUpdated) || hasType(ev, EvMessageRecorded) {
		t.Errorf("a usage report gave %v, want a run update and no message", types(ev))
	}
	if _, ok := s.m.Message("claude", "agent_1", "sesn_1:sevt_2"); ok {
		t.Error("a usage report became a message")
	}
	// The run's last activity is its last words, not its last count.
	if !runs[0].LastActivityAt.Equal(t0.Add(2 * time.Second)) {
		t.Errorf("last activity = %v", runs[0].LastActivityAt)
	}

	// No open run: nothing to add to, and nothing breaks.
	s2 := newSim(t)
	if ev := s2.claude(t0, claudeEvent("sevt_9", t0, span(10, 20), nil)); hasType(ev, EvRunOpened) || len(s2.runs()) != 0 {
		t.Errorf("a usage report alone gave %v", types(ev))
	}

	// A provider that reports nothing: no usage.
	s3 := newSim(t)
	s3.entry(t0, prompt("u1", "Hi"))
	s3.entry(t0.Add(time.Minute), say("s1", "Hello."))
	if r := s3.runs(); len(r) != 1 || r[0].Usage != nil {
		t.Errorf("grok bot run usage = %+v", r[0].Usage)
	}
}

// TestARunNamesTheRoutineThatStartedIt: once a routine run links to the
// Semper run its session started, the run says which routine started it, and
// keeps it after the routine's run leaves the provider's short list (DECISIONS 216).
func TestARunNamesTheRoutineThatStartedIt(t *testing.T) {
	routine := func(runs ...provider.RoutineRun) provider.Routine {
		return nightly(provider.RoutineActive, runs...)
	}
	started := provider.RoutineRun{ID: "drun_1", At: t0, State: provider.RunStarted, SessionID: "sesn_1"}
	want := &RunStarter{Kind: StarterRoutine, ID: "depl_01nightly", Name: "Nightly build"}

	// The roster first, then the session's first message.
	s := newSim(t)
	s.feed(Input{At: t0, Kind: InputRoster, Roster: []provider.Bot{{ID: bot, Routines: []provider.Routine{routine(started)}}}})
	s.entry(t0.Add(time.Second), say("sesn_1:evt_1", "Run the nightly build."))
	runs := s.runs()
	if len(runs) != 1 || !reflect.DeepEqual(runs[0].StartedBy, want) {
		t.Fatalf("roster first: started by %+v, want %+v", runs[0].StartedBy, want)
	}

	// The session first, then the roster that names it.
	s = newSim(t)
	s.entry(t0.Add(time.Second), say("sesn_1:evt_1", "Run the nightly build."))
	if r := s.runs(); r[0].StartedBy != nil {
		t.Fatalf("before the roster: started by %+v", r[0].StartedBy)
	}
	s.feed(Input{At: t0, Kind: InputRoster, Roster: []provider.Bot{{ID: bot, Routines: []provider.Routine{routine(started)}}}})
	if r := s.runs(); !reflect.DeepEqual(r[0].StartedBy, want) {
		t.Fatalf("session first: started by %+v, want %+v", r[0].StartedBy, want)
	}

	// The routine's run leaves the list, and the routine is renamed: the run keeps its starter.
	renamed := routine()
	renamed.Name = "Nightly"
	s.feed(Input{At: t0.Add(time.Hour), Kind: InputRoster, Roster: []provider.Bot{{ID: bot, Routines: []provider.Routine{renamed}}}})
	if r := s.runs(); !reflect.DeepEqual(r[0].StartedBy, want) {
		t.Errorf("later: started by %+v, want %+v", r[0].StartedBy, want)
	}

	// A run no routine started names none.
	s.entry(t0.Add(2*time.Hour), prompt("u9", "Hello"))
	if r := s.runs(); len(r) != 2 || r[1].StartedBy != nil {
		t.Errorf("a typed run: started by %+v", r[1].StartedBy)
	}
}

// TestStepsUsageAndStarterSurviveTheStore: the columns migration 0022 adds
// keep what the reducer wrote, live and after a replay.
func TestStepsUsageAndStarterSurviveTheStore(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = t0
	ctx := context.Background()
	r := nightly(provider.RoutineActive, provider.RoutineRun{ID: "drun_1", At: t0, State: provider.RunStarted, SessionID: "sesn_1"})
	if err := w.RecordRoster(ctx, "claude", []provider.Bot{{ID: "agent_1", Name: "Builder", Routines: []provider.Routine{r}}}); err != nil {
		t.Fatal(err)
	}
	entries := []provider.RawEntry{
		claudeRaw(t, claudeEvent("sevt_1", t0, claudeText("user.message", "Run the nightly build."), nil)),
		claudeRaw(t, claudeEvent("sevt_2", t0.Add(time.Second), map[string]any{"type": "agent.tool_use", "name": "bash", "input": map[string]any{"command": "make"}, "evaluated_permission": "allow"}, nil)),
		claudeRaw(t, claudeEvent("sevt_3", t0.Add(2*time.Second), span(100, 50), nil)),
	}
	last := entries[len(entries)-1]
	if err := w.RecordPage(ctx, "claude", "agent_1", provider.Page{Entries: entries, Next: provider.Cursor{LastEntryID: last.EntryID, LastSeq: last.Seq}}); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		runs, _, err := RunsPage(ctx, db.Reader(), "claude", "agent_1", nil, "", 10)
		if err != nil || len(runs) != 1 {
			t.Fatalf("%s: runs = %+v, %v", when, runs, err)
		}
		got := runs[0]
		if got.Usage == nil || *got.Usage != (fact.Tokens{Input: 100, Output: 50}) {
			t.Errorf("%s: usage = %+v", when, got.Usage)
		}
		if got.StartedBy == nil || got.StartedBy.Name != "Nightly build" {
			t.Errorf("%s: started by = %+v", when, got.StartedBy)
		}
		msgs, err := MessagesForRun(ctx, db.Reader(), got.ID)
		if err != nil {
			t.Fatal(err)
		}
		var steps []fact.ToolStep
		for _, m := range msgs {
			steps = append(steps, m.Steps...)
		}
		if want := []fact.ToolStep{{Tool: "bash", Target: "make", CallID: "sevt_2"}}; !reflect.DeepEqual(steps, want) {
			t.Errorf("%s: steps = %+v, want %+v", when, steps, want)
		}
	}
	check("live")
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	check("after a replay")
}

func claudeRaw(t *testing.T, e map[string]any) provider.RawEntry {
	t.Helper()
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	seq := e["seq"].(int64)
	return provider.RawEntry{Provider: "claude", BotID: "agent_1", EntryID: e["id"].(string), Seq: &seq, JSON: b}
}
