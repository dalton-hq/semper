package engine

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"
)

// send feeds a send command for the test bot, as SendPrompt records it.
func (s *sim) send(at time.Time, nonce string, extra ...func(*CommandInput)) []Event {
	s.t.Helper()
	c := &CommandInput{Kind: CommandSend, Nonce: nonce, ClientRequestID: "req-" + nonce, Text: "Check in"}
	for _, f := range extra {
		f(c)
	}
	return s.feed(Input{At: at, Kind: InputCommand, BotID: bot, Command: c})
}

// sentPrompt is the entry a provider records for a send that carries its nonce.
func sentPrompt(id, nonce, text string) map[string]any {
	return map[string]any{"id": id, "role": "user", "text": text, "nonce": nonce}
}

func (s *sim) sendRow(nonce string) SendRow {
	s.t.Helper()
	r, ok := s.m.Send(nonce)
	if !ok {
		s.t.Fatalf("no send %s", nonce)
	}
	return r
}

func TestASendThatOpensARunGivesTheRunItsNonceID(t *testing.T) {
	s := newSim(t)
	s.send(t0, "n1")
	evs := s.entry(t0.Add(2*time.Second), sentPrompt("t1u", "n1", "Check in"))

	runs := s.runs()
	if len(runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(runs))
	}
	want := ID("run", "testbot", bot, "nonce", "n1")
	if runs[0].ID != want {
		t.Errorf("run id = %s, want id(run, provider, bot, nonce, n1) = %s (DECISIONS 034)", runs[0].ID, want)
	}
	if runs[0].Trigger != RunTriggerSent || runs[0].FirstEntryID != "t1u" {
		t.Errorf("run = %+v, want trigger %q and the prompt as its first entry", runs[0], RunTriggerSent)
	}
	if got := s.sendRow("n1"); got.RunID != want {
		t.Errorf("send run = %q, want %q", got.RunID, want)
	}
	var joined *Event
	for i := range evs {
		if evs[i].Type == EvSendJoined {
			joined = &evs[i]
		}
	}
	if joined == nil || joined.Send.RunID != want || joined.Send.ClientRequestID != "req-n1" {
		t.Fatalf("events %v, want send.joined with the run id", types(evs))
	}

	// The agent's answer joins the same run.
	s.entry(t0.Add(time.Minute), say("t1s1", "Nothing new."))
	if r := s.runs(); len(r) != 1 || r[0].MessageCount != 2 {
		t.Errorf("runs = %+v, want the answer in the run the send opened", r)
	}
}

func TestASendIntoAWaitingRunRecordsThatRun(t *testing.T) {
	s := newSim(t)
	s.entry(t0, say("t1s1", withReceipt("I need you.", "blocked", "Found duplicates", "Merge the two issues?")))
	waiting := s.runs()[0]
	s.send(t0.Add(2*time.Hour), "n2")
	s.entry(t0.Add(2*time.Hour+time.Second), sentPrompt("t2u", "n2", "Yes, merge them"))

	runs := s.runs()
	if len(runs) != 1 || runs[0].ID != waiting.ID {
		t.Fatalf("runs = %+v, want the reply in the waiting run", runs)
	}
	if got := s.sendRow("n2"); got.RunID != waiting.ID {
		t.Errorf("send run = %q, want the waiting run %q", got.RunID, waiting.ID)
	}
}

func TestAPromptSemperDidNotSendKeepsItsEntryID(t *testing.T) {
	s := newSim(t)
	s.send(t0, "n-other", func(c *CommandInput) {}) // a send to this bot with another nonce
	s.feed(Input{At: t0, Kind: InputCommand, BotID: "b2", Command: &CommandInput{Kind: CommandSend, Nonce: "n-b2", Text: "x"}})

	s.entry(t0.Add(time.Second), sentPrompt("t1u", "typed-in-grok-bot", "Hello"))
	s.entry(t0.Add(20*time.Minute), sentPrompt("t2u", "n-b2", "Same nonce, other agent"))
	runs := s.runs()
	if len(runs) != 2 {
		t.Fatalf("runs = %d, want 2", len(runs))
	}
	for i, entry := range []string{"t1u", "t2u"} {
		if runs[i].ID != ID("run", "testbot", bot, entry) || runs[i].Trigger != "user" {
			t.Errorf("run %d = %+v, want the entry's id and a user trigger", i, runs[i])
		}
	}
	if r := s.sendRow("n-b2"); r.RunID != "" {
		t.Errorf("another agent's send joined %s", r.RunID)
	}
}

