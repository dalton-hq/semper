package engine

import (
	"context"
	"testing"
	"time"
)

// Not now and Dismiss (DECISIONS 026): local commands. They change only the
// interrupt in Semper and never answer anything in the provider.

func snooze(id string, at time.Time, d time.Duration) Input {
	return Input{At: at, Kind: InputCommand, BotID: bot, Command: &CommandInput{Kind: CommandSnooze, InterruptID: id, Duration: d}}
}

func dismiss(id string, at time.Time, markMet bool) Input {
	return Input{At: at, Kind: InputCommand, BotID: bot, Command: &CommandInput{Kind: CommandDismiss, InterruptID: id, MarkDutyMet: markMet}}
}

func snoozeEnds(id string, due, at time.Time) Input {
	return Input{At: at, Kind: InputClock, Clock: &ClockInput{Reason: ClockSnooze, InterruptID: id, Due: due}}
}

// noProviderWrite fails when a command produced a send or an answer.
func noProviderWrite(t *testing.T, events []Event) {
	t.Helper()
	for _, e := range events {
		if e.Send != nil || e.Action != nil {
			t.Fatalf("event %s writes to the provider: Not now and Dismiss stay in Semper", e.Type)
		}
	}
}

func openAsk(t *testing.T) (*sim, InterruptRow) {
	t.Helper()
	s := newSim(t)
	s.entry(t0, say("t1s1", "Drafted the post."))
	s.entry(t0.Add(time.Minute), choice("t1s2", "Publish it?"))
	a := s.interrupts(KindApproval)
	if len(a) != 1 || a[0].State != IntOpen {
		t.Fatalf("asks = %+v, want one open", a)
	}
	return s, a[0]
}

func TestNotNowHidesAnAskForAnHourThenItComesBack(t *testing.T) {
	s, ask := openAsk(t)
	at := t0.Add(2 * time.Minute)
	evs := s.feed(snooze(ask.ID, at, time.Hour))
	noProviderWrite(t, evs)
	got := s.interrupts(KindApproval)[0]
	until := at.Add(time.Hour)
	if got.State != IntSnoozed || got.SnoozedUntil == nil || !got.SnoozedUntil.Equal(until) {
		t.Fatalf("after Not now: %s until %v, want snoozed until %v", got.State, got.SnoozedUntil, until)
	}
	if evs[0].Type != EvInterruptSnoozed {
		t.Errorf("first event = %s, want %s", evs[0].Type, EvInterruptSnoozed)
	}
	if h := s.bot().Health; h == HealthNeedsYou {
		t.Errorf("health = %s while the only ask is snoozed", h)
	}
	if r := s.runs()[0]; r.State != RunWaitingHuman {
		t.Errorf("run = %s, want still waiting: the agent still waits in the provider's app", r.State)
	}

	// A timer for another end does nothing.
	if evs := s.feed(snoozeEnds(ask.ID, until.Add(-time.Minute), until)); len(evs) != 0 {
		t.Errorf("a timer for another end gave %v", types(evs))
	}

	// The timer, however late it runs, wakes it at the snooze's end.
	evs = s.feed(snoozeEnds(ask.ID, until, until.Add(5*time.Minute)))
	got = s.interrupts(KindApproval)[0]
	if got.State != IntOpen || got.SnoozedUntil != nil {
		t.Fatalf("after the snooze: %s until %v, want open", got.State, got.SnoozedUntil)
	}
	if evs[0].Type != EvInterruptUpdated || !evs[0].At.Equal(until) {
		t.Errorf("wake event = %s at %v, want %s at %v", evs[0].Type, evs[0].At, EvInterruptUpdated, until)
	}
	if h := s.bot().Health; h != HealthNeedsYou {
		t.Errorf("health = %s, want needs you again", h)
	}
}

func TestNotNowAgainMovesTheEndAndTheOldTimerDoesNothing(t *testing.T) {
	s, ask := openAsk(t)
	first := t0.Add(2 * time.Minute)
	s.feed(snooze(ask.ID, first, time.Hour))
	second := first.Add(30 * time.Minute)
	s.feed(snooze(ask.ID, second, time.Hour))
	if evs := s.feed(snoozeEnds(ask.ID, first.Add(time.Hour), first.Add(time.Hour))); len(evs) != 0 {
		t.Errorf("the first snooze's timer gave %v, want nothing", types(evs))
	}
	if got := s.interrupts(KindApproval)[0]; got.State != IntSnoozed || !got.SnoozedUntil.Equal(second.Add(time.Hour)) {
		t.Errorf("ask = %s until %v, want snoozed until %v", got.State, got.SnoozedUntil, second.Add(time.Hour))
	}
}

