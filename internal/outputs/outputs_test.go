package outputs

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dalton-hq/semper/internal/engine"
)

var t0 = time.Date(2026, 11, 16, 9, 0, 0, 0, time.UTC)

// TestToolMatchesTheWebApp: the daemon names a link's tool the way the app
// does (web/src/lib/tools.ts), from one list both test against.
func TestToolMatchesTheWebApp(t *testing.T) {
	b, err := os.ReadFile("../../testdata/tools/hosts.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct{ URL, Tool string }
	if err := json.Unmarshal(b, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		if got := Tool(c.URL); got != c.Tool {
			t.Errorf("Tool(%s) = %q, want %q", c.URL, got, c.Tool)
		}
	}
}

func TestName(t *testing.T) {
	tests := []struct {
		name string
		a    engine.ArtifactRow
		want string
	}{
		{"a report's title", engine.ArtifactRow{Kind: "github_pr", URL: "https://github.com/o/r/pull/7", Title: "Fix the OOM", Source: "receipt"}, "Fix the OOM"},
		{"a link's words", engine.ArtifactRow{Kind: "link", URL: "https://mail.google.com/mail/u/0/#all/1a03", Title: "whether Thursday at 11:00 works"}, "whether Thursday at 11:00 works"},
		{"a Linear id with the issue's title from its address", engine.ArtifactRow{Kind: "link",
			URL: "https://linear.app/example/issue/ENG-5173/move-the-nightly-report-to-the-new-queue", Title: "ENG-5173"},
			"ENG-5173: Move the nightly report to the new queue"},
		{"a Linear issue with no words", engine.ArtifactRow{Kind: "link", URL: "https://linear.app/example/issue/BUG-1989"}, "BUG-1989"},
		{"a Linear id that is not this issue's keeps its words", engine.ArtifactRow{Kind: "link",
			URL: "https://linear.app/t/issue/ENG-1/a-thing", Title: "ENG-2"}, "ENG-2"},
		{"a GitHub number with its repository", engine.ArtifactRow{Kind: "link", URL: "https://github.com/example/site/issues/212", Title: "#212"}, "example/site#212"},
		{"a GitHub pull request with no words", engine.ArtifactRow{Kind: "link", URL: "https://github.com/example/importer/pull/71/"}, "example/importer#71"},
		{"a post drafted for X, by its words", engine.ArtifactRow{Kind: "link",
			URL: "https://x.com/intent/post?text=Good%20read%20from%20%40example%20on%20queues.", Title: "Open the draft on X"},
			"Good read from @example on queues."},
		{"any other link by its host and path, never its query", engine.ArtifactRow{Kind: "link",
			URL: "https://app.example.io/campaigns/review?approval_id=0c1d2e3f"}, "app.example.io/campaigns/review"},
		{"a host alone", engine.ArtifactRow{Kind: "link", URL: "https://www.talks.example/"}, "talks.example"},
		{"a path with escapes reads as words", engine.ArtifactRow{Kind: "link", URL: "https://example.com/a%20b/c"}, "example.com/a b/c"},
		{"a trailing slash and a fragment go", engine.ArtifactRow{Kind: "link", URL: "https://www.reddit.com/r/selfhosted/#top"}, "reddit.com/r/selfhosted"},
		{"not an address", engine.ArtifactRow{Kind: "link", URL: "not a url"}, "not a url"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Name(tt.a); got != tt.want {
				t.Errorf("Name = %q, want %q", got, tt.want)
			}
		})
	}
}

func art(run, url, title, context string, at time.Duration) Row {
	return Row{BotKey: "hermes:b1", Artifact: engine.ArtifactRow{ID: run + url, RunID: run, Kind: "link", URL: url, Title: title, Context: context,
		Source: engine.ArtifactFromMessage, At: t0.Add(at)}}
}

