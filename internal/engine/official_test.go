package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// Official mode (DECISIONS 175): an agent that reports to Semper through its
// MCP server. Each tool call is a raw entry of the grokbot-official provider,
// and what Semper sends back is its own record: the person's message, held
// for the agent or delivered by its webhook routine.

const official provider.ID = "grokbot-official"

// call feeds one tool call, as Semper's MCP server records it.
func (s *sim) call(at time.Time, c map[string]any) []Event {
	s.t.Helper()
	c["at_ms"] = at.UnixMilli()
	c["agent"] = bot
	raw, _ := json.Marshal(c)
	sum := sha256.Sum256(raw)
	id, _ := c["id"].(string)
	return s.feed(Input{At: at, Kind: InputRaw, Provider: official, BotID: bot,
		Entry: &RawInput{EntryID: id, ContentHash: hex.EncodeToString(sum[:]), JSON: raw}})
}

func (s *sim) officialRuns() []RunRow {
	var out []RunRow
	for _, r := range s.runs() {
		if r.Provider == official {
			out = append(out, r)
		}
	}
	return out
}

func (s *sim) message(entryID string) MessageRow {
	s.t.Helper()
	m, ok := s.m.Message(official, bot, entryID)
	if !ok {
		s.t.Fatalf("no message %s", entryID)
	}
	return m
}

func TestOfficialCheckInAndReportMakeOneRun(t *testing.T) {
	s := newSim(t)
	s.call(t0, map[string]any{"kind": "checkin", "id": "c1", "run_title": "Daily post"})
	runs := s.officialRuns()
	if len(runs) != 1 || runs[0].State != RunRunning || runs[0].Summary != "Checked in: Daily post" {
		t.Fatalf("after check-in: %+v", runs)
	}
	if b, _ := s.m.Bot(official, bot); b.Health != HealthWorking {
		t.Errorf("health = %s, want working while the run is open", b.Health)
	}
	// 25 minutes later: an official run is not quiet after 10 minutes.
	s.call(t0.Add(25*time.Minute), map[string]any{"kind": "report", "id": "r1", "status": "done", "summary": "Opened the PR",
		"links": []any{map[string]any{"url": "https://github.com/org/site/pull/142", "title": "Post"}}})
	runs = s.officialRuns()
	if len(runs) != 1 || runs[0].State != RunSucceeded || runs[0].Summary != "Opened the PR" || runs[0].Source != "receipt" {
		t.Fatalf("after report: %+v", runs)
	}
	art, ok := s.m.Artifact(ID("art", runs[0].ID, "https://github.com/org/site/pull/142"))
	if !ok || art.Title != "Post" || art.Source != ArtifactFromReceipt {
		t.Errorf("artifact = %+v, %v", art, ok)
	}
}

func TestOfficialQuietCloseIsLonger(t *testing.T) {
	if QuietCloseFor(official) != time.Hour || QuietCloseFor("testbot") != QuietClose {
		t.Fatalf("quiet close: official %s, testbot %s", QuietCloseFor(official), QuietCloseFor("testbot"))
	}
	s := newSim(t)
	s.call(t0, map[string]any{"kind": "checkin", "id": "c1"})
	run := s.officialRuns()[0]
	s.feed(Input{At: t0.Add(time.Hour), Kind: InputClock, Provider: official, BotID: bot, Clock: &ClockInput{Reason: ClockQuiet, RunID: run.ID}})
	got, _ := s.m.Run(run.ID)
	if got.State != RunSettled || !got.ClosedAt.Equal(t0.Add(time.Hour)) {
		t.Errorf("run = %+v, want settled an hour after the check-in", got)
	}
}

func TestOfficialFailedAndBlockedReports(t *testing.T) {
	s := newSim(t)
	s.call(t0, map[string]any{"kind": "report", "id": "r1", "status": "failed", "summary": "The key was refused"})
	if ins := s.interrupts(KindFailedRun); len(ins) != 1 || ins[0].Title != "The key was refused" {
		t.Errorf("failed run = %+v", ins)
	}
	s.call(t0.Add(time.Minute), map[string]any{"kind": "report", "id": "r2", "status": "blocked", "summary": "Which repo?"})
	qs := s.interrupts(KindQuestion)
	if len(qs) != 1 || qs[0].Title != "Which repo?" || qs[0].Provider != official {
		t.Fatalf("question = %+v", qs)
	}
	if r := s.officialRuns(); r[len(r)-1].State != RunWaitingHuman {
		t.Errorf("blocked run = %+v", r[len(r)-1])
	}
}

