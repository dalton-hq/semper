package normalize

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/receipt"
)

var update = flag.Bool("update", false, "rewrite golden files")

const (
	fixtures = "../../../../testdata/fixtures/grokbot-official/calls.jsonl"
	golden   = "../../../../testdata/golden/grokbot-official-normalize/calls.json"
)

var seen = time.Date(2026, 11, 17, 9, 30, 0, 0, time.UTC)

func facts(t *testing.T) map[string]fact.Fact {
	t.Helper()
	out := map[string]fact.Fact{}
	for _, line := range readLines(t, fixtures) {
		f := Entry(json.RawMessage(line), seen)
		out[f.EntryID] = f
	}
	return out
}

func TestCheckIn(t *testing.T) {
	fs := facts(t)
	c := fs["c1"]
	if c.Kind != fact.BotMessage || c.Role != fact.RoleBot || c.Text != "Checked in: Daily post" || c.AtSource != fact.AtEntry ||
		!c.At.Equal(time.UnixMilli(1794729600000).UTC()) || c.Receipt != nil || c.Ask != nil {
		t.Errorf("check-in = %+v", c)
	}
	if c := fs["c2"]; c.Text != "Checked in." {
		t.Errorf("check-in without a title = %q", c.Text)
	}
}

func TestReport(t *testing.T) {
	fs := facts(t)
	tests := []struct {
		id     string
		status receipt.Status // "" when the report has no receipt
		needs  string
	}{
		{"r1", receipt.StatusOK, ""},
		{"r2", receipt.StatusFailed, ""},
		{"r3", receipt.StatusBlocked, "Which repo should the post go to?"},
		{"r4", "", ""},
	}
	for _, tt := range tests {
		f := fs[tt.id]
		if f.Kind != fact.BotMessage || f.Role != fact.RoleBot {
			t.Errorf("%s = %+v", tt.id, f)
			continue
		}
		if tt.status == "" {
			if f.Receipt != nil {
				t.Errorf("%s: a working report closes nothing, got receipt %+v", tt.id, f.Receipt)
			}
			continue
		}
		if f.Receipt == nil || f.Receipt.Status != tt.status || f.Receipt.V != 1 {
			t.Errorf("%s receipt = %+v, want %s", tt.id, f.Receipt, tt.status)
			continue
		}
		if f.Text != f.Receipt.Summary {
			t.Errorf("%s text %q, want the summary %q", tt.id, f.Text, f.Receipt.Summary)
		}
		got := ""
		if f.Receipt.Needs != nil {
			got = *f.Receipt.Needs
		}
		if got != tt.needs {
			t.Errorf("%s needs = %q, want %q", tt.id, got, tt.needs)
		}
	}
	r1 := fs["r1"].Receipt
	if r1.Duty == nil || *r1.Duty != "blog-daily" {
		t.Errorf("deadline = %v, want blog-daily", r1.Duty)
	}
	// Only http(s) links with a host and no user info are kept.
	if len(r1.Artifacts) != 1 || r1.Artifacts[0] != (receipt.Artifact{Kind: "link", URL: "https://github.com/org/site/pull/142", Title: "OOMKilled triage"}) {
		t.Errorf("artifacts = %+v", r1.Artifacts)
	}
	r4 := fs["r4"]
	if len(r4.Links) != 1 || r4.Links[0].URL != "https://docs.example.com/outline" {
		t.Errorf("working links = %+v", r4.Links)
	}
	// A status Semper does not know is kept as words, never guessed.
	if r5 := fs["r5"]; r5.Receipt != nil || r5.Kind != fact.BotMessage || !strings.Contains(r5.Text, "Odd status") {
		t.Errorf("unknown status = %+v", r5)
	}
	if r6 := fs["r6"]; r6.AtSource != fact.AtSeen || !r6.At.Equal(seen) {
		t.Errorf("old clock = %+v", r6)
	}
}

