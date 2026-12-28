package ask

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/provider"
)

var update = flag.Bool("update", false, "rewrite golden files")

const golden = "../../testdata/golden/ask/demo.json"

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// TestGoldenAnswersOverANight asks the questions Ask Semper knows and
// compares the answers with testdata/golden/ask. Run with -update after an
// intended change and read the diff.
func TestGoldenAnswersOverANight(t *testing.T) {
	v := demoView(t)
	type qa struct {
		Question string      `json:"question"`
		Answer   LocalAnswer `json:"answer"`
	}
	var got []qa
	for _, text := range []string{
		"what needs me?",
		"what did everyone do overnight?",
		"who is stuck?",
		"who is working now?",
		"what did blog do today",
		"how is Launch team?",
		"which agents missed a deadline this week",
		"did the daily post go out?",
		"what did agents ship today?",
		"anything about OOMKilled?",
		"tell me a joke",
	} {
		q := Parse(text, ContextOf(v, lastVisit))
		a := Answer(q, v)
		got = append(got, qa{text, a})
		if a.Coverage == "" || a.Title == "" {
			t.Errorf("%q: answer without a title or a coverage line: %+v", text, a)
		}
	}
	b, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	b = append(b, '\n')
	if *update {
		must(t, os.MkdirAll(filepath.Dir(golden), 0o755))
		must(t, os.WriteFile(golden, b, 0o644))
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if !bytes.Equal(b, want) {
		t.Errorf("answers differ from %s; run with -update and read the diff", golden)
	}

	// A few things the golden file must hold, whatever else changes.
	byQ := map[string]LocalAnswer{}
	for _, x := range got {
		byQ[x.Question] = x.Answer
	}
	if a := byQ["what needs me?"]; len(a.Rows) == 0 || a.Rows[0].BotKey == "" || a.Rows[0].InterruptID == "" {
		t.Errorf("needs me = %+v", a)
	}
	if a := byQ["who is stuck?"]; !hasRow(a, string(nightProvider)+":standup") || !hasRow(a, string(nightProvider)+":muninn") {
		t.Errorf("stuck = %+v, want standup and muninn", a.Rows)
	}
	if a := byQ["which agents missed a deadline this week"]; !hasText(a, "Team notes: missed (due 08:50).") || !hasText(a, "Daily post: on time") {
		t.Errorf("deadlines = %+v", a.Rows)
	}
	if a := byQ["what did agents ship today?"]; !hasText(a, "OOMKilled triage") {
		t.Errorf("made today = %+v", a.Rows)
	}
	if a := byQ["tell me a joke"]; a.Understood || a.Title != notUnderstood {
		t.Errorf("a joke = %+v", a)
	}
	if a := byQ["what did everyone do overnight?"]; a.Title != "Since you last looked (23:10 yesterday)" || !strings.HasPrefix(a.Coverage, "From 8 agents.") {
		t.Errorf("overnight = %q, %q", a.Title, a.Coverage)
	}
}

func hasRow(a LocalAnswer, bot string) bool {
	for _, r := range a.Rows {
		if r.BotKey == bot {
			return true
		}
	}
	return false
}

func hasText(a LocalAnswer, text string) bool {
	for _, r := range a.Rows {
		if strings.Contains(r.Text, text) {
			return true
		}
	}
	return false
}

func TestTheCoverageLineSaysWhatSemperCannotSee(t *testing.T) {
	down := time.Date(2026, 11, 18, 8, 0, 0, 0, jerusalem)
	closed := func(at time.Time) *time.Time { return &at }
	v := View{
		Now: now, Loc: jerusalem, HistoryFrom: time.Date(2026, 11, 16, 12, 0, 0, 0, jerusalem),
		Bots: []engine.BotRow{{Provider: "claude-duet", BotID: "a", Name: "blog"}, {Provider: "hermes", BotID: "b", Name: "builder"},
			{Provider: "claude-duet", BotID: "g", Name: "team", IsGroup: true}, {Provider: "claude-duet", BotID: "x", Name: "oldie", Gone: true}},
		Runs: []engine.RunRow{
			{ID: "r1", Provider: "claude-duet", BotID: "a", State: engine.RunSucceeded, Source: "receipt", Summary: "Opened a PR", ClosedAt: closed(now.Add(-time.Hour)), LastActivityAt: now.Add(-time.Hour)},
			{ID: "r2", Provider: "hermes", BotID: "b", State: engine.RunSettled, Source: "inferred", Summary: "Looked at the logs", ClosedAt: closed(now.Add(-2 * time.Hour)), LastActivityAt: now.Add(-2 * time.Hour)},
			{ID: "r3", Provider: "hermes", BotID: "b", State: engine.RunSettled, Source: "inferred", ClosedAt: closed(now.Add(-3 * time.Hour)), LastActivityAt: now.Add(-3 * time.Hour)},
		},
		Providers: []Provider{
			{ID: "claude-duet", Name: "Claude Duet", Health: "ok", LastRead: now.Add(-40 * time.Second)},
			{ID: "hermes", Name: "Hermes", Health: "auth_expired", Since: &down},
		},
	}
	a := Answer(Parse("what happened today", Context{Now: now, Loc: jerusalem}), v)
	want := "From 2 agents. 2 runs ended without a report, so Semper only has their first line. Claude Duet read 40 s ago. " +
		"Hermes refused Semper's key since 08:00 today, so what Semper has may be out of date."
	if a.Coverage != want {
		t.Errorf("coverage = %q\nwant       %q", a.Coverage, want)
	}
	if len(a.Rows) != 3 || a.Rows[0].RunID != "r1" || a.Rows[2].Text != "Ended without a report." {
		t.Errorf("rows = %+v", a.Rows)
	}
	// A window older than the history says where it starts.
	if a := Answer(Parse("what happened this week", Context{Now: now, Loc: jerusalem}), v); !strings.HasSuffix(a.Coverage, "Semper has history from 16 Nov.") {
		t.Errorf("coverage = %q", a.Coverage)
	}
	// Sleeping agents are said plainly, with when they fell asleep, and that
	// Semper has not read them since: asleep is not "nothing happened"
	// (DECISIONS 297).
	asleep := time.Date(2026, 11, 18, 8, 30, 0, 0, jerusalem)
	v.Providers = []Provider{{ID: "claude-duet", Name: "Claude Duet", Health: "asleep", Since: &asleep, LastRead: asleep}}
	if a := Answer(Parse("what happened today", Context{Now: now, Loc: jerusalem}), v); !strings.HasSuffix(a.Coverage,
		"Claude Duet's agents are asleep since 08:30 today, so Semper has not read them since. What they did after that shows once one runs or you open one.") {
		t.Errorf("coverage = %q", a.Coverage)
	}
	// With nothing connected, it says so.
	v.Providers = nil
	if a := Answer(Parse("who is stuck", Context{Now: now, Loc: jerusalem}), v); !strings.Contains(a.Coverage, "No provider is connected.") {
		t.Errorf("coverage = %q", a.Coverage)
	}
}

func TestAQuestionSemperDoesNotUnderstandShowsTheRunsThatMatchItsWords(t *testing.T) {
	closed := now.Add(-time.Hour)
	v := View{Now: now, Loc: jerusalem, Bots: []engine.BotRow{{Provider: "claude-duet", BotID: "a", Name: "blog"}},
		Runs: []engine.RunRow{{ID: "r1", Provider: "claude-duet", BotID: "a", State: engine.RunSucceeded, Source: "receipt",
			Summary: "Updated the pricing page copy", ClosedAt: &closed, LastActivityAt: closed}}}
	a := Answer(Parse("pricing page copy please", Context{Now: now, Loc: jerusalem}), v)
	if a.Understood || a.Title != notUnderstood || len(a.Rows) != 1 || a.Rows[0].RunID != "r1" {
		t.Errorf("answer = %+v", a)
	}
}

// TestAnEmptyAnswerSaysWhatSemperHasNotSeen: seen live on 2026-12-15, "No
// runs ended" while Claude Duet was asleep read as "nothing happened". While an
// agent in the question could not be read for part of the window, the empty
// line says only what Semper has seen (DECISIONS 297).
func TestAnEmptyAnswerSaysWhatSemperHasNotSeen(t *testing.T) {
	at := func(h, m int) *time.Time { t := time.Date(2026, 11, 18, h, m, 0, 0, jerusalem); return &t }
	bots := []engine.BotRow{{Provider: "claude-duet", BotID: "a", Name: "blog"}, {Provider: "hermes", BotID: "b", Name: "builder"}}
	for _, tt := range []struct {
		name      string
		question  string
		providers []Provider
		want      string
	}{
		{"read the whole time", "what happened today", []Provider{{ID: "claude-duet", Name: "Claude Duet", Health: "ok", LastRead: now}, {ID: "hermes", Name: "Hermes", Health: "ok", LastRead: now}},
			"No runs ended in this window."},
		{"asleep for part of it", "what happened today", []Provider{{ID: "claude-duet", Name: "Claude Duet", Health: "asleep", Since: at(8, 30)}, {ID: "hermes", Name: "Hermes", Health: "ok", LastRead: now}},
			"No runs ended that Semper has seen."},
		{"not answering", "what happened today", []Provider{{ID: "claude-duet", Name: "Claude Duet", Health: "degraded", Since: at(9, 0)}},
			"No runs ended that Semper has seen."},
		{"asleep, but the question is about another agent", "what did builder do today", []Provider{{ID: "claude-duet", Name: "Claude Duet", Health: "asleep", Since: at(8, 30)}, {ID: "hermes", Name: "Hermes", Health: "ok", LastRead: now}},
			"No runs ended in this window."},
		{"asleep, the question is about that agent", "what did blog do today", []Provider{{ID: "claude-duet", Name: "Claude Duet", Health: "asleep", Since: at(8, 30)}},
			"No runs ended that Semper has seen."},
		{"links too", "what did agents ship today", []Provider{{ID: "claude-duet", Name: "Claude Duet", Health: "asleep", Since: at(8, 30)}},
			"No links that Semper has seen."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v := View{Now: now, Loc: jerusalem, Bots: bots, Providers: tt.providers}
			agents := []Named{{Key: "claude-duet:a", Name: "blog"}, {Key: "hermes:b", Name: "builder"}}
			a := Answer(Parse(tt.question, Context{Now: now, Loc: jerusalem, Agents: agents}), v)
			if len(a.Rows) != 0 || a.Empty != tt.want {
				t.Errorf("%q: rows %d, empty %q; want none and %q", tt.question, len(a.Rows), a.Empty, tt.want)
			}
		})
	}
}

