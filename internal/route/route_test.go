package route

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite golden files")

var (
	now = time.Date(2026, 11, 14, 9, 30, 0, 0, time.UTC) // a Saturday morning
	loc = time.UTC
)

// demo is the demo night's agents (web/src/demo/snapshot.ts), in sidebar order.
func demo() Catalog {
	day := func(d int) time.Time { return now.Add(-time.Duration(d) * 24 * time.Hour) }
	return Catalog{
		Agents: []Agent{
			{Key: "claude:muninn", Name: "muninn", Description: "Watches Linear and GitHub and keeps issues tidy.",
				Runs: []Item{{Text: "Closed 4 stale issues and asked about 2 duplicates", At: day(0)}}},
			{Key: "claude:inbox", Name: "inbox", Description: "Sorts email and drafts replies.",
				Runs: []Item{{Text: "Sorted 31 emails, drafted 3 replies", At: day(1)}}},
			{Key: "claude:triage", Name: "triage", Description: "Checks alerts every hour and files what matters.",
				Routines: []string{"Hourly alert check"}},
			{Key: "claude:research", Name: "research", Description: "Writes a weekly brief on reliability tooling.",
				Runs: []Item{{Text: "Wrote the reliability brief", At: day(6)}}},
			{Key: "claude:blog", Name: "blog", Description: "Drafts posts and opens pull requests on the site.",
				Routines: []string{"Weekly changelog"},
				Runs:     []Item{{Text: "Opened a pull request on the site", At: day(1)}, {Text: "Drafted the changelog for v1.4", At: day(8)}},
				Links:    []Item{{Text: "Changelog draft", URL: "https://github.com/acme/site/pull/88", At: day(1)}}},
			{Key: "claude:standup", Name: "standup", Description: "Posts the team notes in Slack before the 09:00 call.",
				Deadlines: []string{"Team notes"}},
			{Key: "claude:social", Name: "social", Description: "Prepares and publishes posts on the company page.",
				Links: []Item{{Text: "Launch post", URL: "https://www.linkedin.com/feed/update/1", At: day(2)}}},
		},
		Groups: []Group{{ID: "grp_launch", Name: "Launch team"}},
	}
}

func keys(r Result) []string {
	out := []string{}
	for _, s := range r.Suggestions {
		if s.GroupID != "" {
			out = append(out, "group:"+s.GroupID)
		} else {
			out = append(out, s.Key)
		}
	}
	return out
}

func TestSuggest(t *testing.T) {
	for _, tt := range []struct {
		text string
		want []string
	}{
		{"draft the changelog for Friday", []string{"claude:blog", "claude:inbox"}},
		{"update the changelog", []string{"claude:blog"}},
		{"ask blog and triage to check in", []string{"claude:blog", "claude:triage"}},
		{"tell the Launch team the date moved", []string{"group:grp_launch"}},
		{"write the reliability brief again", []string{"claude:research"}},
		{"any alerts worth filing?", []string{"claude:triage"}},
		{"check the alerts", []string{"claude:triage"}},
		{"publish a linkedin post about the launch", []string{"claude:social"}},
		{"open a PR for the site footer", []string{"claude:blog"}},
		{"reply to the email from Dana", []string{"claude:inbox"}},
		{"what is the weather", nil},
		{"", nil},
		{"/ask", nil},
	} {
		got := keys(Suggest(tt.text, demo(), now, loc))
		if !slices.Equal(got, tt.want) && !(len(got) == 0 && len(tt.want) == 0) {
			t.Errorf("%q = %v, want %v", tt.text, got, tt.want)
		}
	}
}

func TestSuggestSaysWhy(t *testing.T) {
	r := Suggest("draft the changelog for Friday", demo(), now, loc)
	if len(r.Suggestions) == 0 || r.Suggestions[0].Key != "claude:blog" {
		t.Fatalf("suggestions = %+v, want blog first", r.Suggestions)
	}
	got := r.Suggestions[0].Reasons
	want := []string{"Its description: Drafts posts and opens pull requests on the site.", "Runs the routine Weekly changelog"}
	if !slices.Equal(got, want) {
		t.Errorf("reasons = %q, want %q", got, want)
	}
	named := Suggest("ask blog to check in", demo(), now, loc).Suggestions
	if len(named) != 1 || named[0].Reasons[0] != "You named blog" {
		t.Errorf("named = %+v", named)
	}
	runs := Suggest("the reliability brief", demo(), now, loc).Suggestions
	if len(runs) != 1 || !slices.Contains(runs[0].Reasons, "On Sunday: Wrote the reliability brief") {
		t.Errorf("runs = %+v", runs)
	}
	if r := Suggest("what is the weather", demo(), now, loc); r.Note != "No clear match. Pick agents yourself." {
		t.Errorf("note = %q", r.Note)
	}
}

func TestSuggestNeverMoreThanThree(t *testing.T) {
	r := Suggest("blog, triage, research, inbox and social: check in", demo(), now, loc)
	if len(r.Suggestions) != 3 || r.Suggestions[0].Key != "claude:blog" || r.Suggestions[2].Key != "claude:research" {
		t.Errorf("suggestions = %v, want the first 3 named", keys(r))
	}
	many := demo()
	for i := range many.Agents {
		many.Agents[i].Description = "Writes posts."
	}
	if r := Suggest("write posts", many, now, loc); len(r.Suggestions) > 3 {
		t.Errorf("suggestions = %v, want at most 3", keys(r))
	}
}