func TestAsk(t *testing.T) {
	fs := facts(t)
	a := fs["a1"]
	if a.Kind != fact.BotMessage || a.Ask == nil {
		t.Fatalf("ask = %+v", a)
	}
	ask := a.Ask
	if ask.Kind != fact.AskChoice || !ask.Open || !ask.Resolvable || !ask.AllowCustom || ask.Title != "Publish the weekly changelog post?" ||
		ask.RequestID != "a1" || len(ask.Options) != 2 || ask.Options[1] != (fact.Option{Label: "Hold until Monday", Value: "Hold until Monday"}) {
		t.Errorf("ask = %+v", ask)
	}
	if len(ask.Details) != 1 || ask.Details[0] != (fact.Detail{Key: "urgency", Value: "high"}) {
		t.Errorf("details = %+v", ask.Details)
	}
	// Untrusted text: control sequences go, markup stays words for the app to show as text.
	a2 := fs["a2"]
	if strings.Contains(a2.Text, "\x1b") || !strings.Contains(a2.Text, "<img src=x") || a2.Ask.Title != a2.Text || len(a2.Ask.Details) != 0 {
		t.Errorf("untrusted ask = %+v", a2)
	}
}

// An agent that also waits for the person in its own app says so with
// in_app (DECISIONS 202); without it an ask is what version 1 made of it.
func TestAskInApp(t *testing.T) {
	at := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	f := Entry(json.RawMessage(`{"kind":"ask","id":"a9","agent":"duet","at_ms":1765616400000,"question":"Send the email to Dana?","in_app":true}`), at)
	if f.Ask == nil || len(f.Ask.Details) != 1 || f.Ask.Details[0] != (fact.Detail{Key: DetailInApp, Value: "yes"}) {
		t.Fatalf("ask = %+v", f.Ask)
	}
	f = Entry(json.RawMessage(`{"kind":"ask","id":"a9","agent":"duet","at_ms":1765616400000,"question":"Send it?","in_app":false}`), at)
	if len(f.Ask.Details) != 0 {
		t.Fatalf("in_app false adds nothing: %+v", f.Ask.Details)
	}
}

// A blocked report that also waits in the agent's own app says so with
// in_app, for the question it raises; any other report ignores it.
func TestBlockedReportInApp(t *testing.T) {
	at := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name, raw string
		want      []fact.Detail
	}{
		{"blocked in the app", `{"kind":"report","id":"r9","agent":"duet","at_ms":1765616400000,"status":"blocked","summary":"Approve the payment in Duet","in_app":true}`,
			[]fact.Detail{{Key: DetailInApp, Value: "yes"}}},
		{"blocked here", `{"kind":"report","id":"r9","agent":"duet","at_ms":1765616400000,"status":"blocked","summary":"Which repo?"}`, nil},
		{"done", `{"kind":"report","id":"r9","agent":"duet","at_ms":1765616400000,"status":"done","summary":"Sent","in_app":true}`, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := Entry(json.RawMessage(tt.raw), at)
			if f.Receipt == nil || !slices.Equal(f.NeedsDetails, tt.want) {
				t.Fatalf("fact = %+v, needs details %+v, want %+v", f, f.NeedsDetails, tt.want)
			}
		})
	}
}

func TestAnswersPickedUp(t *testing.T) {
	fs := facts(t)
	p := fs["p1"]
	if p.Kind != fact.SystemNote || p.Role != fact.RoleSystem || p.Text != "Picked up 2 messages from Semper." ||
		strings.Join(p.Delivered, ",") != "n1:sent,n2:answer" {
		t.Errorf("pickup = %+v", p)
	}
	if p := fs["p2"]; p.Text != "Picked up 1 message from Semper." {
		t.Errorf("one = %q", p.Text)
	}
}

