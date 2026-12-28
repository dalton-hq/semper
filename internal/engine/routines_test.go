package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

func nightly(state string, runs ...provider.RoutineRun) provider.Routine {
	return provider.Routine{ID: "depl_01nightly", Name: "Nightly build", Schedule: "0 2 * * *", TimeZone: "UTC", State: state,
		Actions: []string{provider.RoutineRunNow, provider.RoutinePause}, Runs: runs}
}

// TestRoutinesAreKeptOnTheBot: a roster's routines are a projection of the
// roster input, so a change in them changes the bot and a replay rebuilds them.
func TestRoutinesAreKeptOnTheBot(t *testing.T) {
	s := newSim(t)
	roster := func(r ...provider.Routine) []Event {
		return s.feed(Input{At: t0, Kind: InputRoster, Provider: "claude", Roster: []provider.Bot{{ID: "agent_1", Name: "Builder", Routines: r}}})
	}
	roster(nightly(provider.RoutineActive))
	b, _ := s.m.Bot("claude", "agent_1")
	if len(b.Routines) != 1 || b.Routines[0].Name != "Nightly build" {
		t.Fatalf("routines = %+v", b.Routines)
	}
	if ev := roster(nightly(provider.RoutineActive)); len(ev) != 0 {
		t.Errorf("the same routines gave %v", types(ev))
	}
	run := provider.RoutineRun{ID: "drun_1", At: t0, State: provider.RunStarted, SessionID: "sesn_1"}
	if ev := roster(nightly(provider.RoutinePaused, run)); fmt.Sprint(types(ev)) != "[bot.changed update.recorded]" {
		t.Errorf("a paused routine with a new run gave %v", types(ev))
	}
	if b, _ := s.m.Bot("claude", "agent_1"); b.Routines[0].State != provider.RoutinePaused || len(b.Routines[0].Runs) != 1 {
		t.Errorf("routines = %+v", b.Routines)
	}
}

// TestARoutineChangeIsAVisibleRosterChange: the writer records a roster when
// its routines changed, even when nothing else did.
func TestARoutineChangeIsAVisibleRosterChange(t *testing.T) {
	w, st, _ := newWriter(t, func() time.Time { return t0 })
	ctx := context.Background()
	bots := []provider.Bot{{ID: "agent_1", Name: "Builder", Routines: []provider.Routine{nightly(provider.RoutineActive)}}}
	for i := 0; i < 2; i++ {
		if err := w.RecordRoster(ctx, "claude", bots); err != nil {
			t.Fatal(err)
		}
	}
	bots[0].Routines = []provider.Routine{nightly(provider.RoutinePaused)}
	if err := w.RecordRoster(ctx, "claude", bots); err != nil {
		t.Fatal(err)
	}
	if n := len(st.Inputs()); n != 2 {
		t.Errorf("roster inputs = %d, want 2", n)
	}
}

// TestRoutinesSurviveTheStoreAndReplay: the bots table keeps routines.
func TestRoutinesSurviveTheStoreAndReplay(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = t0
	ctx := context.Background()
	next := t0.Add(time.Hour)
	r := nightly(provider.RoutineActive, provider.RoutineRun{ID: "drun_1", At: t0, Trigger: "schedule", State: provider.RunStarted, SessionID: "sesn_1"})
	r.NextRunAt = &next
	if err := w.RecordRoster(ctx, "claude", []provider.Bot{{ID: "agent_1", Name: "Builder", Routines: []provider.Routine{r}}}); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		b, ok, err := BotByID(ctx, db.Reader(), "claude", "agent_1")
		if err != nil || !ok || len(b.Routines) != 1 {
			t.Fatalf("%s: bot = %+v, %v, %v", when, b, ok, err)
		}
		got := b.Routines[0]
		if got.Name != "Nightly build" || got.NextRunAt == nil || !got.NextRunAt.Equal(next) || len(got.Runs) != 1 || got.Runs[0].SessionID != "sesn_1" {
			t.Errorf("%s: routine = %+v", when, got)
		}
	}
	check("live")
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	check("after a replay")
}