func TestASnoozedAskAnsweredInTheProvidersAppIsResolvedAndItsTimerDoesNothing(t *testing.T) {
	s, ask := openAsk(t)
	at := t0.Add(2 * time.Minute)
	s.feed(snooze(ask.ID, at, time.Hour))
	answered := answeredChoice("t1s2", "Publish it?", "Yes")
	s.entrySeen(t0.Add(time.Minute), at.Add(10*time.Minute), answered)
	if got := s.interrupts(KindApproval)[0]; got.State != IntResolved || got.Resolution != "by_provider" {
		t.Fatalf("ask = %+v, want resolved by the provider", got)
	}
	if evs := s.feed(snoozeEnds(ask.ID, at.Add(time.Hour), at.Add(time.Hour))); len(evs) != 0 {
		t.Errorf("the timer of a resolved ask gave %v", types(evs))
	}
}

func TestDismissClearsAnAskInSemperOnly(t *testing.T) {
	s, ask := openAsk(t)
	at := t0.Add(2 * time.Minute)
	evs := s.feed(dismiss(ask.ID, at, false))
	noProviderWrite(t, evs)
	got := s.interrupts(KindApproval)[0]
	if got.State != IntDismissed || got.Resolution != "dismissed" || got.ResolvedAt == nil || !got.ResolvedAt.Equal(at) {
		t.Fatalf("after Dismiss: %+v", got)
	}
	if evs[0].Type != EvInterruptCleared {
		t.Errorf("first event = %s, want %s", evs[0].Type, EvInterruptCleared)
	}
	if h := s.bot().Health; h == HealthNeedsYou {
		t.Errorf("health = %s after the only ask was dismissed", h)
	}
	if r := s.runs()[0]; r.State != RunWaitingHuman {
		t.Errorf("run = %s, want still waiting: Dismiss answers nothing", r.State)
	}

	// Answered later in the provider's app: the run carries on; the ask stays dismissed.
	answered := answeredChoice("t1s2", "Publish it?", "Yes")
	s.entrySeen(t0.Add(time.Minute), at.Add(time.Minute), answered)
	if got := s.interrupts(KindApproval)[0]; got.State != IntDismissed || got.Resolution != "dismissed" {
		t.Errorf("ask = %s %s, want still dismissed", got.State, got.Resolution)
	}
	if r := s.runs()[0]; r.State != RunRunning {
		t.Errorf("run = %s, want running once the provider's app shows the answer", r.State)
	}
}

func TestDismissingAMissedDeadlineCanMarkItMet(t *testing.T) {
	missed := func(s *sim) InterruptRow {
		due := t0.Add(-time.Hour)
		in := InterruptRow{ID: ID("int", "missed", "standup", due.Format(time.RFC3339)), Kind: KindMissedDuty, State: IntOpen,
			Provider: "testbot", BotID: bot, DutyID: "standup", Title: "Team notes", Details: []Detail{}, CreatedAt: t0, DutyDueAt: &due}
		s.m.Apply(Event{Interrupt: &in})
		return in
	}
	tests := []struct {
		name    string
		markMet bool
		want    string
	}{
		{"mark as done", true, "marked_met"},
		{"dismiss", false, "dismissed"},
	}
	for _, tt := range tests {
		s := newSim(t)
		in := missed(s)
		s.feed(dismiss(in.ID, t0.Add(time.Minute), tt.markMet))
		got := s.interrupts(KindMissedDuty)[0]
		if got.State != IntDismissed || got.Resolution != tt.want {
			t.Errorf("%s: %s %s, want dismissed %s", tt.name, got.State, got.Resolution, tt.want)
		}
	}

	// Mark as done is only for missed deadlines: on a question it is a plain dismiss.
	s := newSim(t)
	s.entry(t0, say("t1s1", withReceipt("Stuck", "blocked", "Waiting on a key", "the API key")))
	q := s.interrupts(KindQuestion)[0]
	s.feed(dismiss(q.ID, t0.Add(time.Minute), true))
	if got := s.interrupts(KindQuestion)[0]; got.Resolution != "dismissed" {
		t.Errorf("question = %s, want dismissed", got.Resolution)
	}
}