func TestOfficialAskAnsweredAndHeld(t *testing.T) {
	s := newSim(t)
	s.call(t0, map[string]any{"kind": "checkin", "id": "c1"})
	s.call(t0.Add(time.Minute), map[string]any{"kind": "ask", "id": "a1", "question": "Publish it?", "options": []any{"Publish", "Hold"}})
	asks := s.interrupts(KindApproval)
	if len(asks) != 1 || asks[0].ApprovalKind != "choice" || asks[0].Title != "Publish it?" || !asks[0].Resolvable {
		t.Fatalf("asks = %+v", asks)
	}
	ask := asks[0]
	run := s.officialRuns()[0]
	if run.State != RunWaitingHuman {
		t.Errorf("run = %s, want waiting on the person", run.State)
	}

	s.feed(Input{At: t0.Add(2 * time.Minute), Kind: InputCommand, Provider: official, BotID: bot, Command: &CommandInput{Kind: CommandAnswer,
		Nonce: "n1", ClientRequestID: "req-1", InterruptID: ask.ID, EntryID: "a1", AskKind: "choice", Action: "choose", Values: []string{"Publish"}}})
	evs := s.feed(Input{At: t0.Add(3 * time.Minute), Kind: InputOutbox, Provider: official, BotID: bot, Outbox: &OutboxInput{Kind: CommandAnswer,
		Nonce: "n1", ClientRequestID: "req-1", Result: SendAccepted, InterruptID: ask.ID, Action: "choose", Settles: true, Note: NoteHeld, Text: "Publish"}})

	got, _ := s.m.Interrupt(ask.ID)
	if got.State != IntResolved || got.Resolution != "answered" {
		t.Errorf("ask = %+v, want answered: the answer waits in Semper for the agent", got)
	}
	echo := s.message("n1:answer")
	if echo.Role != "user" || echo.Text != "Publish" || echo.ReplyToID != "a1" || !echo.Held || echo.RunID != run.ID {
		t.Errorf("echo = %+v, want the person's answer, held, in the asking run %s", echo, run.ID)
	}
	if r, _ := s.m.Run(run.ID); r.State != RunSending {
		t.Errorf("run = %s, want one whose answer waits for the agent (DECISIONS 328)", r.State)
	}
	held := s.m.HeldMessages(official, bot)
	if len(held) != 1 || held[0].EntryID != "n1:answer" {
		t.Errorf("held = %+v", held)
	}
	if len(evs) == 0 {
		t.Fatal("no events")
	}

	// The agent picks it up.
	s.call(t0.Add(time.Hour), map[string]any{"kind": "answers", "id": "p1", "delivered": []any{"n1:answer"}})
	if m := s.message("n1:answer"); m.Held {
		t.Errorf("picked up, still held: %+v", m)
	}
	if note := s.message("p1"); note.Role != "system" || note.Text != "Picked up 1 message from Semper." {
		t.Errorf("note = %+v", note)
	}
	if held := s.m.HeldMessages(official, bot); len(held) != 0 {
		t.Errorf("held after pickup = %+v", held)
	}
}

func TestOfficialAnswerByWebhookIsNotHeld(t *testing.T) {
	s := newSim(t)
	s.call(t0, map[string]any{"kind": "ask", "id": "a1", "question": "Which feed first?"})
	ask := s.interrupts(KindApproval)[0]
	s.feed(Input{At: t0.Add(time.Minute), Kind: InputOutbox, Provider: official, BotID: bot, Outbox: &OutboxInput{Kind: CommandAnswer,
		Nonce: "n1", Result: SendAccepted, InterruptID: ask.ID, Action: "custom", Settles: true, Text: "Hacker News"}})
	if m := s.message("n1:answer"); m.Held || m.Text != "Hacker News" {
		t.Errorf("echo = %+v, want delivered, not held", m)
	}
}

func TestOfficialSendHeldThenPickedUp(t *testing.T) {
	s := newSim(t)
	s.call(t0, map[string]any{"kind": "report", "id": "r1", "status": "blocked", "summary": "Which repo?"})
	s.feed(Input{At: t0.Add(time.Minute), Kind: InputCommand, Provider: official, BotID: bot,
		Command: &CommandInput{Kind: CommandSend, Nonce: "n1", ClientRequestID: "req-n1", Text: "Use the site repo"}})
	evs := s.feed(Input{At: t0.Add(2 * time.Minute), Kind: InputOutbox, Provider: official, BotID: bot,
		Outbox: &OutboxInput{Nonce: "n1", ClientRequestID: "req-n1", Result: SendHeld}})
	if !hasType(evs, EvSendHeld) {
		t.Fatalf("events = %v, want send.held", types(evs))
	}
	send, _ := s.m.Send("n1")
	if send.State != SendHeld || send.RunID == "" {
		t.Errorf("send = %+v, want held and joined to its run", send)
	}
	echo := s.message("n1:sent")
	if echo.Role != "user" || echo.Text != "Use the site repo" || !echo.Held || echo.RunID != send.RunID {
		t.Errorf("echo = %+v", echo)
	}
	if qs := s.interrupts(KindQuestion); qs[0].State != IntResolved || qs[0].Resolution != "replied" {
		t.Errorf("question = %+v, want replied", qs[0])
	}

	evs = s.call(t0.Add(time.Hour), map[string]any{"kind": "answers", "id": "p1", "delivered": []any{"n1:sent", "unknown:sent"}})
	if !hasType(evs, EvSendAccepted) {
		t.Errorf("events = %v, want send.accepted once picked up", types(evs))
	}
	if send, _ := s.m.Send("n1"); send.State != SendAccepted {
		t.Errorf("send = %+v, want accepted", send)
	}
	if m := s.message("n1:sent"); m.Held {
		t.Errorf("still held: %+v", m)
	}
}

