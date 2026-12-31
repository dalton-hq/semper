package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine/enginetest"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/store"
)

func openDB(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "semper.db"), store.Options{NormalizeVersion: NormalizerVersion})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// sqlWriter runs a writer on SQLite whose clock the test sets before each call.
func sqlWriter(t *testing.T, db *store.DB) (*Writer, *time.Time) {
	t.Helper()
	now := new(time.Time)
	w := NewWriter(WriterOptions{Store: NewSQLStore(db.Writer()), Now: func() time.Time { return *now }})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return w, now
}

func dumpSQL(t *testing.T, db *store.DB) []byte {
	t.Helper()
	m, err := LoadModel(context.Background(), db.Reader())
	if err != nil {
		t.Fatal(err)
	}
	d, err := m.Dump()
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// feedFixtures sends the fixture stream through the writer exactly as
// build() sends it through Reduce.
func feedFixtures(t *testing.T, w *Writer, now *time.Time) {
	t.Helper()
	enginetest.Feed(t, w, now)
}

// TestSQLiteGivesTheGoldenProjections: the fixtures through SQLite, read back,
// match the in-memory golden file byte for byte (T1.4 acceptance).
func TestSQLiteGivesTheGoldenProjections(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	feedFixtures(t, w, now)
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got := dumpSQL(t, db); !bytes.Equal(got, want) {
		os.WriteFile(filepath.Join(t.TempDir(), "sqlite.json"), got, 0o644)
		t.Errorf("SQLite projections differ from %s", golden)
		diffLines(t, string(want), string(got))
	}
}

// TestSQLiteReplayIsByteIdentical: replay on that database rebuilds the same
// projections (T1.4 acceptance), and event seqs keep growing.
func TestSQLiteReplayIsByteIdentical(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	feedFixtures(t, w, now)
	before := dumpSQL(t, db)
	var lastSeq int64
	if err := db.Reader().QueryRow(`SELECT MAX(seq) FROM events`).Scan(&lastSeq); err != nil {
		t.Fatal(err)
	}
	if err := w.Replay(context.Background()); err != nil {
		t.Fatal(err)
	}
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		t.Error("replay changed the projections")
		diffLines(t, string(before), string(after))
	}
	var minSeq int64
	if err := db.Reader().QueryRow(`SELECT MIN(seq) FROM events`).Scan(&minSeq); err != nil {
		t.Fatal(err)
	}
	if minSeq <= lastSeq {
		t.Errorf("events after replay start at seq %d, want above %d", minSeq, lastSeq)
	}
}

func TestSQLiteDedupesEntriesAndKeepsCursors(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = t0
	ctx := context.Background()
	p := page(rawEntry("e1", t0, map[string]any{"role": "note", "text": "x"}))
	for i := 0; i < 2; i++ {
		if err := w.RecordPage(ctx, "testbot", bot, p); err != nil {
			t.Fatal(err)
		}
	}
	var inputs, raws int
	db.Reader().QueryRow(`SELECT COUNT(*) FROM inputs`).Scan(&inputs)
	db.Reader().QueryRow(`SELECT COUNT(*) FROM raw_entries`).Scan(&raws)
	if inputs != 1 || raws != 1 {
		t.Errorf("inputs = %d, raw entries = %d; want 1 and 1", inputs, raws)
	}
	var last string
	var seq int64
	if err := db.Reader().QueryRow(`SELECT last_entry_id, last_seq FROM cursors WHERE provider = 'testbot' AND bot_id = ?`, bot).Scan(&last, &seq); err != nil || last != "e1" || seq != 1 {
		t.Errorf("cursor = %q %d (%v), want e1 1", last, seq, err)
	}
}

// TestSQLiteKeepsWhereAMessageCameFrom: the surface a message came through is
// stored with it (migration 0008) and read back.
func TestSQLiteKeepsWhereAMessageCameFrom(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = t0
	ctx := context.Background()
	raw, _ := json.Marshal(map[string]any{"kind": "message", "id": "m7", "seq": 7,
		"session": map[string]any{"id": "20261115_081500_a1b2c3", "source": "telegram"},
		"message": map[string]any{"id": 7, "role": "user", "content": "morning", "timestamp": float64(t0.UnixMilli()) / 1000}})
	seq := int64(7)
	p := provider.Page{Entries: []provider.RawEntry{{Provider: "hermes", BotID: "hermes-agent", EntryID: "m7", Seq: &seq, JSON: raw}},
		Next: provider.Cursor{LastEntryID: "m7", LastSeq: &seq}}
	if err := w.RecordPage(ctx, "hermes", "hermes-agent", p); err != nil {
		t.Fatal(err)
	}
	m, ok, err := MessageByEntry(ctx, db.Reader(), "hermes", "hermes-agent", "m7")
	if err != nil || !ok || m.Via != "telegram" || m.Text != "morning" {
		t.Errorf("message = %+v %v %v, want via telegram", m, ok, err)
	}
}

