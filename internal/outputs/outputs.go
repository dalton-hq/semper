// Package outputs lists and searches what agents made and linked
// (DECISIONS 152, 153): the artifacts of their runs, one per agent and
// address, each with a name a person can read, the tool it lives in, and
// whether the agent made it (a report named it, a post it drafted) or only
// linked it in its words. Pure: the rows come in, nothing is read or sent, and
// a query's value in an address is never searched.
package outputs

import (
	"cmp"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/dalton-hq/semper/internal/engine"
)

// Kinds Semper gives what an agent made without a report.
const (
	KindDraftPost = "draft_post" // a post drafted for X, ready for the person to send
	KindLink      = "link"       // a link in the agent's words
)

// Row is one artifact and the agent whose run made or linked it.
type Row struct {
	BotKey   string
	Artifact engine.ArtifactRow
}

// Output is one thing an agent made or linked, once per agent and address.
type Output struct {
	BotKey  string
	URL     string // as the agent last wrote it
	Title   string // Name of its best row: never empty
	Context string // the newest line it was linked in, as plain text
	Tool    string // the tool it lives in, as the app names it (web/src/lib/tools.ts); "" for any other site
	Host    string // without "www."
	Kind    string // a report's kind, KindDraftPost or KindLink
	Made    bool   // a report named it, or it is a drafted post
	At      time.Time
	RunID   string // the newest run that made or linked it
	Runs    int    // how many runs made or linked it

	hay string // what words match: every name and line it had, its host and path
}

// Facet is one tool, or one site without a tool, to filter by.
type Facet struct {
	Key   string // a tool id, or "site:" and a host
	Label string // "Gmail", "talks.example"
	Count int
}

// FacetKey is the facet an output belongs to.
func FacetKey(o Output) string {
	if o.Tool != "" {
		return o.Tool
	}
	return "site:" + o.Host
}

func facetLabel(key string) string {
	if host, ok := strings.CutPrefix(key, "site:"); ok {
		return host
	}
	return toolNames[key]
}

// Collect folds rows into outputs: one per agent and address (the same
// address in many runs is one output, with its newest run and how many
// runs), newest first.
func Collect(rows []Row) []Output {
	type group struct {
		rows []Row
	}
	groups := map[string]*group{}
	var order []string
	for _, r := range rows {
		k := r.BotKey + "\x00" + sameAddress(r.Artifact.URL)
		g, ok := groups[k]
		if !ok {
			g = &group{}
			groups[k] = g
			order = append(order, k)
		}
		g.rows = append(g.rows, r)
	}
	out := make([]Output, 0, len(order))
	for _, k := range order {
		out = append(out, fold(groups[k].rows))
	}
	slices.SortStableFunc(out, func(a, b Output) int {
		if c := b.At.Compare(a.At); c != 0 {
			return c
		}
		return cmp.Or(cmp.Compare(a.BotKey, b.BotKey), cmp.Compare(a.URL, b.URL))
	})
	return out
}

// fold makes one output of the rows of one agent and address. Its name
// comes from what a report or the agent made, else the newest words it was
// linked with; every older name and line still matches a search.
func fold(rows []Row) Output {
	slices.SortStableFunc(rows, func(a, b Row) int { return b.Artifact.At.Compare(a.Artifact.At) })
	newest := rows[0].Artifact
	best := newest
	runs := map[string]bool{}
	var hay []string
	made, kind := false, KindLink
	for _, r := range rows {
		a := r.Artifact
		runs[a.RunID] = true
		hay = append(hay, a.Title, a.Context)
		if m, k := madeKind(a); m && !made {
			made, kind, best = true, k, a
		}
	}
	if !made {
		for _, r := range rows {
			if r.Artifact.Title != "" {
				best = r.Artifact
				break
			}
		}
	}
	context := best.Context
	for _, r := range rows {
		if context != "" {
			break
		}
		context = r.Artifact.Context
	}
	o := Output{
		BotKey: rows[0].BotKey, URL: newest.URL, Title: Name(best), Context: context, Tool: Tool(newest.URL),
		Host: host(newest.URL), Kind: kind, Made: made, At: newest.At, RunID: newest.RunID, Runs: len(runs),
	}
	hay = append(hay, o.Title, o.Host, pathWords(newest.URL), toolNames[o.Tool], strings.ReplaceAll(kind, "_", " "))
	o.hay = strings.ToLower(strings.Join(hay, "\n"))
	return o
}

