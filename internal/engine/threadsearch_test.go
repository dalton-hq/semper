package engine

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
)

// thread fills one store with two agents' runs and messages for the thread
// search tests: blog's report, its messages, and another agent's words.
func threadFixture(t *testing.T) func(ctx context.Context) Queryer {
	t.Helper()
	db := openDB(t)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Writer().ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	run := func(id, bot, source, summary string, opened time.Time, usage string) {
		var u any
		if usage != "" {
			u = usage
		}
		exec(`INSERT INTO runs (id, provider, bot_id, state, source, summary, opened_at, last_activity_at, first_entry_id, last_entry_id, usage)
			VALUES (?, 'claude', ?, 'succeeded', ?, ?, ?, ?, 'a', 'b', ?)`, id, bot, source, summary, ms(opened), ms(opened), u)
	}
	msg := func(bot, entry, runID, role, text string, at time.Time) {
		var run any
		if runID != "" {
			run = runID
		}
		exec(`INSERT INTO messages (provider, bot_id, entry_id, run_id, role, text, at, at_source, input_seq) VALUES ('claude', ?, ?, ?, ?, ?, ?, 'entry', 1)`,
			bot, entry, run, role, text, ms(at))
	}
	day := time.Date(2026, 12, 10, 7, 0, 0, 0, time.UTC)
	run("r1", "blog", "receipt", "Deployed the launch site to staging", day, `{"input":3000,"output":400}`)
	msg("blog", "e1", "r1", "user", "Deploy the launch site.", day)
	msg("blog", "e2", "r1", "bot", "Deploying now. The launch checklist is green.", day.Add(time.Minute))
	// The report came when the run closed, after its messages.
	exec(`UPDATE runs SET closed_at = ?, last_activity_at = ? WHERE id = 'r1'`, ms(day.Add(2*time.Minute)), ms(day.Add(2*time.Minute)))
	run("r2", "blog", "inferred", "Wrote the weekly digest", day.Add(24*time.Hour), `{"input":1000,"output":100,"cache_read":500}`)
	msg("blog", "e3", "r2", "bot", "Wrote the weekly digest.\nIt mentions the deploy.", day.Add(24*time.Hour))
	msg("blog", "e4", "", "system", "A deploy note with no run.", day.Add(25*time.Hour))
	// An official report: its words are both the run's summary and a message (DECISIONS 175).
	run("r3", "blog", "receipt", "Deploy finished", day.Add(48*time.Hour), "")
	msg("blog", "e5", "r3", "bot", "Deploy finished", day.Add(48*time.Hour))
	run("r9", "triage", "receipt", "Deploy of triage", day, `{"input":99}`)
	msg("triage", "e9", "r9", "bot", "Deploy everything.", day)
	return func(context.Context) Queryer { return db.Reader() }
}

func hitText(h ThreadHit) string {
	var b strings.Builder
	for _, p := range h.Parts {
		if p.Match {
			b.WriteString("[" + p.Text + "]")
		} else {
			b.WriteString(p.Text)
		}
	}
	return b.String()
}

// TestSearchThread: one agent's messages and reports, newest first, with the
// words that matched marked, stemmed, the last word as a prefix (DECISIONS 214).
func TestSearchThread(t *testing.T) {
	q := threadFixture(t)(context.Background())
	ctx := context.Background()
	type hit struct{ run, entry, text string }
	for _, tc := range []struct {
		name  string
		query string
		want  []hit
	}{
		{"messages and a report, newest first, one agent", "deploy", []hit{
			{"r3", "e5", "[Deploy] finished"},
			{"r2", "e3", "Wrote the weekly digest.\nIt mentions the [deploy]."},
			{"r1", "", "[Deployed] the launch site to staging"},
			{"r1", "e2", "[Deploying] now. The launch checklist is green."},
			{"r1", "e1", "[Deploy] the launch site."},
		}},
		{"every word must match", "launch green", []hit{{"r1", "e2", "Deploying now. The [launch] checklist is [green]."}}},
		{"the last word is a prefix", "check", []hit{{"r1", "e2", "Deploying now. The launch [checklist] is green."}}},
		{"an inferred summary is not a report", "weekly", []hit{{"r2", "e3", "Wrote the [weekly] digest.\nIt mentions the deploy."}}},
		{"syntax is text", `"deploy" NEAR(`, nil},
		{"nothing to find", "  !! ", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, more, err := SearchThread(ctx, q, "claude", "blog", tc.query, 10)
			if err != nil {
				t.Fatal(err)
			}
			var hits []hit
			for _, h := range got {
				hits = append(hits, hit{h.RunID, h.EntryID, hitText(h)})
			}
			if !reflect.DeepEqual(hits, tc.want) || more {
				t.Errorf("SearchThread(%q) = %q, more %v\nwant %q", tc.query, hits, more, tc.want)
			}
		})
	}
	got, more, err := SearchThread(ctx, q, "claude", "blog", "deploy", 2)
	if err != nil || len(got) != 2 || !more || got[0].EntryID != "e5" {
		t.Errorf("limit 2 = %d hits, more %v, %v", len(got), more, err)
	}
	if got[0].Role != fact.RoleBot || !got[0].At.Equal(time.Date(2026, 12, 12, 7, 0, 0, 0, time.UTC)) {
		t.Errorf("first hit = %+v", got[0])
	}
}

// TestSearchThreadCutsLongText: a long message is cut around its match.
func TestSearchThreadCutsLongText(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	long := strings.Repeat("filler words here ", 40) + "the needle sits here " + strings.Repeat("more filler ", 40)
	if _, err := db.Writer().ExecContext(ctx, `INSERT INTO messages (provider, bot_id, entry_id, run_id, role, text, at, at_source, input_seq)
		VALUES ('claude', 'blog', 'e1', 'r1', 'bot', ?, 1, 'entry', 1)`, long); err != nil {
		t.Fatal(err)
	}
	got, _, err := SearchThread(ctx, db.Reader(), "claude", "blog", "needle", 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("hits = %+v, %v", got, err)
	}
	text := hitText(got[0])
	if !strings.Contains(text, "[needle]") || len([]rune(text)) > 200 || !strings.HasPrefix(text, "…") {
		t.Errorf("snippet = %q", text)
	}
}

// TestAgentTokens sums what one agent's runs used since a time (DECISIONS 217).
func TestAgentTokens(t *testing.T) {
	q := threadFixture(t)(context.Background())
	ctx := context.Background()
	day := time.Date(2026, 12, 10, 7, 0, 0, 0, time.UTC)
	got, runs, err := AgentTokens(ctx, q, "claude", "blog", day)
	if err != nil || runs != 2 || got != (fact.Tokens{Input: 4000, Output: 500, CacheRead: 500}) {
		t.Errorf("since the first run = %+v over %d runs, %v", got, runs, err)
	}
	got, runs, _ = AgentTokens(ctx, q, "claude", "blog", day.Add(time.Hour))
	if runs != 1 || got != (fact.Tokens{Input: 1000, Output: 100, CacheRead: 500}) {
		t.Errorf("since an hour later = %+v over %d runs", got, runs)
	}
	got, runs, _ = AgentTokens(ctx, q, "claude", "nobody", time.Time{})
	if runs != 0 || !got.Zero() {
		t.Errorf("nobody = %+v over %d runs", got, runs)
	}
}