func TestNotNowAndDismissLeaveAnsweredOrClosedItemsAlone(t *testing.T) {
	s, ask := openAsk(t)
	// An answer on its way.
	s.feed(Input{At: t0.Add(2 * time.Minute), Kind: InputCommand, BotID: bot,
		Command: &CommandInput{Kind: CommandAnswer, Nonce: "n1", InterruptID: ask.ID, Action: "skip"}})
	if evs := s.feed(snooze(ask.ID, t0.Add(3*time.Minute), time.Hour)); len(evs) != 0 {
		t.Errorf("Not now on a resolving ask gave %v", types(evs))
	}
	if evs := s.feed(dismiss(ask.ID, t0.Add(3*time.Minute), false)); len(evs) != 0 {
		t.Errorf("Dismiss on a resolving ask gave %v", types(evs))
	}
	if evs := s.feed(snooze("int_nope", t0.Add(3*time.Minute), time.Hour)); len(evs) != 0 {
		t.Errorf("Not now on an unknown id gave %v", types(evs))
	}

	s2, ask2 := openAsk(t)
	s2.feed(dismiss(ask2.ID, t0.Add(2*time.Minute), false))
	if evs := s2.feed(snooze(ask2.ID, t0.Add(3*time.Minute), time.Hour)); len(evs) != 0 {
		t.Errorf("Not now on a dismissed ask gave %v", types(evs))
	}
	if evs := s2.feed(dismiss(ask2.ID, t0.Add(3*time.Minute), false)); len(evs) != 0 {
		t.Errorf("a second Dismiss gave %v", types(evs))
	}
}

func TestASnoozedItemCanBeDismissed(t *testing.T) {
	s, ask := openAsk(t)
	s.feed(snooze(ask.ID, t0.Add(2*time.Minute), time.Hour))
	s.feed(dismiss(ask.ID, t0.Add(3*time.Minute), false))
	if got := s.interrupts(KindApproval)[0]; got.State != IntDismissed {
		t.Errorf("ask = %s, want dismissed", got.State)
	}
}

func TestLocalCommandsAreInputsAndReplayRebuildsThem(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	*now = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	if err := w.RecordPage(ctx, "testbot", "b1", page(rawEntry("t1s1", *now, choice("t1s1", "Publish it?")))); err != nil {
		t.Fatal(err)
	}
	ints, _ := ActiveInterruptsAll(ctx, db.Reader())
	if len(ints) != 1 {
		t.Fatalf("interrupts = %d, want 1", len(ints))
	}
	id := ints[0].ID

	*now = now.Add(time.Minute)
	in, err := w.RecordLocal(ctx, "testbot", "b1", CommandInput{Kind: CommandSnooze, InterruptID: id, Duration: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	if in.State != IntSnoozed || !in.SnoozedUntil.Equal(now.Add(time.Hour)) {
		t.Fatalf("snoozed = %+v", in)
	}
	*now = now.Add(2 * time.Hour)
	if err := w.RecordClock(ctx, "testbot", ClockInput{Reason: ClockSnooze, InterruptID: id, Due: *in.SnoozedUntil}); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Minute)
	in, err = w.RecordLocal(ctx, "testbot", "b1", CommandInput{Kind: CommandDismiss, InterruptID: id})
	if err != nil {
		t.Fatal(err)
	}
	if in.State != IntDismissed {
		t.Fatalf("dismissed = %+v", in)
	}
	var commands, outbox int
	db.Reader().QueryRow(`SELECT COUNT(*) FROM inputs WHERE kind = 'command'`).Scan(&commands)
	db.Reader().QueryRow(`SELECT COUNT(*) FROM outbox`).Scan(&outbox)
	if commands != 2 || outbox != 0 {
		t.Errorf("command inputs %d, outbox rows %d; want 2 and 0", commands, outbox)
	}

	before := dumpSQL(t, db)
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); string(after) != string(before) {
		diffLines(t, string(before), string(after))
	}
}

func TestRecordLocalRefusesCommandsThatGoOut(t *testing.T) {
	db := openDB(t)
	w, _ := sqlWriter(t, db)
	for _, kind := range []string{CommandSend, CommandAnswer, "unknown"} {
		if _, err := w.RecordLocal(context.Background(), "testbot", "b1", CommandInput{Kind: kind, InterruptID: "int_x"}); err == nil {
			t.Errorf("RecordLocal took a %q command", kind)
		}
	}
}