// TestARoutineActionIsACommandDeliveredByTheOutbox: Run now, Pause and
// Resume are routine verbs queued in the outbox as actions (DECISIONS 089);
// their result is an action event that names the routine and the action, and
// a request id seen before records nothing.
func TestARoutineActionIsACommandDeliveredByTheOutbox(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = t0
	ctx := context.Background()
	var published []Event
	w.opt.Publish = func(es []Event) { published = append(published, es...) }

	c := CommandInput{Kind: CommandRoutine, Nonce: "n1", ClientRequestID: "req-1", RoutineID: "depl_01nightly", Action: provider.RoutineRunNow}
	row, err := w.RecordAction(ctx, "claude", "agent_1", c)
	if err != nil {
		t.Fatal(err)
	}
	var body ActionBody
	_ = json.Unmarshal(row.Body, &body)
	if row.Kind != OutboxAction || row.State != OutboxQueued || body != (ActionBody{Verb: CommandRoutine, RoutineID: "depl_01nightly", Action: provider.RoutineRunNow}) {
		t.Errorf("row = %+v, body %+v", row, body)
	}
	again, err := w.RecordAction(ctx, "claude", "agent_1", CommandInput{Kind: CommandRoutine, Nonce: "n2", ClientRequestID: "req-1",
		RoutineID: "depl_01nightly", Action: provider.RoutineRunNow})
	if err != nil || again.Nonce != "n1" {
		t.Errorf("the same request again = %+v, %v", again, err)
	}
	pending, _ := PendingOutbox(ctx, db.Reader())
	if len(pending) != 1 {
		t.Fatalf("pending = %+v", pending)
	}
	if len(published) != 1 || published[0].Type != EvActionRequested || published[0].Action.RoutineID != "depl_01nightly" ||
		published[0].Action.Action != provider.RoutineRunNow || published[0].Action.InterruptID != "" || published[0].Action.Verb != CommandRoutine {
		t.Fatalf("published = %+v", published)
	}

	row.State, row.LastError = OutboxFailed, "Claude no longer has this deployment"
	if err := w.UpdateOutbox(ctx, row, SendRejected); err != nil {
		t.Fatal(err)
	}
	last := published[len(published)-1]
	if last.Type != EvActionRejected || last.Action.RoutineID != "depl_01nightly" || last.Action.Action != provider.RoutineRunNow ||
		last.Action.Error != "Claude no longer has this deployment" {
		t.Errorf("result event = %+v", last)
	}
	got, ok, err := OutboxByRequestID(ctx, db.Reader(), "req-1")
	if err != nil || !ok || got.Nonce != "n1" || got.Result != SendRejected {
		t.Errorf("the routine action's row = %+v, %v, %v", got, ok, err)
	}
}

// TestARoutineRunLinksToTheRunItsSessionStarted: a routine run names the
// session it made; once Semper read a message of that session, the run links
// to the Semper run it belongs to, whichever came first.
func TestARoutineRunLinksToTheRunItsSessionStarted(t *testing.T) {
	routine := func() provider.Routine {
		return nightly(provider.RoutineActive, provider.RoutineRun{ID: "drun_1", At: t0, State: provider.RunStarted, SessionID: "sesn_1"})
	}
	runOf := func(s *sim) string {
		b := s.bot()
		if len(b.Routines) != 1 || len(b.Routines[0].Runs) != 1 {
			t.Fatalf("routines = %+v", b.Routines)
		}
		return b.Routines[0].Runs[0].RunID
	}

	// The roster first, then the session's first message.
	s := newSim(t)
	s.feed(Input{At: t0, Kind: InputRoster, Roster: []provider.Bot{{ID: bot, Routines: []provider.Routine{routine()}}}})
	if got := runOf(s); got != "" {
		t.Fatalf("run before the session was read = %q", got)
	}
	ev := s.entry(t0.Add(time.Second), say("sesn_1:evt_1", "Run the nightly build."))
	want := ID("run", "testbot", bot, "sesn_1:evt_1")
	if got := runOf(s); got != want {
		t.Errorf("run = %q, want %q", got, want)
	}
	if fmt.Sprint(types(ev)) == "" || !hasType(ev, EvBotChanged) {
		t.Errorf("events = %v, want a bot.changed", types(ev))
	}
	if ev := s.feed(Input{At: t0, Kind: InputRoster, Roster: []provider.Bot{{ID: bot, Routines: []provider.Routine{routine()}}}}); hasType(ev, EvBotChanged) {
		t.Errorf("the same roster again changed the bot: %v", types(ev))
	}
	if got := runOf(s); got != want {
		t.Errorf("after the same roster, run = %q", got)
	}

	// The session first, then the roster that names it.
	s = newSim(t)
	s.entry(t0.Add(time.Second), say("sesn_1:evt_1", "Run the nightly build."))
	s.feed(Input{At: t0, Kind: InputRoster, Roster: []provider.Bot{{ID: bot, Routines: []provider.Routine{routine()}}}})
	if got := runOf(s); got != want {
		t.Errorf("session first: run = %q, want %q", got, want)
	}
}