func TestCollect(t *testing.T) {
	page := "https://docs.example.com/d/launch-plan"
	rows := []Row{
		art("r1", "https://mail.google.com/mail/u/0/#all/1a03", "Thursday 11:00 call", "P1 Acme Ventures: Dana's Thursday 11:00 call is unanswered.", 0),
		art("r2", "https://mail.google.com/mail/u/0/#all/1a03", "whether Thursday at 11:00 works", "P1 Acme Ventures: Dana asked whether Thursday at 11:00 works.", time.Hour),
		art("r2", "https://mail.google.com/mail/u/0/#all/1a04", "", "", time.Hour),
		art("r3", page+"/", "Launch distribution plan", "Updated the Launch distribution plan page.", 2*time.Hour),
		art("r4", "https://WWW.Linear.app/t/issue/A-1", "A-1", "", 3*time.Hour),
		{BotKey: "hermes:b1", Artifact: engine.ArtifactRow{RunID: "r4", Kind: "github_pr", URL: "https://github.com/o/r/pull/7", Title: "Fix the OOM",
			Source: engine.ArtifactFromReceipt, At: t0.Add(3 * time.Hour)}},
		art("r5", "https://linear.app/t/issue/A-1", "", "", 4*time.Hour),
		{BotKey: "hermes:b2", Artifact: engine.ArtifactRow{RunID: "r9", Kind: "link", URL: "https://github.com/o/r/pull/7", Source: engine.ArtifactFromMessage, At: t0}},
	}
	got := Collect(rows)
	type brief struct {
		Bot, URL, Title, Kind, Run string
		Made                       bool
		Runs                       int
		At                         time.Duration
	}
	var b []brief
	for _, o := range got {
		b = append(b, brief{o.BotKey, o.URL, o.Title, o.Kind, o.RunID, o.Made, o.Runs, o.At.Sub(t0)})
	}
	want := []brief{
		{"hermes:b1", "https://linear.app/t/issue/A-1", "A-1", "link", "r5", false, 2, 4 * time.Hour},
		{"hermes:b1", "https://github.com/o/r/pull/7", "Fix the OOM", "github_pr", "r4", true, 1, 3 * time.Hour},
		{"hermes:b1", page + "/", "Launch distribution plan", "link", "r3", false, 1, 2 * time.Hour},
		{"hermes:b1", "https://mail.google.com/mail/u/0/#all/1a03", "whether Thursday at 11:00 works", "link", "r2", false, 2, time.Hour},
		{"hermes:b1", "https://mail.google.com/mail/u/0/#all/1a04", "mail.google.com/mail/u/0", "link", "r2", false, 1, time.Hour},
		{"hermes:b2", "https://github.com/o/r/pull/7", "o/r#7", "link", "r9", false, 1, 0},
	}
	if !reflect.DeepEqual(b, want) {
		t.Errorf("Collect\n got %+v\nwant %+v", b, want)
	}
	if c := got[3].Context; c != "P1 Acme Ventures: Dana asked whether Thursday at 11:00 works." {
		t.Errorf("context = %q, want the newest line", c)
	}
	// An older mention's words still find it.
	if r := Search(got, ParseQuery("Thursday call"), ""); len(r.Outputs) != 1 || r.Outputs[0].URL != "https://mail.google.com/mail/u/0/#all/1a03" {
		t.Errorf("search on an older mention's words = %+v", r.Outputs)
	}
}

func TestCollectNamesADraftedPostMade(t *testing.T) {
	got := Collect([]Row{art("r1", "https://x.com/intent/post?text=Asked%20in%20r%2Fsre", "Open the draft on X", "", 0)})
	if len(got) != 1 || !got[0].Made || got[0].Kind != KindDraftPost || got[0].Title != "Asked in r/sre" || got[0].Tool != "x" {
		t.Errorf("drafted post = %+v", got)
	}
}

func TestParseQuery(t *testing.T) {
	tests := []struct {
		in    string
		words []string
		tools []string
	}{
		{"", nil, nil},
		{"the Linear issue about importer", []string{"issue", "importer"}, []string{"linear"}},
		{"that LinkedIn post", []string{"post"}, []string{"linkedin"}},
		{"Northwind pricing", []string{"northwind", "pricing"}, nil},
		{"twitter thread", []string{"thread"}, []string{"x"}},
		{"  Zoom,  15:30  ", []string{"zoom", "15:30"}, nil},
	}
	for _, tt := range tests {
		q := ParseQuery(tt.in)
		if !reflect.DeepEqual(q.Words, tt.words) || !reflect.DeepEqual(q.Tools, tt.tools) {
			t.Errorf("ParseQuery(%q) = words %q tools %q, want %q %q", tt.in, q.Words, q.Tools, tt.words, tt.tools)
		}
	}
}

