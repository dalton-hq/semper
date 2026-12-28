package engine

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// Rows of a provider this version no longer has may still be in a database.
// These are made up, in a shape no normalizer here knows.
func oldRow(id string, seq int64, body string) provider.RawEntry {
	return provider.RawEntry{Provider: RetiredGrokBot, BotID: "b1", EntryID: id, Seq: &seq, JSON: []byte(body)}
}

func oldHistory() []provider.RawEntry {
	return []provider.RawEntry{
		oldRow("e1", 1, `{"id":"e1","when":1794560400000,"role":"user","text":"Write the post"}`),
		oldRow("e2", 2, `{"id":"e2","when":1794560460000,"body":{"content":"Opened https://example.com/pr/1\u001b[31m."}}`),
		oldRow("e3", 3, `{"id":"e3","when":1794560520000,"body":{"card":{"title":"Merge them?","state":"pending","choices":[{"text":"Yes"}]}}}`),
		oldRow("e4", 4, `{"id":"e4","when":"yesterday","n":7}`),
	}
}

func TestTheHistoryOfARetiredProviderIsPlain(t *testing.T) {
	db := openDB(t)
	w, now := sqlWriter(t, db)
	ctx := context.Background()
	*now = time.UnixMilli(1794560400000).UTC()
	if err := w.RecordRoster(ctx, RetiredGrokBot, []provider.Bot{{ID: "b1", Name: "blog", Raw: []byte(`{}`)}}); err != nil {
		t.Fatal(err)
	}
	if err := w.RecordPage(ctx, RetiredGrokBot, "b1", provider.Page{Entries: oldHistory()}); err != nil {
		t.Fatal(err)
	}
	// What an older Semper recorded beside it, and this one no longer knows.
	for _, kind := range []string{"send_mode", "consent", "install_skill"} {
		logInput(t, w, Input{Kind: InputCommand, Provider: RetiredGrokBot, BotID: "b1", Command: &CommandInput{Kind: kind, Nonce: "old-" + kind, Text: "x"}})
	}
	check := func(when string) {
		t.Helper()
		for _, want := range []struct{ id, role, text string }{
			{"e1", fact.RoleUser, "Write the post"}, {"e2", fact.RoleBot, "Opened https://example.com/pr/1."},
			{"e3", fact.RoleBot, "Merge them?"}, {"e4", fact.RoleOther, ""},
		} {
			m, ok, err := MessageByEntry(ctx, db.Reader(), RetiredGrokBot, "b1", want.id)
			if err != nil || !ok || m.Role != want.role || m.Text != want.text {
				t.Errorf("%s, %s = %+v %v %v, want %s %q", when, want.id, m, ok, err, want.role, want.text)
			}
		}
		if open, _ := ActiveInterruptsAll(ctx, db.Reader()); len(open) != 0 {
			t.Errorf("%s: %+v waits: nothing can answer it", when, open)
		}
		if b, ok, _ := BotByID(ctx, db.Reader(), RetiredGrokBot, "b1"); !ok || b.Name != "blog" {
			t.Errorf("%s: agent = %+v %v", when, b, ok)
		}
	}
	check("as read")
	before := dumpSQL(t, db)
	if err := w.Replay(ctx); err != nil {
		t.Fatal(err)
	}
	check("after a replay")
	if after := dumpSQL(t, db); !bytes.Equal(before, after) {
		t.Error("a replay changed the history")
		diffLines(t, string(before), string(after))
	}
}

func TestOnlyTheOldGrokBotIsRetired(t *testing.T) {
	for p := range normalizers {
		if got := Retired(p); got != (p == "grokbot") {
			t.Errorf("Retired(%s) = %v", p, got)
		}
	}
}