// Words is what a search matches for one artifact, in lower case: its name,
// the words it was linked with, its line, its host and path. Never its
// query, where tokens live.
func Words(a engine.ArtifactRow) string {
	return strings.ToLower(strings.Join([]string{Name(a), a.Title, a.Context, host(a.URL), pathWords(a.URL)}, "\n"))
}

// madeKind says whether an artifact is something the agent made, and its kind.
func madeKind(a engine.ArtifactRow) (bool, string) {
	switch {
	case a.Source == engine.ArtifactFromReceipt:
		return true, a.Kind
	case draftedPost(a.URL) != "":
		return true, KindDraftPost
	}
	return false, KindLink
}

// draftedPost is the words of a post drafted for X: an intent link that
// opens X's composer with them, for the person to send.
func draftedPost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	h := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	if (h != "x.com" && h != "twitter.com") || (u.Path != "/intent/post" && u.Path != "/intent/tweet") {
		return ""
	}
	return strings.Join(strings.Fields(u.Query().Get("text")), " ")
}

var (
	linearIssue = regexp.MustCompile(`^/[^/]+/issue/([A-Za-z][A-Za-z0-9]*-\d+)(?:/([^/]+))?/?$`)
	githubItem  = regexp.MustCompile(`^/([^/]+)/([^/]+)/(?:pull|issues)/(\d+)/?$`)
	justNumber  = regexp.MustCompile(`^#?\d+$`)
)

// Name is what a person reads for an artifact: a report's title; the words
// it was linked with; a Linear issue's id with its title from the address
// when the words are only the id; a GitHub number with its repository; a
// drafted post's words; else its host and path. Never a query's value.
func Name(a engine.ArtifactRow) string {
	words := strings.TrimSpace(a.Title)
	u, err := url.Parse(a.URL)
	if err != nil || u.Host == "" {
		return cmp.Or(words, a.URL)
	}
	h := strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	if a.Source != engine.ArtifactFromReceipt {
		if post := draftedPost(a.URL); post != "" {
			return cut(post, 120)
		}
	}
	switch {
	case h == "linear.app":
		if m := linearIssue.FindStringSubmatch(u.EscapedPath()); m != nil {
			id := strings.ToUpper(m[1])
			if words == "" || strings.EqualFold(words, id) {
				if m[2] == "" {
					return id
				}
				return id + ": " + sentence(unescape(m[2]))
			}
		}
	case h == "github.com":
		if m := githubItem.FindStringSubmatch(u.EscapedPath()); m != nil && (words == "" || justNumber.MatchString(words)) {
			return m[1] + "/" + m[2] + "#" + m[3]
		}
	}
	if words != "" {
		return words
	}
	path := strings.Trim(unescape(u.EscapedPath()), "/")
	if path == "" {
		return h
	}
	return h + "/" + path
}

// sentence is a slug as words, the first one capitalized: "use-gpt-6" is
// "Use gpt 6".
func sentence(slug string) string {
	s := strings.Join(strings.Fields(strings.NewReplacer("-", " ", "_", " ").Replace(slug)), " ")
	r := []rune(s)
	if len(r) > 0 {
		r[0] = unicode.ToUpper(r[0])
	}
	return string(r)
}

func unescape(p string) string {
	if s, err := url.PathUnescape(p); err == nil {
		return s
	}
	return p
}

func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	r = r[:n]
	for i := len(r) - 1; i > n/2; i-- {
		if r[i] == ' ' {
			r = r[:i]
			break
		}
	}
	return strings.TrimSpace(string(r)) + "…"
}

func host(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Host), "www.")
}

// sameAddress is the key two links share when they go to the same place:
// no scheme, no "www.", the host in lower case, no trailing slash. The
// query and the fragment stay: Gmail's threads differ only there.
func sameAddress(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	key := strings.TrimPrefix(strings.ToLower(u.Host), "www.") + strings.TrimRight(u.EscapedPath(), "/")
	if u.RawQuery != "" {
		key += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		key += "#" + u.EscapedFragment()
	}
	return key
}

// pathWords is an address's path as words to match: "/d/issue/BUG-1/a-thing"
// is "d issue bug-1 a thing" and "bug 1".
func pathWords(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	p := unescape(u.EscapedPath())
	return p + " " + strings.NewReplacer("/", " ", "-", " ", "_", " ", "+", " ", ".", " ").Replace(p)
}
