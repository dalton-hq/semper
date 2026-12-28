// Package route suggests the agents a request concerns, by rules
// (DECISIONS 111). It is pure: no clock, no
// store, no model, no agent woken. The API reads the catalog, Suggest ranks
// it, and the person adds a suggestion with a click or leaves it.
package route

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Item is a run summary or a link an agent made, with when.
type Item struct {
	Text string    `json:"text"`
	URL  string    `json:"url,omitempty"`
	At   time.Time `json:"at"`
}

// Agent is one agent a send can reach now, with what rules read about it.
type Agent struct {
	Key         string // "provider:id"
	Name        string
	Title       string
	Description string
	Routines    []string // routine names
	Deadlines   []string // deadline (duty) names
	Runs        []Item   // closed runs with a summary, newest first; the same summary counts once
	Links       []Item   // links its runs made: title and URL
}

// Group is a saved group that is not archived.
type Group struct {
	ID   string
	Name string
}

// Catalog is what Suggest ranks: agents in a stable order, and groups.
type Catalog struct {
	Agents []Agent
	Groups []Group
}

// Suggestion is an agent, or a group named in the text, with why.
type Suggestion struct {
	Key     string   `json:"key,omitempty"`
	GroupID string   `json:"group_id,omitempty"`
	Reasons []string `json:"reasons"`
	Score   float64  `json:"score"`
}

// Result is at most MaxSuggestions suggestions, best first, and a note when
// there are none.
type Result struct {
	Suggestions []Suggestion `json:"suggestions"`
	Note        string       `json:"note,omitempty"`
}

// The rules' numbers.
const (
	MaxSuggestions = 3
	floor          = 3.0
	shareOfTop     = 0.4
	wordWeight     = 3.0 // a word shared with the profile, a routine or a deadline
	commonWeight   = 1.0 // the same, for a word most agents' profiles share
	runCap         = 6.0
	hostWeight     = 2.0
	recent         = 14 * 24 * time.Hour
	halfAfter      = 7 * 24 * time.Hour
	maxReason      = 80
)

// NoMatch is what to say when no agent passes the rules.
const NoMatch = "No clear match. Pick agents yourself."

// Signals, in the order reasons are given when two count the same.
const (
	sigProfile = iota
	sigRoutine
	sigDeadline
	sigRuns
	sigHost
	sigCount
)

// Suggest ranks the catalog for a request. A name in the text (an agent's or
// a group's, as whole words) decides on its own: only named ones are
// suggested then, in the order the text names them. Otherwise each agent is
// scored, and one is shown when it passes the floor and 40% of the top
// score. Ties keep the name order.
func Suggest(text string, c Catalog, now time.Time, loc *time.Location) Result {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(strings.ToLower(text), "/ask") {
		text = strings.TrimSpace(text[len("/ask"):])
	}
	if loc == nil {
		loc = time.UTC
	}
	raw := tokens(text)
	words := wordSet(raw)
	if named := namedIn(text, c); len(named) > 0 {
		return Result{Suggestions: named}
	}
	if len(words) == 0 {
		return Result{Suggestions: []Suggestion{}}
	}
	hosts := hostsIn(text, raw)
	df := map[string]int{}
	for _, a := range c.Agents {
		for w := range wordSet(tokens(a.Title + " " + a.Description)) {
			df[w]++
		}
	}
	type scored struct {
		a Agent
		s Suggestion
	}
	var all []scored
	for _, a := range c.Agents {
		if s, ok := score(a, words, hosts, df, len(c.Agents), now, loc); ok {
			all = append(all, scored{a, s})
		}
	}
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].s.Score != all[j].s.Score {
			return all[i].s.Score > all[j].s.Score
		}
		ni, nj := strings.ToLower(all[i].a.Name), strings.ToLower(all[j].a.Name)
		if ni != nj {
			return ni < nj
		}
		return all[i].a.Key < all[j].a.Key
	})
	out := []Suggestion{}
	for _, x := range all {
		if len(out) == MaxSuggestions || x.s.Score < floor || x.s.Score < shareOfTop*all[0].s.Score {
			break
		}
		out = append(out, x.s)
	}
	r := Result{Suggestions: out}
	if len(out) == 0 {
		r.Note = NoMatch
	}
	return r
}