func TestADeliveryResultKeepsTheRunItJoined(t *testing.T) {
	s := newSim(t)
	s.send(t0, "n1", func(c *CommandInput) { c.BatchID, c.GroupID = "b-1", "grp_x" })
	s.entry(t0.Add(time.Second), sentPrompt("t1u", "n1", "Check in"))
	evs := s.feed(Input{At: t0.Add(2 * time.Second), Kind: InputOutbox, BotID: bot,
		Outbox: &OutboxInput{Nonce: "n1", ClientRequestID: "req-n1", Result: SendAccepted}})
	if len(evs) != 1 || evs[0].Type != EvSendAccepted {
		t.Fatalf("events = %v", types(evs))
	}
	got := evs[0].Send
	if got.State != SendAccepted || got.RunID != ID("run", "testbot", bot, "nonce", "n1") || got.BatchID != "b-1" || got.GroupID != "grp_x" ||
		got.Text != "Check in" || !got.At.Equal(t0) {
		t.Errorf("send = %+v, want accepted with its run, batch, group, text and time", got)
	}
}

func TestSendsReplayToTheSameRows(t *testing.T) {
	feed := func() []byte {
		s := newSim(t)
		s.send(t0, "n1", func(c *CommandInput) { c.BatchID = "b-1" })
		s.entry(t0.Add(time.Second), sentPrompt("t1u", "n1", "Check in"))
		s.feed(Input{At: t0.Add(2 * time.Second), Kind: InputOutbox, BotID: bot, Outbox: &OutboxInput{Nonce: "n1", Result: SendAccepted}})
		s.entry(t0.Add(time.Minute), say("t1s1", "Done."))
		d, err := s.m.Dump()
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	one, two := feed(), feed()
	if !bytes.Equal(one, two) {
		t.Error("the same inputs gave different projections")
	}
	if !bytes.Contains(one, []byte(`"sends"`)) {
		t.Error("the dump leaves out sends")
	}
}

func TestABatchTakesAtMostTenSends(t *testing.T) {
	w, _, _ := newWriter(t, func() time.Time { return t0 })
	ctx := context.Background()
	for i := 0; i < MaxBatch; i++ {
		c := CommandInput{Kind: CommandSend, Nonce: fmt.Sprintf("n%d", i), ClientRequestID: fmt.Sprintf("r%d", i), Text: "hi", BatchID: "b-1"}
		if _, err := w.RecordSend(ctx, "testbot", fmt.Sprintf("a%d", i), c); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	c := CommandInput{Kind: CommandSend, Nonce: "n-over", ClientRequestID: "r-over", Text: "hi", BatchID: "b-1"}
	if _, err := w.RecordSend(ctx, "testbot", "a-over", c); !errors.Is(err, ErrBatchFull) {
		t.Errorf("an 11th send = %v, want ErrBatchFull", err)
	}
	// A retry of one already in the batch is the same send, not a new one.
	again := CommandInput{Kind: CommandSend, Nonce: "n-retry", ClientRequestID: "r3", Text: "hi", BatchID: "b-1"}
	if row, err := w.RecordSend(ctx, "testbot", "a3", again); err != nil || row.Nonce != "n3" {
		t.Errorf("retry = %+v, %v; want the first send", row, err)
	}
}

// TestSendsOnSQLiteReplayToTheSameRows: a send, the entry that shows it and
// its delivery, through SQLite: the run takes the nonce's id, the batch reads
// back, and a replay rebuilds the same rows.
func TestSendsOnSQLiteReplayToTheSameRows(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	*now = t0
	c := CommandInput{Kind: CommandSend, Nonce: "n1", ClientRequestID: "r1", Text: "Check in", BatchID: "b-1", GroupID: "grp_x"}
	row, err := w.RecordSend(ctx, "testbot", bot, c)
	if err != nil {
		t.Fatal(err)
	}
	*now = t0.Add(2 * time.Second)
	if err := w.RecordPage(ctx, "testbot", bot, page(rawEntry("e1", t0.Add(time.Second), sentPrompt("", "n1", "Check in")))); err != nil {
		t.Fatal(err)
	}
	row.State = OutboxDone
	if err := w.UpdateOutbox(ctx, row, SendAccepted); err != nil {
		t.Fatal(err)
	}

	b, ok, err := BatchByID(ctx, db.Reader(), "b-1")
	if err != nil || !ok || len(b.Sends) != 1 {
		t.Fatalf("batch = %+v, %v, %v", b, ok, err)
	}
	s := b.Sends[0]
	if s.RunID != ID("run", "testbot", bot, "nonce", "n1") || s.State != SendAccepted || b.GroupID != "grp_x" || b.Text != "Check in" || !b.At.Equal(t0) {
		t.Errorf("batch = %+v, send %+v", b, s)
	}
	recent, err := RecentBatches(ctx, db.Reader(), "grp_x", 20)
	if err != nil || len(recent) != 1 || recent[0].ID != "b-1" {
		t.Errorf("group batches = %+v, %v", recent, err)
	}
	if other, _ := RecentBatches(ctx, db.Reader(), "grp_other", 20); len(other) != 0 {
		t.Errorf("another group's batches = %+v", other)
	}

	before := dumpSQL(t, db)
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		t.Error("replay changed the projections")
		diffLines(t, string(before), string(after))
	}
}

// A history recorded before runs took their nonce's id: a send, a run that
// failed, then a rating and a Dismiss recorded with the ids the run and its
// alert had then, from the prompt's entry. After the rebuild the run has the
// nonce's id, and the rating and the Dismiss still land (DECISIONS 094).
func TestInputsFromBeforeNonceIDsStillLandAfterTheRebuild(t *testing.T) {
	s := newSim(t)
	s.send(t0, "n1")
	s.entry(t0.Add(2*time.Second), sentPrompt("t1u", "n1", "Check in"))
	s.entry(t0.Add(time.Minute), say("t1s1", withReceipt("The deploy broke.", "failed", "Deploy failed", "")))

	oldRun := ID("run", "testbot", bot, "t1u")
	newRun := ID("run", "testbot", bot, "nonce", "n1")
	runs := s.runs()
	if len(runs) != 1 || runs[0].ID != newRun || runs[0].State != RunFailed {
		t.Fatalf("runs = %+v, want one failed run with the nonce's id", runs)
	}
	failed := s.interrupts(KindFailedRun)
	if len(failed) != 1 || failed[0].ID != ID("int", KindFailedRun, oldRun, "t1s1") || failed[0].RunID != newRun {
		t.Fatalf("failed-run alert = %+v, want the id it had before, on the new run", failed)
	}

	s.feed(Input{At: t0.Add(2 * time.Minute), Kind: InputCommand, BotID: bot,
		Command: &CommandInput{Kind: CommandRate, Nonce: "r1", OnRun: oldRun, Rating: "not_good", EntryID: "t1s1"}})
	if got, _ := s.m.Run(newRun); got.Rating != "not_good" {
		t.Errorf("rating = %q, want the old rating on the run's new id", got.Rating)
	}
	s.feed(dismiss(ID("int", KindFailedRun, oldRun, "t1s1"), t0.Add(3*time.Minute), false))
	if in := s.interrupts(KindFailedRun)[0]; in.Active() {
		t.Errorf("alert = %+v, want the old Dismiss to close it", in)
	}

	// A rating that names a run Semper never had, with no message, changes nothing.
	evs := s.feed(Input{At: t0.Add(4 * time.Minute), Kind: InputCommand, BotID: bot,
		Command: &CommandInput{Kind: CommandRate, Nonce: "r2", OnRun: "run_nope", Rating: "good"}})
	if len(evs) != 0 {
		t.Errorf("events = %v, want none", evs)
	}
}

// A database on m1 before this merge, through SQLite: a send that opened a
// run, the run's failure, the m1 verbs (a rating and a Dismiss recorded with
// the old ids, a Stop and a routine action in the outbox). The rebuild that
// serve runs when the stored version is behind (RulesVersion) gives the run
// its nonce's id and keeps everything else: the rating, the closed alert, the
// actions as action rows, and a send row with its run (DECISIONS 090, 094).
func TestAnM1HistoryRebuildsOnceAndComesOutRight(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	*now = t0
	row, err := w.RecordSend(ctx, "testbot", bot, CommandInput{Kind: CommandSend, Nonce: "n1", ClientRequestID: "s1", Text: "Deploy it"})
	if err != nil {
		t.Fatal(err)
	}
	row.State = OutboxDone
	if err := w.UpdateOutbox(ctx, row, SendAccepted); err != nil {
		t.Fatal(err)
	}
	*now = t0.Add(2 * time.Minute)
	if err := w.RecordPage(ctx, "testbot", bot, page(
		rawEntry("t1u", t0.Add(time.Second), sentPrompt("t1u", "n1", "Deploy it")),
		rawEntry("t1s1", t0.Add(time.Minute), say("t1s1", withReceipt("The deploy broke.", "failed", "Deploy failed", ""))),
	)); err != nil {
		t.Fatal(err)
	}
	oldRun := ID("run", "testbot", bot, "t1u")
	newRun := ID("run", "testbot", bot, "nonce", "n1")
	// What m1 recorded, with the ids of its time.
	if _, err := w.RecordAction(ctx, "testbot", bot, CommandInput{Kind: CommandRate, Nonce: "v1", OnRun: oldRun, Rating: "good", EntryID: "t1s1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.RecordAction(ctx, "testbot", bot, CommandInput{Kind: CommandStop, Nonce: "x1", ClientRequestID: "x1", OnRun: oldRun}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.RecordAction(ctx, "testbot", bot, CommandInput{Kind: CommandRoutine, Nonce: "x2", ClientRequestID: "x2", RoutineID: "auto-1",
		RoutineName: "Morning sweep", Action: "run_now"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.RecordLocal(ctx, "testbot", bot, CommandInput{Kind: CommandDismiss, Nonce: "d1", InterruptID: ID("int", KindFailedRun, oldRun, "t1s1")}); err != nil {
		t.Fatal(err)
	}

	check := func(when string) {
		t.Helper()
		run, ok, err := RunByID(ctx, db.Reader(), newRun)
		if err != nil || !ok || run.Rating != "good" || run.Trigger != RunTriggerSent || run.State != RunFailed {
			t.Errorf("%s: run = %+v, %v, %v", when, run, ok, err)
		}
		if ints, _ := ActiveInterruptsAll(ctx, db.Reader()); len(ints) != 0 {
			t.Errorf("%s: open alerts = %+v, want the Dismiss to hold", when, ints)
		}
		var sendRun, actions string
		db.Reader().QueryRow(`SELECT run_id FROM sends WHERE nonce = 'n1'`).Scan(&sendRun)
		db.Reader().QueryRow(`SELECT group_concat(kind, ',') FROM (SELECT kind FROM outbox WHERE nonce IN ('x1', 'x2') ORDER BY nonce)`).Scan(&actions)
		if sendRun != newRun || actions != "action,action" {
			t.Errorf("%s: send run %q, actions %q", when, sendRun, actions)
		}
		if n := countRows(t, db, `SELECT count(*) FROM sends`); n != 1 {
			t.Errorf("%s: sends = %d, want only the send: verbs are actions, not sends", when, n)
		}
	}
	check("live")
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	check("after the rebuild")
}

func countRows(t *testing.T, db interface{ Reader() *sql.DB }, q string) int {
	t.Helper()
	var n int
	if err := db.Reader().QueryRow(q).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}
