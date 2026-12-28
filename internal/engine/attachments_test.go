package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

var shot = fact.Attachment{ID: "9f2c0a5b7d3e4f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8", Name: "Screenshot 2026-11-16.png",
	MIME: "image/png", Size: 48213, Width: 1440, Height: 900}

func withFiles(files ...fact.Attachment) func(*CommandInput) {
	return func(c *CommandInput) { c.Attachments = files }
}

// TestASendKeepsItsFilesAndTheMessageShowsThem: the send command carries the
// files by id (DECISIONS 133), the sends projection keeps them through its
// delivery, and the person's message that carries the send's nonce shows them.
func TestASendKeepsItsFilesAndTheMessageShowsThem(t *testing.T) {
	s := newSim(t)
	s.send(t0, "n1", withFiles(shot))
	if got := s.sendRow("n1").Attachments; !reflect.DeepEqual(got, []fact.Attachment{shot}) {
		t.Fatalf("send attachments = %+v", got)
	}
	s.feed(Input{At: t0.Add(time.Second), Kind: InputOutbox, BotID: bot,
		Outbox: &OutboxInput{Nonce: "n1", ClientRequestID: "req-n1", Result: SendAccepted}})
	if got := s.sendRow("n1"); got.State != SendAccepted || len(got.Attachments) != 1 {
		t.Fatalf("after delivery: %+v, want accepted with its file", got)
	}

	s.entry(t0.Add(2*time.Second), sentPrompt("t1u", "n1", "What is wrong here?"))
	m, ok := s.m.Message("testbot", bot, "t1u")
	if !ok || !reflect.DeepEqual(m.Attachments, []fact.Attachment{shot}) {
		t.Fatalf("message attachments = %+v, want the send's", m.Attachments)
	}

	// A new version of the entry keeps them.
	changed := sentPrompt("t1u", "n1", "What is wrong here?")
	changed["edited"] = true
	s.entry(t0.Add(3*time.Second), changed)
	if m, _ := s.m.Message("testbot", bot, "t1u"); len(m.Attachments) != 1 {
		t.Fatalf("after a new version: %+v", m.Attachments)
	}

	// A message typed in the provider's own app carries none.
	s.entry(t0.Add(time.Minute), map[string]any{"id": "t2u", "role": "user", "text": "hi", "nonce": "other"})
	if m, _ := s.m.Message("testbot", bot, "t2u"); len(m.Attachments) != 0 {
		t.Fatalf("a message Semper did not send has %+v", m.Attachments)
	}
}

func TestWithNamesFillsNamesFromTheSameFile(t *testing.T) {
	fromEntry := []fact.Attachment{{ID: shot.ID, MIME: "image/png", Size: shot.Size}, {MIME: "application/pdf"}}
	got := withNames(fromEntry, []fact.Attachment{shot})
	if got[0].Name != shot.Name || got[1].Name != "" || fromEntry[0].Name != "" {
		t.Fatalf("withNames = %+v (input %+v)", got, fromEntry)
	}
}

// TestSQLiteKeepsFilesAndReplayRebuildsThem: both tables store the list
// (migration 0012) and a replay rebuilds it from the inputs alone.
func TestSQLiteKeepsFilesAndReplayRebuildsThem(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = t0
	ctx := context.Background()
	if _, err := w.RecordSend(ctx, "testbot", bot, CommandInput{Kind: CommandSend, Nonce: "n1", ClientRequestID: "r1",
		Text: "Look", Attachments: []fact.Attachment{shot}}); err != nil {
		t.Fatal(err)
	}
	*now = t0.Add(time.Second)
	raw, _ := json.Marshal(sentPrompt("t1u", "n1", "Look"))
	p := provider.Page{Entries: []provider.RawEntry{{Provider: "testbot", BotID: bot, EntryID: "t1u", JSON: raw}}, Next: provider.Cursor{LastEntryID: "t1u"}}
	if err := w.RecordPage(ctx, "testbot", bot, p); err != nil {
		t.Fatal(err)
	}
	m, ok, err := MessageByEntry(ctx, db.Reader(), "testbot", bot, "t1u")
	if err != nil || !ok || !reflect.DeepEqual(m.Attachments, []fact.Attachment{shot}) {
		t.Fatalf("message = %+v %v %v", m.Attachments, ok, err)
	}
	var body []byte
	if err := db.Reader().QueryRow(`SELECT body FROM outbox WHERE nonce = 'n1'`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	var sb SendBody
	if json.Unmarshal(body, &sb) != nil || len(sb.Attachments) != 1 || sb.Attachments[0].ID != shot.ID {
		t.Fatalf("outbox body = %s, want the file by id", body)
	}
	if bytes.Contains(body, []byte("data")) {
		t.Fatalf("outbox body carries bytes: %s", body)
	}
	before := dumpSQL(t, db)
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		t.Error("replay changed the projections")
		diffLines(t, string(before), string(after))
	}
	if !bytes.Contains(before, []byte(shot.ID)) {
		t.Error("the dump has no file id")
	}
}