// score is an agent's score with its two strongest reasons; false when
// nothing in the text touches it.
func score(a Agent, words map[string]bool, hosts []string, df map[string]int, n int, now time.Time, loc *time.Location) (Suggestion, bool) {
	var pts [sigCount]float64
	var why [sigCount]string

	desc := wordSet(tokens(a.Description))
	inDesc := false
	for w := range wordSet(tokens(a.Title + " " + a.Description)) {
		if !words[w] {
			continue
		}
		if df[w] >= 2 && df[w]*2 > n {
			pts[sigProfile] += commonWeight
		} else {
			pts[sigProfile] += wordWeight
		}
		inDesc = inDesc || desc[w]
	}
	if pts[sigProfile] > 0 {
		if inDesc {
			why[sigProfile] = "Its description: " + clip(a.Description)
		} else {
			why[sigProfile] = "Its title: " + clip(a.Title)
		}
	}
	pts[sigRoutine], why[sigRoutine] = names(a.Routines, words, "Runs the routine ")
	pts[sigDeadline], why[sigDeadline] = names(a.Deadlines, words, "Has the deadline ")

	var newest *Item
	seen := map[string]bool{}
	for _, list := range [][]Item{a.Runs, a.Links} {
		for i := range list {
			it := list[i]
			age := now.Sub(it.At)
			same := flat(it.Text)
			if age > recent || age < -time.Hour || seen[same] || !overlaps(wordSet(tokens(it.Text)), words) {
				continue
			}
			// Runs with the same summary count once, newest first (DECISIONS 111).
			seen[same] = true
			if age > halfAfter {
				pts[sigRuns] += 0.5
			} else {
				pts[sigRuns]++
			}
			if newest == nil || it.At.After(newest.At) {
				newest = &list[i]
			}
		}
	}
	if pts[sigRuns] > runCap {
		pts[sigRuns] = runCap
	}
	if newest != nil {
		why[sigRuns] = dayWords(newest.At, now, loc) + ": " + clip(newest.Text)
	}
	for _, h := range hosts {
		if linksTo(a.Links, h) {
			pts[sigHost], why[sigHost] = hostWeight, "Works on "+h
			break
		}
	}

	total := 0.0
	order := []int{}
	for s := 0; s < sigCount; s++ {
		if pts[s] > 0 {
			total += pts[s]
			order = append(order, s)
		}
	}
	if total == 0 {
		return Suggestion{}, false
	}
	sort.SliceStable(order, func(i, j int) bool { return pts[order[i]] > pts[order[j]] })
	if len(order) > 2 {
		order = order[:2]
	}
	s := Suggestion{Key: a.Key, Score: total}
	for _, o := range order {
		s.Reasons = append(s.Reasons, why[o])
	}
	return s, true
}

// names scores routine or deadline names: each word they share with the
// text, once, and the first name that shares one, for the reason.
func names(list []string, words map[string]bool, lead string) (float64, string) {
	shared := map[string]bool{}
	first := ""
	for _, name := range list {
		hit := false
		for w := range wordSet(tokens(name)) {
			if words[w] {
				shared[w], hit = true, true
			}
		}
		if hit && first == "" {
			first = name
		}
	}
	if len(shared) == 0 {
		return 0, ""
	}
	return wordWeight * float64(len(shared)), lead + clip(first)
}

// namedIn is every agent and group the text names as whole words, in the
// order the text names them.
func namedIn(text string, c Catalog) []Suggestion {
	hay := " " + flat(text) + " "
	type hit struct {
		at int
		s  Suggestion
	}
	var hits []hit
	find := func(name string) int {
		n := flat(name)
		if utf8.RuneCountInString(n) < 2 {
			return -1
		}
		return strings.Index(hay, " "+n+" ")
	}
	for _, g := range c.Groups {
		if at := find(g.Name); at >= 0 {
			hits = append(hits, hit{at, Suggestion{GroupID: g.ID, Reasons: []string{"You named " + g.Name}, Score: 100}})
		}
	}
	for _, a := range c.Agents {
		if at := find(a.Name); at >= 0 {
			hits = append(hits, hit{at, Suggestion{Key: a.Key, Reasons: []string{"You named " + a.Name}, Score: 100}})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].at < hits[j].at })
	var out []Suggestion
	for _, h := range hits {
		if len(out) == MaxSuggestions {
			break
		}
		out = append(out, h.s)
	}
	return out
}

// flat is text in lower case with every run of non-letters and non-digits
// as one space.
func flat(s string) string {
	var b strings.Builder
	space := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			space = false
		} else if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// tokens is the text's words in lower case, as written.
func tokens(s string) []string {
	return strings.Fields(flat(s))
}

// wordSet is the words that can match: not stop words, at least 3 letters,
// each cut to its stem.
func wordSet(toks []string) map[string]bool {
	out := map[string]bool{}
	for _, t := range toks {
		if utf8.RuneCountInString(t) < 3 || stop[t] {
			continue
		}
		out[stem(t)] = true
	}
	return out
}