func TestSuggest(t *testing.T) {
	fs := facts(t)
	s := fs["s1"]
	want := []fact.Suggestion{{Title: "Write the launch post", Why: "The draft is half done"}, {Title: "Fix the flaky test"}}
	if s.Kind != fact.SystemNote || s.Role != fact.RoleSystem || s.Text != "Suggested 2 tasks." || !slices.Equal(s.Suggestions, want) {
		t.Errorf("suggest = %+v", s)
	}
	// Text only, never markup run; empty titles left out; at most 5.
	s2 := fs["s2"]
	if len(s2.Suggestions) != MaxTasks || s2.Suggestions[0].Title != "<b>Bold</b> red" || s2.Suggestions[0].Why != "text only" ||
		s2.Suggestions[1].Title != "One" || s2.Text != "Suggested 5 tasks." {
		t.Errorf("suggest with odd tasks = %+v", s2)
	}
	if f := Entry(json.RawMessage(`{"kind":"suggest","id":"s3","tasks":[{"title":"Only"}]}`), seen); f.Text != "Suggested 1 task." {
		t.Errorf("one = %q", f.Text)
	}
	if f := Entry(json.RawMessage(`{"kind":"suggest","id":"s4","tasks":[]}`), seen); f.Text != "Suggested nothing." || len(f.Suggestions) != 0 {
		t.Errorf("none = %+v", f)
	}
}

func TestUnknown(t *testing.T) {
	fs := facts(t)
	if f := fs["x1"]; f.Kind != fact.KindUnknown || f.Role != fact.RoleOther {
		t.Errorf("unknown = %+v", f)
	}
	for _, raw := range []string{``, `null`, `[]`, `{"kind":"report"}`, `{"kind":"ask","question":42}`, `{"kind":"answers","delivered":"x"}`} {
		if f := Entry(json.RawMessage(raw), seen); f.Role == "" {
			t.Errorf("%q = %+v", raw, f)
		}
	}
}

func TestAgentKey(t *testing.T) {
	tests := []struct {
		in, want string
		ok       bool
	}{
		{"blog", "blog", true},
		{"  Blog ", "blog", true},
		{"daily-digest_2", "daily-digest_2", true},
		{"", "", false},
		{"-blog", "", false},
		{"blog post", "", false},
		{"blög", "", false},
		{strings.Repeat("a", 48), strings.Repeat("a", 48), true},
		{strings.Repeat("a", 49), "", false},
	}
	for _, tt := range tests {
		got, err := AgentKey(tt.in)
		if (err == nil) != tt.ok || got != tt.want {
			t.Errorf("AgentKey(%q) = %q, %v; want %q ok=%v", tt.in, got, err, tt.want, tt.ok)
		}
	}
}

func TestCleanURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/org/site/pull/142": "https://github.com/org/site/pull/142",
		" http://example.com/a?b=c ":           "http://example.com/a?b=c",
		"javascript:alert(1)":                  "",
		"https://user:pw@evil.example/x":       "",
		"https:///nohost":                      "",
		"ftp://example.com/f":                  "",
		"https://" + strings.Repeat("a", 2100): "",
	} {
		if got, _ := CleanURL(in); got != want {
			t.Errorf("CleanURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestGolden compares every fixture's fact with testdata/golden. After an
// intended change, run with -update and read the diff.
func TestGolden(t *testing.T) {
	var out bytes.Buffer
	for _, line := range readLines(t, fixtures) {
		b, err := json.MarshalIndent(Entry(json.RawMessage(line), seen), "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		out.Write(b)
		out.WriteByte('\n')
	}
	if *update {
		if err := os.MkdirAll(filepath.Dir(golden), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, out.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if !bytes.Equal(out.Bytes(), want) {
		t.Errorf("facts differ from %s; run with -update and read the diff", golden)
	}
}

func FuzzEntry(f *testing.F) {
	data, _ := os.ReadFile(fixtures)
	for _, line := range bytes.Split(data, []byte("\n")) {
		if len(line) > 0 {
			f.Add(line)
		}
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		if fa := Entry(json.RawMessage(raw), seen); fa.Role == "" {
			t.Errorf("empty role for %q", raw)
		}
	})
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			out = append(out, line)
		}
	}
	return out
}