func TestSearch(t *testing.T) {
	all := Collect([]Row{
		art("r1", "https://linear.app/d/issue/BUG-1877/importer-starts-repeated-imports", "BUG-1877", "Importer loops again.", 0),
		art("r2", "https://mail.google.com/mail/u/0/#all/1a1a", "wrote back on Tuesday", "P2 Northwind pricing: Lee wrote back on Tuesday.", time.Hour),
		art("r3", "https://www.linkedin.com/posts/someone_activity-1", "when he joined", "", 2*time.Hour),
		art("r3b", "https://www.linkedin.com/in/someone", "Sam Rivera", "", -time.Hour),
		art("r4", "https://x.com/example/status/1", "A hiring post", "", 3*time.Hour),
		art("r5", "https://github.com/o/r/issues/9", "#9", "The importer issue on GitHub.", 4*time.Hour),
		art("r6", "https://talks.example/e/spring", "Meetup talks", "", 5*time.Hour),
		art("r7", "https://mail.google.com/mail/u/0/#all/1a1b", "the Linear invoice", "", 6*time.Hour),
		art("r8", "https://www.notion.so/acme/Launch-plan-1a2b", "Launch plan", "", -2*time.Hour),
	})
	urls := func(r Result) []string {
		var out []string
		for _, o := range r.Outputs {
			out = append(out, o.URL)
		}
		return out
	}
	tests := []struct {
		name  string
		q     string
		facet string
		want  []string
	}{
		{"everything, newest first", "", "", []string{
			"https://mail.google.com/mail/u/0/#all/1a1b", "https://talks.example/e/spring", "https://github.com/o/r/issues/9", "https://x.com/example/status/1",
			"https://www.linkedin.com/posts/someone_activity-1", "https://mail.google.com/mail/u/0/#all/1a1a",
			"https://linear.app/d/issue/BUG-1877/importer-starts-repeated-imports", "https://www.linkedin.com/in/someone",
			"https://www.notion.so/acme/Launch-plan-1a2b"}},
		{"words in the line", "northwind pricing", "", []string{"https://mail.google.com/mail/u/0/#all/1a1a"}},
		{"words in the address's path", "repeated imports", "", []string{"https://linear.app/d/issue/BUG-1877/importer-starts-repeated-imports"}},
		{"a named tool and words", "the Linear issue about importer", "", []string{
			"https://linear.app/d/issue/BUG-1877/importer-starts-repeated-imports"}},
		{"a named tool comes first, then what says its name", "linear", "", []string{
			"https://linear.app/d/issue/BUG-1877/importer-starts-repeated-imports", "https://mail.google.com/mail/u/0/#all/1a1b"}},
		{"a kind of thing", "that LinkedIn post", "", []string{"https://www.linkedin.com/posts/someone_activity-1"}},
		{"a kind is in the address: a profile is not a post", "linkedin post", "", []string{"https://www.linkedin.com/posts/someone_activity-1"}},
		{"posts anywhere", "post", "", []string{"https://x.com/example/status/1", "https://www.linkedin.com/posts/someone_activity-1"}},
		{"emails", "email", "", []string{"https://mail.google.com/mail/u/0/#all/1a1b", "https://mail.google.com/mail/u/0/#all/1a1a"}},
		{"a page is a document", "page", "", []string{"https://www.notion.so/acme/Launch-plan-1a2b"}},
		{"a facet", "", "gmail", []string{"https://mail.google.com/mail/u/0/#all/1a1b", "https://mail.google.com/mail/u/0/#all/1a1a"}},
		{"a site with no icon is its own facet", "", "site:talks.example", []string{"https://talks.example/e/spring"}},
		{"words and a facet", "importer", "github", []string{"https://github.com/o/r/issues/9"}},
		{"nothing", "kubernetes", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := urls(Search(all, ParseQuery(tt.q), tt.facet)); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Search(%q, %q)\n got %q\nwant %q", tt.q, tt.facet, got, tt.want)
			}
		})
	}
	r := Search(all, ParseQuery(""), "gmail")
	want := []Facet{{"gmail", "Gmail", 2}, {"linkedin", "LinkedIn", 2}, {"github", "GitHub", 1}, {"linear", "Linear", 1}, {"notion", "Notion", 1}, {"x", "X", 1}, {"site:talks.example", "talks.example", 1}}
	if !reflect.DeepEqual(r.Facets, want) {
		t.Errorf("facets = %+v, want every tool of the words' matches, the most first, sites last", r.Facets)
	}
	if r.Total != 2 {
		t.Errorf("total = %d, want the facet's 2", r.Total)
	}
}

// TestSearchToolNamesAreWholeWords: "x" finds X, and posts that say "on
// X", never every address with an x in it.
func TestSearchToolNamesAreWholeWords(t *testing.T) {
	all := Collect([]Row{
		art("r1", "https://x.com/a/status/1", "a post", "", 0),
		art("r2", "https://example.com/box", "the box", "", time.Hour),
		art("r3", "https://www.linkedin.com/posts/b", "a post", "Shared it on X too.", 2*time.Hour),
	})
	var got []string
	for _, o := range Search(all, ParseQuery("x"), "").Outputs {
		got = append(got, o.URL)
	}
	if want := []string{"https://x.com/a/status/1", "https://www.linkedin.com/posts/b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("x = %q, want %q", got, want)
	}
}

// TestSearchNeverMatchesAQuery: words in an address's query, where tokens
// live, are not searched.
func TestSearchNeverMatchesAQuery(t *testing.T) {
	all := Collect([]Row{art("r1", "https://example.com/cb?token=hunter2", "", "", 0)})
	if r := Search(all, ParseQuery("hunter2"), ""); len(r.Outputs) != 0 {
		t.Errorf("a query's value matched: %+v", r.Outputs)
	}
	if strings.Contains(all[0].Title, "hunter2") {
		t.Errorf("title = %q, want no query", all[0].Title)
	}
}
