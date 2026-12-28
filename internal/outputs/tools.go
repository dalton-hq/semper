package outputs

import (
	"cmp"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// The tools the app has an icon or a monogram for, by host, as in
// web/src/lib/tools.ts. testdata/tools/hosts.json holds the cases both test
// against, so the two lists cannot drift.
var toolNames = map[string]string{
	"discord": "Discord", "figma": "Figma", "github": "GitHub", "gitlab": "GitLab", "gmail": "Gmail",
	"googlecalendar": "Google Calendar", "googledocs": "Google Docs", "googledrive": "Google Drive", "googlesheets": "Google Sheets",
	"jira": "Jira", "linear": "Linear", "linkedin": "LinkedIn", "notion": "Notion", "reddit": "Reddit", "slack": "Slack",
	"stripe": "Stripe", "telegram": "Telegram", "x": "X", "youtube": "YouTube",
}

type hostRule struct {
	host, tool string
	paths      []string // only when the path starts with one of these
	notPaths   []string // never when it starts with one of these
}

// First match wins; a rule matches the host and any subdomain of it.
var hostRules = []hostRule{
	{host: "github.com", tool: "github"},
	{host: "githubusercontent.com", tool: "github"},
	{host: "gitlab.com", tool: "gitlab"},
	{host: "linear.app", tool: "linear"},
	{host: "mail.google.com", tool: "gmail"},
	{host: "gmail.com", tool: "gmail"},
	{host: "calendar.google.com", tool: "googlecalendar"},
	{host: "docs.google.com", tool: "googlesheets", paths: []string{"/spreadsheets"}},
	{host: "docs.google.com", tool: "googledocs", paths: []string{"/document"}},
	{host: "sheets.google.com", tool: "googlesheets"},
	{host: "drive.google.com", tool: "googledrive"},
	{host: "notion.so", tool: "notion"},
	{host: "notion.site", tool: "notion"},
	{host: "notion.com", tool: "notion"},
	{host: "x.com", tool: "x"},
	{host: "twitter.com", tool: "x"},
	{host: "linkedin.com", tool: "linkedin"},
	{host: "slack.com", tool: "slack"},
	{host: "discord.com", tool: "discord"},
	{host: "discord.gg", tool: "discord"},
	{host: "figma.com", tool: "figma"},
	{host: "atlassian.net", tool: "jira", notPaths: []string{"/wiki"}},
	{host: "t.me", tool: "telegram"},
	{host: "telegram.org", tool: "telegram"},
	{host: "reddit.com", tool: "reddit"},
	{host: "redd.it", tool: "reddit"},
	{host: "youtube.com", tool: "youtube"},
	{host: "youtu.be", tool: "youtube"},
	{host: "stripe.com", tool: "stripe"},
}

// Tool is the tool an address lives in, as the app names it; "" for any
// other site.
func Tool(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	h := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	for _, r := range hostRules {
		if h != r.host && !strings.HasSuffix(h, "."+r.host) {
			continue
		}
		if len(r.paths) > 0 && !hasPrefix(u.Path, r.paths) || hasPrefix(u.Path, r.notPaths) {
			continue
		}
		return r.tool
	}
	return ""
}

func hasPrefix(p string, list []string) bool {
	for _, s := range list {
		if strings.HasPrefix(p, s) {
			return true
		}
	}
	return false
}

// Query is a search as Semper read it: the tools it names and its other
// words, lower case, without the words that only say how it is asked.
type Query struct {
	Tools []string // tool ids the words name: "linear", "x"
	Words []string
}

// toolWords are the tools as people write them.
var toolWords = map[string]string{
	"discord": "discord", "figma": "figma", "github": "github", "gitlab": "gitlab", "gmail": "gmail", "calendar": "googlecalendar",
	"drive": "googledrive", "jira": "jira", "linear": "linear", "linkedin": "linkedin", "notion": "notion", "reddit": "reddit",
	"slack": "slack", "stripe": "stripe", "telegram": "telegram", "x": "x", "twitter": "x", "youtube": "youtube",
}

// kindWords say what kind of thing is meant; each matches the words of an
// output, or the tools and kinds it implies.
var kindWords = map[string]func(o Output) bool{}

func init() {
	is := func(tools ...string) func(Output) bool {
		return func(o Output) bool {
			for _, t := range tools {
				if o.Tool == t || o.Kind == t {
					return true
				}
			}
			return false
		}
	}
	// A kind is in the address too: a LinkedIn profile is not a post.
	in := func(tool string, paths ...string) func(Output) bool {
		return func(o Output) bool {
			if o.Tool != tool {
				return false
			}
			for _, p := range paths {
				if strings.Contains(o.URL, p) {
					return true
				}
			}
			return false
		}
	}
	any := func(fs ...func(Output) bool) func(Output) bool {
		return func(o Output) bool {
			for _, f := range fs {
				if f(o) {
					return true
				}
			}
			return false
		}
	}
	issue := any(is("issue"), in("linear", "/issue/"), in("jira", "/browse/"), in("github", "/issues/"), in("gitlab", "/issues/"))
	pr := func(o Output) bool {
		return is("github_pr")(o) || o.Tool == "github" && strings.Contains(o.URL, "/pull/") || o.Tool == "gitlab" && strings.Contains(o.URL, "/merge_requests/")
	}
	post := any(is("linkedin_post", KindDraftPost), in("x", "/status/"), in("linkedin", "/posts/", "/feed/update/", "/pulse/"), in("reddit", "/comments/"))
	email := is("gmail", "email")
	doc := is("googledocs", "notion", "doc", "page")
	thread := is("gmail", "slack", "reddit", "x", "discord")
	for w, f := range map[string]func(Output) bool{
		"issue": issue, "issues": issue, "bug": issue, "bugs": issue, "ticket": issue, "tickets": issue,
		"pr": pr, "prs": pr, "pull": pr, "pulls": pr,
		"post": post, "posts": post, "tweet": post, "tweets": post,
		"email": email, "emails": email, "mail": email, "mails": email,
		"page": doc, "pages": doc, "doc": doc, "docs": doc, "document": doc, "documents": doc,
		"draft": is(KindDraftPost), "drafts": is(KindDraftPost),
		"sheet": is("googlesheets"), "sheets": is("googlesheets"), "spreadsheet": is("googlesheets"),
		"thread": thread, "threads": thread,
	} {
		kindWords[w] = f
	}
}

// stopWords say how a search is asked, not what it is about.
var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a an the that this these those about on in at to for from of with by and or my me i it its
		find show search where what which is was were one some any link links url agent agents made linked`) {
		stopWords[w] = true
	}
}

var word = regexp.MustCompile(`[^\s,;!?()"“”]+`)

// ParseQuery reads a search: its words in lower case, once each, the tools
// it names apart.
func ParseQuery(text string) Query {
	var q Query
	seen := map[string]bool{}
	for _, w := range word.FindAllString(strings.ToLower(text), -1) {
		w = strings.Trim(w, ".:'’-")
		if w == "" || stopWords[w] || seen[w] {
			continue
		}
		seen[w] = true
		if t, ok := toolWords[w]; ok {
			q.Tools = append(q.Tools, t)
			continue
		}
		q.Words = append(q.Words, w)
	}
	return q
}

// Result is what a search found: the outputs, those in the named tools
// first, then newest first; every facet of the outputs the words matched,
// the most first and sites last; and how many matched in the facet.
type Result struct {
	Outputs []Output
	Facets  []Facet
	Total   int
}

// Search keeps the outputs that match every word of q (in their names,
// lines, host or path, or by their kind) and every tool it names (theirs,
// or one their words name), within facet when it is set.
func Search(all []Output, q Query, facet string) Result {
	var r Result
	counts := map[string]int{}
	var named, rest []Output
	for _, o := range all {
		inTool, ok := matches(o, q)
		if !ok {
			continue
		}
		k := FacetKey(o)
		counts[k]++
		if facet != "" && k != facet {
			continue
		}
		if inTool {
			named = append(named, o)
		} else {
			rest = append(rest, o)
		}
	}
	r.Outputs = append(named, rest...)
	r.Total = len(r.Outputs)
	for k, n := range counts {
		r.Facets = append(r.Facets, Facet{Key: k, Label: facetLabel(k), Count: n})
	}
	site := func(f Facet) int {
		if strings.HasPrefix(f.Key, "site:") {
			return 1
		}
		return 0
	}
	slices.SortFunc(r.Facets, func(a, b Facet) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(site(a), site(b)), cmp.Compare(strings.ToLower(a.Label), strings.ToLower(b.Label)))
	})
	return r
}

// toolSaid finds a tool's name as a whole word: "x" is X, never the x in
// "example".
var toolSaid = map[string]*regexp.Regexp{}

func init() {
	for id, name := range toolNames {
		toolSaid[id] = regexp.MustCompile(`(^|[^\p{L}\p{N}])(` + regexp.QuoteMeta(strings.ToLower(name)) + `|` + regexp.QuoteMeta(id) + `)($|[^\p{L}\p{N}])`)
	}
}

// saysTool says whether words name a tool.
func saysTool(hay, tool string) bool {
	re, ok := toolSaid[tool]
	return ok && re.MatchString(hay)
}

// matches says whether o matches every tool and word of q, and whether it
// lives in a tool q names.
func matches(o Output, q Query) (inTool, ok bool) {
	for _, t := range q.Tools {
		switch {
		case o.Tool == t:
			inTool = true
		case saysTool(o.hay, t):
		default:
			return false, false
		}
	}
	for _, w := range q.Words {
		if strings.Contains(o.hay, w) {
			continue
		}
		if f, ok := kindWords[w]; ok && f(o) {
			continue
		}
		return false, false
	}
	return inTool, true
}
