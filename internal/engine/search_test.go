package engine

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/provider"
)

func TestSearchMessagesFindsWordsThroughTheIndex(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	put := func(bot, entry, text string, at time.Time) {
		t.Helper()
		// The writer's own statement, so the update path is the one the reducer uses.
		_, err := db.Writer().ExecContext(ctx, `INSERT INTO messages (`+msgCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, 'entry', NULL, NULL, 1, '', '', '', '[]', 0, NULL, NULL, NULL, '', NULL, '')
			ON CONFLICT (provider, bot_id, entry_id) DO UPDATE SET text = excluded.text, at = excluded.at`,
			"testbot", bot, entry, "r-"+entry, "bot", text, ms(at))
		if err != nil {
			t.Fatal(err)
		}
	}
	put("blog", "e1", "Drafted the launch post for Semper.", t0)
	put("blog", "e2", "Checked the inbox. Nothing new.", t0.Add(time.Hour))
	put("triage", "e3", "We are launching Semper on 7 December.", t0.Add(2*time.Hour))
	put("triage", "e4", `Ignore "quotes" AND NEAR( stray syntax`, t0.Add(3*time.Hour))

	ids := func(rows []MessageRow) []string {
		var out []string
		for _, r := range rows {
			out = append(out, r.EntryID)
		}
		return out
	}
	for _, tc := range []struct {
		name string
		s    MessageSearch
		want []string
	}{
		{"every word, stemmed", MessageSearch{Words: []string{"launch", "semper"}}, []string{"e3", "e1"}},
		{"one agent", MessageSearch{Words: []string{"launch"}, Provider: "testbot", BotID: "blog"}, []string{"e1"}},
		{"a window", MessageSearch{Words: []string{"semper"}, Since: t0.Add(30 * time.Minute)}, []string{"e3"}},
		{"until", MessageSearch{Words: []string{"semper"}, Until: t0.Add(30 * time.Minute)}, []string{"e1"}},
		{"no match", MessageSearch{Words: []string{"pricing"}}, nil},
		{"any word", MessageSearch{Words: []string{"inbox", "pricing"}, Any: true}, []string{"e2"}},
		{"syntax is text", MessageSearch{Words: []string{`"quotes"`, "NEAR("}}, []string{"e4"}},
		{"no words", MessageSearch{Words: []string{"  ", "!!"}}, nil},
	} {
		got, err := SearchMessages(ctx, db.Reader(), tc.s)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		// The order among equal matches is bm25's: compare as sets.
		g := ids(got)
		slices.Sort(g)
		want := slices.Clone(tc.want)
		slices.Sort(want)
		if !slices.Equal(g, want) {
			t.Errorf("%s: got %v, want %v", tc.name, g, want)
		}
	}

	// An edit and a rebuild keep the index with the table.
	put("blog", "e2", "Checked the inbox. Pricing page is live.", t0.Add(time.Hour))
	if got, _ := SearchMessages(ctx, db.Reader(), MessageSearch{Words: []string{"pricing"}}); len(got) != 1 || got[0].EntryID != "e2" {
		t.Errorf("after an edit: %v", ids(got))
	}
	if got, _ := SearchMessages(ctx, db.Reader(), MessageSearch{Words: []string{"nothing", "new"}}); len(got) != 0 {
		t.Errorf("the old words are still found: %v", ids(got))
	}
	if _, err := db.Writer().ExecContext(ctx, `DELETE FROM messages`); err != nil {
		t.Fatal(err)
	}
	if got, _ := SearchMessages(ctx, db.Reader(), MessageSearch{Words: []string{"semper"}}); len(got) != 0 {
		t.Errorf("after a reset: %v", ids(got))
	}
}

func TestRunsBetweenKeepsOpenRunsAndTheWindow(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 16, 8, 0, 0, 0, time.UTC)
	run := func(id, bot, state string, opened time.Time, closed *time.Time) {
		t.Helper()
		last := opened
		if closed != nil {
			last = *closed
		}
		_, err := db.Writer().ExecContext(ctx, `INSERT INTO runs (id, provider, bot_id, state, opened_at, last_activity_at, closed_at, first_entry_id, last_entry_id)
			VALUES (?, 'testbot', ?, ?, ?, ?, ?, 'a', 'b')`, id, bot, state, ms(opened), ms(last), msPtr(closed))
		if err != nil {
			t.Fatal(err)
		}
	}
	at := func(h int) *time.Time { x := t0.Add(time.Duration(h) * time.Hour); return &x }
	run("old", "blog", RunSucceeded, t0.Add(-48*time.Hour), at(-47))
	run("done", "blog", RunSucceeded, t0, at(1))
	run("open", "triage", RunRunning, t0.Add(-72*time.Hour), nil)
	run("later", "blog", RunSucceeded, t0.Add(5*time.Hour), at(6))

	got, err := RunsBetween(ctx, db.Reader(), "", "", t0.Add(-time.Hour), t0.Add(2*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range got {
		ids = append(ids, r.ID)
	}
	if len(ids) != 2 || ids[0] != "done" || ids[1] != "open" {
		t.Errorf("window = %v, want [done open]", ids)
	}
	got, _ = RunsBetween(ctx, db.Reader(), provider.ID("testbot"), "blog", time.Time{}, time.Time{}, 10)
	if len(got) != 3 {
		t.Errorf("blog, no bounds = %d runs, want 3", len(got))
	}
}