// TestSQLiteKeepsWhoWroteAGroupReply: a reply in a group chat keeps its
// author (migration 0011, DECISIONS 124).
func TestSQLiteKeepsWhoWroteAGroupReply(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = t0
	ctx := context.Background()
	raw, _ := json.Marshal(map[string]any{"id": "t2s1", "role": "bot", "seq": 3, "at_ms": t0.UnixMilli(),
		"author": "Writer", "author_id": "bot-w", "text": "On it."})
	seq := int64(3)
	p := provider.Page{Entries: []provider.RawEntry{{Provider: "testbot", BotID: "team", EntryID: "t2s1", Seq: &seq, JSON: raw}},
		Next: provider.Cursor{LastEntryID: "t2s1", LastSeq: &seq}}
	if err := w.RecordPage(ctx, "testbot", "team", p); err != nil {
		t.Fatal(err)
	}
	m, ok, err := MessageByEntry(ctx, db.Reader(), "testbot", "team", "t2s1")
	if err != nil || !ok || m.Author != "Writer" || m.AuthorID != "bot-w" || m.Text != "On it." {
		t.Errorf("message = %+v %v %v, want the author", m, ok, err)
	}
}

func diffLines(t *testing.T, want, got string) {
	t.Helper()
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < len(w) || i < len(g); i++ {
		var a, b string
		if i < len(w) {
			a = w[i]
		}
		if i < len(g) {
			b = g[i]
		}
		if a != b {
			t.Errorf("first difference at line %d:\n want: %s\n  got: %s", i+1, a, b)
			return
		}
	}
}

func TestReadsForThePollerAndTimers(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	feedFixtures(t, w, now)
	ctx := context.Background()

	rosters, _ := enginetest.Load(t)
	for _, r := range rosters {
		cursors, err := Cursors(ctx, db.Reader(), r.Provider)
		if err != nil {
			t.Fatal(err)
		}
		if len(cursors) != len(r.Bots) {
			t.Errorf("%s cursors = %d, want one per agent (%d)", r.Provider, len(cursors), len(r.Bots))
		}
	}

	m, _ := LoadModel(ctx, db.Reader())
	var askBot string
	var askIn provider.ID
	for _, in := range m.interrupts {
		if in.Kind == KindApproval && in.State == IntOpen && in.Provider == "hermes" {
			askBot, askIn = in.BotID, in.Provider
		}
	}
	asks, err := OpenAskEntryIDs(ctx, db.Reader(), askIn, askBot)
	if err != nil || len(asks) == 0 {
		t.Errorf("open asks for %s = %v (%v), want at least one", askBot, asks, err)
	}
	if open, err := HasOpenRun(ctx, db.Reader(), askIn, askBot); err != nil || !open {
		t.Errorf("open run for %s = %v (%v), want true", askBot, open, err)
	}

	runs, err := RunningRuns(ctx, db.Reader())
	if err != nil || len(runs) != 2 {
		t.Errorf("running runs = %d (%v), want the 2 in the golden projections", len(runs), err)
	}
	active, err := ActiveInterruptsAll(ctx, db.Reader())
	if err != nil || len(active) != 8 {
		t.Errorf("active interrupts = %d (%v), want the 5 open asks, the 2 approvals and the question", len(active), err)
	}
}

func TestPollerSinkHandsWorkToTheWriter(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	*now = t0
	var _ interface {
		Roster(context.Context, provider.ID, []provider.Bot, time.Time) error
	} = PollerSink{W: w}
	s := PollerSink{W: w}
	ctx := context.Background()
	if err := s.Roster(ctx, "testbot", []provider.Bot{{ID: bot, Name: "standup"}}, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Page(ctx, "testbot", bot, page(rawEntry("e1", t0, map[string]any{"role": "note", "text": "x"})), t0); err != nil {
		t.Fatal(err)
	}
	if err := s.Health(ctx, "testbot", "degraded", "not answering", t0); err != nil {
		t.Fatal(err)
	}
	var n int
	db.Reader().QueryRow(`SELECT COUNT(*) FROM inputs`).Scan(&n)
	if n != 3 {
		t.Errorf("inputs = %d, want roster, entry and health", n)
	}
}

// Sleeping agents are a provider state the database keeps (migration
// 0017).
func TestSQLiteKeepsAsleep(t *testing.T) {
	db := openDB(t)
	w, _ := sqlWriter(t, db)
	ctx := context.Background()
	if err := w.RecordHealth(ctx, "testbot", "asleep", "asleep"); err != nil {
		t.Fatal(err)
	}
	provs, err := Providers(ctx, db.Reader())
	if err != nil {
		t.Fatal(err)
	}
	if len(provs) != 1 || provs[0].Health != "asleep" || provs[0].Reason != "asleep" {
		t.Errorf("providers = %+v, want testbot asleep", provs)
	}
}

// A provider's own alerts have no bot: on SQLite they are found and cleared
// as in memory (DECISIONS 132; they stayed in the Inbox when the fix missed them,
// because the query asked for bot_id = ” and the rows hold NULL).
func TestSQLiteClearsProviderAlertsWithNoBot(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	open := func() int {
		var n int
		if err := db.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM interrupts WHERE kind = 'provider_down' AND state IN ('open', 'snoozed', 'resolving')`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	at := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)
	for round := range 3 {
		at = at.Add(time.Hour)
		*now = at
		if err := w.RecordHealth(ctx, "testbot", "auth_expired", "the sign-in expired"); err != nil {
			t.Fatal(err)
		}
		*now = at.Add(time.Minute)
		if err := w.RecordHealth(ctx, "testbot", "auth_expired", "refused again"); err != nil {
			t.Fatal(err)
		}
		if n := open(); n != 1 {
			t.Fatalf("round %d: %d open, want 1", round, n)
		}
		*now = at.Add(2 * time.Minute)
		if err := w.RecordHealth(ctx, "testbot", "ok", ""); err != nil {
			t.Fatal(err)
		}
		if n := open(); n != 0 {
			t.Fatalf("round %d: %d still open after the provider answered", round, n)
		}
	}
}