// Semper reads some platforms; agents on others tell it what they did, and
// its own bots run in it. The line says which is which (DECISIONS 365).
func TestTheCoverageLineSaysWhoReports(t *testing.T) {
	bot := func(p provider.ID, id string) engine.BotRow { return engine.BotRow{Provider: p, BotID: id, Name: id} }
	hermes := Provider{ID: "hermes", Name: "Hermes", Health: "ok", LastRead: now.Add(-11 * time.Second)}
	semper := Provider{ID: "semper", Name: "Semper", Health: "ok", LastRead: now.Add(-3 * time.Second), Knows: KnowsAll}
	duet := Provider{ID: "duet", Name: "Claude Duet", Health: "ok", LastRead: now.Add(-3 * time.Second), Knows: KnowsReports}
	muse := Provider{ID: "muse", Name: "Muse", Health: "ok", Knows: KnowsReports}
	own := Provider{ID: "local", Name: "your own bots", Health: "ok", LastRead: now, Knows: KnowsReports}
	late := hermes
	late.LastRead = now.Add(34 * time.Second) // read while a slow model thought
	for _, tc := range []struct {
		name  string
		bots  []engine.BotRow
		provs []Provider
		want  string
	}{
		{"Semper's own bots only", []engine.BotRow{bot("semper", "newsletter")}, []Provider{semper}, "From 1 agent."},
		{"read since the question", []engine.BotRow{bot("hermes", "a")}, []Provider{late}, "From 1 agent. Hermes read just now."},
		{"one that reports", []engine.BotRow{bot("hermes", "a"), bot("duet", "b")}, []Provider{hermes, duet, muse},
			"From 2 agents. Hermes read 11 s ago. Claude Duet reports to Semper: what it leaves out is not here."},
		{"several", []engine.BotRow{bot("duet", "b"), bot("muse", "c"), bot("local", "d"), bot("semper", "e")}, []Provider{semper, duet, muse, own},
			"From 4 agents. Claude Duet, Muse and your own bots report to Semper: what they leave out is not here."},
		{"your own bots only", []engine.BotRow{bot("local", "d")}, []Provider{own}, "From 1 agent. Your own bots report to Semper: what they leave out is not here."},
	} {
		v := View{Now: now, Loc: jerusalem, Bots: tc.bots, Providers: tc.provs}
		if a := Answer(Parse("what happened today", Context{Now: now, Loc: jerusalem}), v); a.Coverage != tc.want {
			t.Errorf("%s: coverage = %q\nwant %q", tc.name, a.Coverage, tc.want)
		}
	}
}