func TestOfficialSendByWebhookEchoes(t *testing.T) {
	s := newSim(t)
	s.feed(Input{At: t0, Kind: InputCommand, Provider: official, BotID: bot, Command: &CommandInput{Kind: CommandSend, Nonce: "n1", Text: "Go"}})
	s.feed(Input{At: t0.Add(time.Second), Kind: InputOutbox, Provider: official, BotID: bot, Outbox: &OutboxInput{Nonce: "n1", Result: SendAccepted}})
	if m := s.message("n1:sent"); m.Held || m.Text != "Go" || m.Role != "user" {
		t.Errorf("echo = %+v", m)
	}
	runs := s.officialRuns()
	if len(runs) != 1 || runs[0].ID != ID("run", string(official), bot, "nonce", "n1") || runs[0].Trigger != RunTriggerSent {
		t.Errorf("runs = %+v, want the run the send opened", runs)
	}
	// A refused or unclear send says nothing in the thread: nothing went.
	s.feed(Input{At: t0, Kind: InputCommand, Provider: official, BotID: bot, Command: &CommandInput{Kind: CommandSend, Nonce: "n2", Text: "x"}})
	s.feed(Input{At: t0.Add(time.Second), Kind: InputOutbox, Provider: official, BotID: bot, Outbox: &OutboxInput{Nonce: "n2", Result: SendRejected}})
	if _, ok := s.m.Message(official, bot, "n2:sent"); ok {
		t.Error("a refused send was echoed")
	}
}

func TestOtherProvidersDoNotEcho(t *testing.T) {
	s := newSim(t)
	s.send(t0, "n1")
	s.feed(Input{At: t0.Add(time.Second), Kind: InputOutbox, BotID: bot, Outbox: &OutboxInput{Nonce: "n1", Result: SendAccepted}})
	if _, ok := s.m.Message("testbot", bot, "n1:sent"); ok {
		t.Error("The provider's transcript shows the send: Semper must not echo it")
	}
}

func TestWriterPickUpHandsOverHeldMessagesOnce(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = t0
	ctx := context.Background()
	rec := func(c map[string]any) {
		t.Helper()
		c["at_ms"] = now.UnixMilli()
		raw, _ := json.Marshal(c)
		id := c["id"].(string)
		if err := w.RecordPage(ctx, official, bot, provider.Page{Entries: []provider.RawEntry{{Provider: official, BotID: bot, EntryID: id, JSON: raw}}}); err != nil {
			t.Fatal(err)
		}
	}
	rec(map[string]any{"kind": "ask", "id": "a1", "agent": bot, "question": "Publish?"})
	ints, _ := ActiveInterruptsAll(ctx, db.Reader())
	if len(ints) != 1 {
		t.Fatalf("interrupts = %+v", ints)
	}
	row, err := w.RecordAnswer(ctx, official, bot, CommandInput{Kind: CommandAnswer, Nonce: "n1", ClientRequestID: "req-1",
		InterruptID: ints[0].ID, EntryID: "a1", AskKind: "choice", Action: "custom", Text: "Yes, today"})
	if err != nil {
		t.Fatal(err)
	}
	row.State, row.Settles, row.Note = OutboxDone, true, NoteHeld
	if err := w.UpdateOutbox(ctx, row, SendAccepted); err != nil {
		t.Fatal(err)
	}

	build := func(held []MessageRow) (provider.RawEntry, bool) {
		ids := make([]string, len(held))
		for i, m := range held {
			ids[i] = m.EntryID
		}
		raw, _ := json.Marshal(map[string]any{"kind": "answers", "id": "p1", "agent": bot, "at_ms": now.UnixMilli(), "delivered": ids})
		return provider.RawEntry{Provider: official, BotID: bot, EntryID: "p1", JSON: raw}, true
	}
	got, err := w.PickUp(ctx, official, bot, Taker{}, build)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].EntryID != "n1:answer" || got[0].Text != "Yes, today" || got[0].ReplyToID != "a1" {
		t.Fatalf("picked up %+v", got)
	}
	again, err := w.PickUp(ctx, official, bot, Taker{}, build)
	if err != nil || len(again) != 0 {
		t.Errorf("second pickup = %+v, %v; want nothing: it was handed over", again, err)
	}
	// Replay rebuilds the same: nothing held, the answer in the thread.
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	held, err := HeldMessages(ctx, db.Reader(), official, bot)
	if err != nil || len(held) != 0 {
		t.Errorf("held after replay = %+v, %v", held, err)
	}
	if m, ok, _ := MessageByEntry(ctx, db.Reader(), official, bot, "n1:answer"); !ok || m.Held || m.Text != "Yes, today" {
		t.Errorf("answer after replay = %+v, %v", m, ok)
	}
}