func overlaps(a, b map[string]bool) bool {
	for w := range a {
		if b[w] {
			return true
		}
	}
	return false
}

// stem cuts common English endings, so "drafts", "drafted" and "drafting"
// all read "draft". Rough on purpose: a miss only means a weaker suggestion.
func stem(w string) string {
	w = strings.TrimSuffix(w, "'s")
	n := len(w)
	switch {
	case n > 4 && strings.HasSuffix(w, "ies"):
		w = w[:n-3] + "y"
	case n > 4 && strings.HasSuffix(w, "ied"):
		w = w[:n-3] + "y"
	case strings.HasSuffix(w, "sses"):
		w = w[:n-2]
	case n > 4 && strings.HasSuffix(w, "es") && hasAnySuffix(w[:n-2], "s", "x", "z", "ch", "sh"):
		w = w[:n-2]
	case n > 3 && strings.HasSuffix(w, "s") && !hasAnySuffix(w, "ss", "us", "is"):
		w = w[:n-1]
	}
	n = len(w)
	switch {
	case n > 5 && strings.HasSuffix(w, "ing"):
		w = w[:n-3]
	case n > 4 && strings.HasSuffix(w, "ed"):
		w = w[:n-2]
	}
	if len(w) >= 4 && strings.HasSuffix(w, "e") {
		w = w[:len(w)-1]
	}
	return w
}

func hasAnySuffix(w string, ends ...string) bool {
	for _, e := range ends {
		if strings.HasSuffix(w, e) {
			return true
		}
	}
	return false
}

// hostAliases are words that name or imply where an agent's work lands.
var hostAliases = map[string]string{
	"pr": "github.com", "prs": "github.com", "github": "github.com", "repo": "github.com", "commit": "github.com",
	"linkedin": "linkedin.com", "tweet": "x.com", "twitter": "x.com",
	"notion": "notion.so", "figma": "figma.com", "slack": "slack.com", "linear": "linear.app",
	"doc": "docs.google.com", "docs": "docs.google.com", "gdoc": "docs.google.com",
}

var hostRe = regexp.MustCompile(`(?i)\b([a-z0-9-]+(?:\.[a-z0-9-]+)*\.[a-z]{2,})\b`)

// hostsIn is every host the text names or implies, once each.
func hostsIn(text string, toks []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(h string) {
		h = strings.TrimPrefix(strings.ToLower(h), "www.")
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	for _, m := range hostRe.FindAllString(text, -1) {
		add(m)
	}
	for _, t := range toks {
		if h, ok := hostAliases[t]; ok {
			add(h)
		}
	}
	return out
}

func linksTo(links []Item, host string) bool {
	for _, l := range links {
		u, err := url.Parse(l.URL)
		if err != nil {
			continue
		}
		h := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
		if h == host || strings.HasSuffix(h, "."+host) {
			return true
		}
	}
	return false
}

// dayWords says when, from the person's day: "Today", "Yesterday", "On
// Monday" within a week, else "On 3 Nov".
func dayWords(at, now time.Time, loc *time.Location) string {
	a, n := at.In(loc), now.In(loc)
	ay, am, ad := a.Date()
	ny, nm, nd := n.Date()
	days := int(time.Date(ny, nm, nd, 0, 0, 0, 0, loc).Sub(time.Date(ay, am, ad, 0, 0, 0, 0, loc)).Hours() / 24)
	switch {
	case days <= 0:
		return "Today"
	case days == 1:
		return "Yesterday"
	case days < 7:
		return "On " + a.Weekday().String()
	}
	return fmt.Sprintf("On %d %s", ad, a.Month().String()[:3])
}

// clip keeps a reason to one short line, cut at a word.
func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= maxReason {
		return s
	}
	r := []rune(s)[:maxReason]
	cut := string(r)
	if i := strings.LastIndex(cut, " "); i > maxReason/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:") + "…"
}

// stop words say how or when, not who.
var stop = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`the and for with from that this these those into onto about after before then than
		are was were been being has have had having does did doing done will would shall should can could may might must
		you your yours our ours ourselves they them their what who whom which when where why how all any some each every
		not but just also only very too out off over under again more most other such own same few nor yes now here there
		please let lets get got its it's him her his hers she one ones thing things anything something everything nothing
		someone anyone everyone agent agents bot bots semper ask tell need needs want wants know see look today tonight
		tomorrow yesterday morning evening night week weeks month day days monday tuesday wednesday thursday friday
		saturday sunday soon later asap quick quickly new last next first hey thanks thank`) {
		stop[w] = true
	}
}
