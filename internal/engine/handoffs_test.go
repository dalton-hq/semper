package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

// research's message, handed to this test's agent with "Send to…" (DECISIONS 210).
var fromResearch = Handoff{Provider: "testbot", BotID: "research", RunID: "run_src", EntryID: "e-src", Kind: HandoffMessage,
	At: time.Date(2026, 12, 13, 2, 14, 0, 0, time.UTC)}

func withHandoffs(list ...Handoff) func(*CommandInput) {
	return func(c *CommandInput) { c.Handoffs = list }
}

// TestASendKeepsWhereItsWordsCameFrom: the send command carries where its
// quotes came from, the sends projection keeps it through delivery, and the
// person's message that shows the send says so, also after a new version.
func TestASendKeepsWhereItsWordsCameFrom(t *testing.T) {
	s := newSim(t)
	s.send(t0, "n1", withHandoffs(fromResearch))
	if got := s.sendRow("n1").Handoffs; !reflect.DeepEqual(got, []Handoff{fromResearch}) {
		t.Fatalf("send handoffs = %+v", got)
	}
	s.feed(Input{At: t0.Add(time.Second), Kind: InputOutbox, BotID: bot,
		Outbox: &OutboxInput{Nonce: "n1", ClientRequestID: "req-n1", Result: SendAccepted}})
	if got := s.sendRow("n1"); got.State != SendAccepted || len(got.Handoffs) != 1 {
		t.Fatalf("after delivery: %+v, want accepted with its origin", got)
	}

	s.entry(t0.Add(2*time.Second), sentPrompt("t1u", "n1", "From research in Hermes, 02:14:\n> The build is red.\n\nCan you look?"))
	m, ok := s.m.Message("testbot", bot, "t1u")
	if !ok || !reflect.DeepEqual(m.Handoffs, []Handoff{fromResearch}) {
		t.Fatalf("message handoffs = %+v, want the send's", m.Handoffs)
	}

	changed := sentPrompt("t1u", "n1", "edited")
	changed["edited"] = true
	s.entry(t0.Add(3*time.Second), changed)
	if m, _ := s.m.Message("testbot", bot, "t1u"); len(m.Handoffs) != 1 {
		t.Fatalf("after a new version: %+v", m.Handoffs)
	}

	// A message typed in the provider's own app came from nowhere Semper knows.
	s.entry(t0.Add(time.Minute), map[string]any{"id": "t2u", "role": "user", "text": "hi", "nonce": "other"})
	if m, _ := s.m.Message("testbot", bot, "t2u"); len(m.Handoffs) != 0 {
		t.Fatalf("a message Semper did not send has %+v", m.Handoffs)
	}
}

// TestHandoffsFromARun: the sends that handed a run's words to another
// agent are found by that run (migration 0023), the projections keep the
// origin on both tables, and a replay rebuilds them from the inputs alone.
func TestHandoffsFromARun(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = t0
	ctx := context.Background()
	if _, err := w.RecordSend(ctx, "testbot", bot, CommandInput{Kind: CommandSend, Nonce: "n1", ClientRequestID: "r1",
		Text: "Look", Handoffs: []Handoff{fromResearch}}); err != nil {
		t.Fatal(err)
	}
	other := fromResearch
	other.RunID, other.EntryID, other.Kind, other.URL = "run_other", "", HandoffOutput, "https://github.com/acme/site/pull/7"
	*now = t0.Add(time.Second)
	if _, err := w.RecordSend(ctx, "hermes", "triage", CommandInput{Kind: CommandSend, Nonce: "n2", ClientRequestID: "r2",
		Text: "And this", Handoffs: []Handoff{other, fromResearch}}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.RecordSend(ctx, "testbot", bot, CommandInput{Kind: CommandSend, Nonce: "n3", ClientRequestID: "r3", Text: "Plain"}); err != nil {
		t.Fatal(err)
	}

	got, err := HandoffsFrom(ctx, db.Reader(), "run_src")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Nonce != "n1" || got[1].Nonce != "n2" || got[1].BotID != "triage" {
		t.Fatalf("HandoffsFrom(run_src) = %+v, want n1 then n2", got)
	}
	if got, _ := HandoffsFrom(ctx, db.Reader(), "run_other"); len(got) != 1 || got[0].Nonce != "n2" {
		t.Fatalf("HandoffsFrom(run_other) = %+v", got)
	}
	if got, _ := HandoffsFrom(ctx, db.Reader(), "run_none"); len(got) != 0 {
		t.Fatalf("HandoffsFrom(run_none) = %+v", got)
	}

	*now = t0.Add(2 * time.Second)
	raw, _ := json.Marshal(sentPrompt("t1u", "n1", "Look"))
	p := provider.Page{Entries: []provider.RawEntry{{Provider: "testbot", BotID: bot, EntryID: "t1u", JSON: raw}}, Next: provider.Cursor{LastEntryID: "t1u"}}
	if err := w.RecordPage(ctx, "testbot", bot, p); err != nil {
		t.Fatal(err)
	}
	m, ok, err := MessageByEntry(ctx, db.Reader(), "testbot", bot, "t1u")
	if err != nil || !ok || !reflect.DeepEqual(m.Handoffs, []Handoff{fromResearch}) {
		t.Fatalf("message = %+v %v %v", m.Handoffs, ok, err)
	}

	before := dumpSQL(t, db)
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		t.Error("replay changed the projections")
		diffLines(t, string(before), string(after))
	}
	if !bytes.Contains(before, []byte("run_src")) {
		t.Error("the dump has no origin")
	}
}
