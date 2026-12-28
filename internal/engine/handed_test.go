package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

const duetID provider.ID = "claude-duet"

// pickup feeds one semper_answers call on a connector platform, as the MCP
// server records it.
func (s *sim) pickup(p provider.ID, at time.Time, id string, delivered ...string) []Event {
	s.t.Helper()
	raw, _ := json.Marshal(map[string]any{"kind": "answers", "id": id, "agent": bot, "at_ms": at.UnixMilli(), "delivered": delivered})
	sum := sha256.Sum256(raw)
	return s.feed(Input{At: at, Kind: InputRaw, Provider: p, BotID: bot, Entry: &RawInput{EntryID: id, ContentHash: hex.EncodeToString(sum[:]), JSON: raw}})
}

// TestAHeldMessageSaysWhenItWasHandedOver (DECISIONS 300): the person's
// message to an agent that reports to Semper waits, held, with no handed
// time; Keep going's next task waits the same way, with its mark. The
// agent's pickup hands both over with the pickup's own time, from the input,
// so a replay agrees. A later pickup that names them again changes nothing:
// a message is handed over once.
func TestAHeldMessageSaysWhenItWasHandedOver(t *testing.T) {
	s := newSim(t)
	s.feed(Input{At: t0, Kind: InputCommand, Provider: duetID, BotID: bot, Command: &CommandInput{Kind: CommandSend, Nonce: "n1", ClientRequestID: "req-n1", Text: "Use the photo from Tuesday"}})
	s.delivered(duetID, bot, t0.Add(time.Second), "n1", SendHeld)
	s.feed(Input{At: t0.Add(time.Minute), Kind: InputCommand, Provider: duetID, BotID: bot, Command: &CommandInput{Kind: CommandSend, Nonce: "n2", ClientRequestID: "req-n2",
		Text: "Go ahead with this task: Write the digest", KeepGoingKind: StepStart}})
	s.delivered(duetID, bot, t0.Add(time.Minute+time.Second), "n2", SendHeld)

	for _, id := range []string{"n1:sent", "n2:sent"} {
		m, _ := s.m.Message(duetID, bot, id)
		if !m.Held || !m.HandedAt.IsZero() {
			t.Fatalf("%s while it waits: %+v", id, m)
		}
	}
	if m, _ := s.m.Message(duetID, bot, "n2:sent"); m.KeepGoing != StepStart {
		t.Fatalf("Keep going's task lost its mark: %+v", m)
	}

	// The Mac slept; Claude reaches Semper the next morning.
	at := t0.Add(13 * time.Hour)
	s.pickup(duetID, at, "ans_1", "n1:sent", "n2:sent")
	for _, id := range []string{"n1:sent", "n2:sent"} {
		m, _ := s.m.Message(duetID, bot, id)
		if m.Held || !m.HandedAt.Equal(at) {
			t.Fatalf("%s once picked up: %+v", id, m)
		}
	}
	if m, _ := s.m.Message(duetID, bot, "n2:sent"); m.KeepGoing != StepStart {
		t.Fatalf("handing over lost Keep going's mark: %+v", m)
	}
	s.pickup(duetID, at.Add(time.Hour), "ans_2", "n1:sent")
	if m, _ := s.m.Message(duetID, bot, "n1:sent"); !m.HandedAt.Equal(at) {
		t.Fatalf("a second pickup moved the time: %+v", m)
	}
	if m, _ := s.m.Message(duetID, bot, "ans_1"); m.Text != "Picked up 2 messages from Semper." || !m.At.Equal(at) {
		t.Fatalf("the pickup's own line in the thread: %+v", m)
	}
}

// TestHandedOverSurvivesARestartAndAReplay: on SQLite, a held message
// waits across a restart (a new writer on the same database), is handed
// over once, keeps its time, and a replay rebuilds it byte for byte.
func TestHandedOverSurvivesARestartAndAReplay(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	w, now := sqlWriter(t, db)
	*now = t0
	if _, err := w.RecordSend(ctx, duetID, bot, CommandInput{Kind: CommandSend, Nonce: "n1", ClientRequestID: "req-1", Text: "Use the photo from Tuesday"}); err != nil {
		t.Fatal(err)
	}
	row, ok, err := OutboxByNonce(ctx, db.Reader(), "n1")
	if err != nil || !ok {
		t.Fatalf("outbox row: %v %v", ok, err)
	}
	row.State = OutboxDone
	if err := w.UpdateOutbox(ctx, row, SendHeld); err != nil {
		t.Fatal(err)
	}

	// Semper restarts: a new writer on the same database still holds it.
	w2, now2 := sqlWriter(t, db)
	*now2 = t0.Add(13 * time.Hour)
	held, err := HeldMessages(ctx, db.Reader(), duetID, bot)
	if err != nil || len(held) != 1 || held[0].EntryID != "n1:sent" || !held[0].HandedAt.IsZero() {
		t.Fatalf("held after a restart: %+v %v", held, err)
	}
	at := *now2
	build := func(held []MessageRow) (provider.RawEntry, bool) {
		ids := make([]string, len(held))
		for i, m := range held {
			ids[i] = m.EntryID
		}
		raw, _ := json.Marshal(map[string]any{"kind": "answers", "id": "ans_1", "agent": bot, "at_ms": at.UnixMilli(), "delivered": ids})
		return provider.RawEntry{Provider: duetID, BotID: bot, EntryID: "ans_1", JSON: raw}, true
	}
	got, err := w2.PickUp(ctx, duetID, bot, Taker{}, build)
	if err != nil || len(got) != 1 {
		t.Fatalf("pickup: %+v %v", got, err)
	}
	if again, err := w2.PickUp(ctx, duetID, bot, Taker{}, build); err != nil || len(again) != 0 {
		t.Fatalf("a second pickup: %+v %v", again, err)
	}
	m, ok, err := MessageByEntry(ctx, db.Reader(), duetID, bot, "n1:sent")
	if err != nil || !ok || m.Held || !m.HandedAt.Equal(at.Truncate(time.Millisecond)) {
		t.Fatalf("handed over: %+v %v %v", m, ok, err)
	}
	before := dumpSQL(t, db)
	if !bytes.Contains(before, []byte(`"handed_at"`)) {
		t.Fatal("the dump leaves out handed_at")
	}
	if err := w2.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		t.Error("replay changed the projections")
		diffLines(t, string(before), string(after))
	}
}