func TestWordsMostAgentsShareCountLess(t *testing.T) {
	c := Catalog{Agents: []Agent{
		{Key: "a:1", Name: "one", Description: "Posts updates for the team."},
		{Key: "a:2", Name: "two", Description: "Posts updates for sales."},
		{Key: "a:3", Name: "three", Description: "Posts updates for support and billing."},
	}}
	// "updates" is in every profile: it alone is below the floor.
	if r := Suggest("send updates", c, now, loc); len(r.Suggestions) != 0 {
		t.Errorf("a shared word alone = %v, want none", keys(r))
	}
	if r := Suggest("billing updates", c, now, loc); !slices.Equal(keys(r), []string{"a:3"}) {
		t.Errorf("billing = %v, want a:3", keys(r))
	}
}

func TestSuggestFloorAndShareOfTheTop(t *testing.T) {
	c := Catalog{Agents: []Agent{
		{Key: "a:1", Name: "one", Description: "Builds the site and deploys the site."},
		{Key: "a:2", Name: "two", Runs: []Item{{Text: "Looked at the site", At: now.Add(-time.Hour)}}},
	}}
	// two has 1 point from one run: under the floor of 3 and under 40% of one's 3.
	if r := Suggest("site", c, now, loc); !slices.Equal(keys(r), []string{"a:1"}) {
		t.Errorf("site = %v, want a:1 only", keys(r))
	}
	// Runs older than 14 days do not count; ones older than 7 count half.
	old := Catalog{Agents: []Agent{{Key: "a:1", Name: "one", Runs: []Item{
		{Text: "site", At: now.Add(-15 * 24 * time.Hour)}, {Text: "site", At: now.Add(-8 * 24 * time.Hour)},
		{Text: "site", At: now.Add(-9 * 24 * time.Hour)}, {Text: "site", At: now.Add(-10 * 24 * time.Hour)},
		{Text: "site", At: now.Add(-11 * 24 * time.Hour)}, {Text: "site", At: now.Add(-12 * 24 * time.Hour)},
	}}}}
	if r := Suggest("site", old, now, loc); len(r.Suggestions) != 0 {
		t.Errorf("five old runs = %v, want under the floor (2.5)", keys(r))
	}
	// Runs with the same summary count once: a routine that says the same each time is one piece of evidence.
	same := Catalog{Agents: []Agent{
		{Key: "a:1", Name: "sweeper", Runs: []Item{{Text: "Sorted email and drafted replies", At: now.Add(-time.Hour)}, {Text: "Sorted email and drafted replies", At: now.Add(-3 * time.Hour)},
			{Text: "sorted email and drafted replies ", At: now.Add(-5 * time.Hour)}, {Text: "Sorted email and drafted replies", At: now.Add(-7 * time.Hour)}}},
		{Key: "a:2", Name: "writer", Description: "Drafts posts."},
	}}
	if r := Suggest("draft a post", same, now, loc); !slices.Equal(keys(r), []string{"a:2"}) {
		t.Errorf("same summaries = %v, want writer only (sweeper has 1 point)", keys(r))
	}
	// Ties keep the name order.
	tie := Catalog{Agents: []Agent{{Key: "a:2", Name: "zed", Routines: []string{"Billing"}}, {Key: "a:1", Name: "abe", Routines: []string{"Billing"}}}}
	if r := Suggest("billing", tie, now, loc); !slices.Equal(keys(r), []string{"a:1", "a:2"}) {
		t.Errorf("tie = %v, want by name", keys(r))
	}
}

func TestANameIsAWholeWord(t *testing.T) {
	c := Catalog{Agents: []Agent{{Key: "a:1", Name: "log"}, {Key: "a:2", Name: "Team notes"}}}
	if r := Suggest("check the blog", c, now, loc); len(r.Suggestions) != 0 {
		t.Errorf("a name inside a word = %v", keys(r))
	}
	if r := Suggest("ask team-notes to post", c, now, loc); !slices.Equal(keys(r), []string{"a:2"}) {
		t.Errorf("a name with a space = %v", keys(r))
	}
}

// TestGoldenSuggestions: what Suggest says for requests over the demo agents,
// compared with testdata/golden/route/demo.json. Run with -update after an
// intended change and read the diff.
func TestGoldenSuggestions(t *testing.T) {
	requests := []string{
		"draft the changelog for Friday",
		"who can post the launch on linkedin?",
		"tell the Launch team the date moved",
		"file the alert from last night",
		"reply to the email from Dana",
		"close the duplicate issues on GitHub",
		"what is the weather",
	}
	type row struct {
		Text   string `json:"text"`
		Result Result `json:"result"`
	}
	var out []row
	for _, q := range requests {
		out = append(out, row{q, Suggest(q, demo(), now, loc)})
	}
	got, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("..", "..", "testdata", "golden", "route", "demo.json")
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("suggestions differ from %s; run with -update and read the diff:\n%s", path, strings.TrimSpace(string(got)))
	}
}
