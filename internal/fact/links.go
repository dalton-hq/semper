package fact

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/dalton-hq/semper/internal/secrets"
)

// Link is one http(s) link in an agent's words (DECISIONS 152): its address,
// the words it was linked with ("whether Thursday at 11:00 works"), and the line
// it sits in as plain text, so a person can tell what it is and find it again.
type Link struct {
	URL string `json:"url"`
	// Title is the markdown link's words, without formatting; empty for a
	// bare address, or words that only repeat the address.
	Title string `json:"title,omitempty"`
	// Context is the line the link sits in, as plain text: links by their
	// words, a bare address by its host and path (never its query, where
	// tokens hide). Empty when the line looks like it holds a secret.
	Context string `json:"context,omitempty"`
}

// The longest title and context a link keeps, in characters.
const (
	MaxLinkTitle   = 120
	MaxLinkContext = 200
)

var (
	// A bare address: never a quote, a bracket or a backtick, which close
	// it in markdown and prose.
	urlPattern = regexp.MustCompile("https?://[^\\s<>\"'(){}\\[\\]`]+")
	// An inline markdown link, [words](address "title"), its address with at
	// most one level of parentheses inside (Wikipedia's), maybe in <>.
	mdLink = regexp.MustCompile(`\[((?:[^\[\]\\]|\\.|\[[^\[\]]*\])*)\]\(\s*<?(https?://(?:[^\s<>()]|\([^\s<>()]*\))+)>?(?:\s+(?:"[^"]*"|'[^']*'))?\s*\)`)
	// What starts a line in markdown: a list item, a quote, a heading.
	linePrefix = regexp.MustCompile(`^\s*(?:(?:[-*+]|\d+[.)])\s+|>+\s*|#{1,6}\s+)*`)
	// Formatting marks that are not words.
	marks   = strings.NewReplacer("**", "", "__", "", "~~", "", "*", "", "`", "")
	escaped = regexp.MustCompile(`\\([\\\[\]()*_~` + "`" + `!#])`)
)

// Links returns the http(s) links in a markdown text, once each, in the order
// they first appear, each with its words and its line. An address seen bare
// first and with words later takes the words.
func Links(text string) []Link {
	var out []Link
	at := map[string]int{}
	for _, line := range strings.Split(text, "\n") {
		for _, l := range lineLinks(line) {
			if i, ok := at[l.URL]; ok {
				if out[i].Title == "" && l.Title != "" {
					out[i].Title, out[i].Context = l.Title, l.Context
				}
				continue
			}
			at[l.URL] = len(out)
			out = append(out, l)
		}
	}
	return out
}

// LinkURLs is the addresses of links, in order.
func LinkURLs(links []Link) []string {
	out := make([]string, len(links))
	for i, l := range links {
		out[i] = l.URL
	}
	return out
}

// lineLinks reads one line: its links, and the line as plain text with the
// place each link sits at.
func lineLinks(line string) []Link {
	line = line[len(linePrefix.FindString(line)):]
	var plain []rune
	type found struct {
		link Link
		at   int // in plain, in runes
	}
	var links []found
	text := func(s string) { plain = append(plain, []rune(marks.Replace(s))...) }
	bare := func(s string) {
		last := 0
		for _, m := range urlPattern.FindAllStringIndex(s, -1) {
			u := strings.TrimRight(s[m[0]:m[1]], ".,;:!?*~")
			end := m[0] + len(u)
			// An autolink, <address>: the brackets are not words.
			if auto := m[0] > last && s[m[0]-1] == '<' && end < len(s) && s[end] == '>'; auto {
				text(s[last : m[0]-1])
				end++
			} else {
				text(s[last:m[0]])
			}
			links = append(links, found{Link{URL: u}, len(plain)})
			plain = append(plain, []rune(shownAddress(u))...)
			last = end
		}
		text(s[last:])
	}
	last := 0
	for _, m := range mdLink.FindAllStringSubmatchIndex(line, -1) {
		before := line[last:m[0]]
		// An image's "!" is not a word.
		before = strings.TrimSuffix(before, "!")
		bare(before)
		words := clean(line[m[2]:m[3]])
		u := line[m[4]:m[5]]
		links = append(links, found{Link{URL: u, Title: title(words, u)}, len(plain)})
		if words == "" || strings.HasPrefix(words, "http://") || strings.HasPrefix(words, "https://") {
			words = shownAddress(u)
		}
		plain = append(plain, []rune(words)...)
		last = m[1]
	}
	bare(line[last:])
	if len(links) == 0 {
		return nil
	}

	// One space between words, keeping each link's place.
	squeezed := make([]rune, 0, len(plain))
	moved := make([]int, len(plain)+1)
	space := true
	for i, r := range plain {
		moved[i] = len(squeezed)
		if r == ' ' || r == '\t' {
			if !space {
				squeezed = append(squeezed, ' ')
			}
			space = true
			continue
		}
		squeezed = append(squeezed, r)
		space = false
	}
	moved[len(plain)] = len(squeezed)
	secret := secrets.LooksLikeCredential(string(squeezed), nil)
	out := make([]Link, len(links))
	for i, f := range links {
		l := f.link
		if !secret {
			l.Context = around(squeezed, moved[f.at])
		}
		if secrets.LooksLikeCredential(l.Title, nil) {
			l.Title = ""
		}
		out[i] = l
	}
	return out
}

// clean is a link's words as plain text: no formatting marks, no escapes,
// one space between words.
func clean(words string) string {
	words = escaped.ReplaceAllString(words, "$1")
	words = strings.NewReplacer("[", "", "]", "").Replace(words)
	return strings.Join(strings.Fields(marks.Replace(words)), " ")
}

// title is a link's words as its title: empty when they only repeat the
// address, and at most MaxLinkTitle characters, cut at a word.
func title(words, u string) string {
	if words == "" {
		return ""
	}
	w := strings.ToLower(words)
	if strings.HasPrefix(w, "http://") || strings.HasPrefix(w, "https://") {
		return ""
	}
	addr := strings.ToLower(bareAddress(u))
	w = strings.TrimSuffix(strings.TrimPrefix(w, "www."), "/")
	if strings.Contains(w, ".") && !strings.Contains(w, " ") && strings.HasPrefix(addr, w) {
		return ""
	}
	return cut(words, MaxLinkTitle)
}

// bareAddress is an address without its scheme, a leading "www." and a
// trailing slash, query and fragment included.
func bareAddress(u string) string {
	u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	return strings.TrimSuffix(strings.TrimPrefix(u, "www."), "/")
}

// shownAddress is how a bare address reads in a line: its host and path,
// never its query or fragment.
func shownAddress(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return bareAddress(raw)
	}
	return strings.TrimSuffix(strings.TrimPrefix(u.Host, "www.")+u.EscapedPath(), "/")
}

// around is the words around a place in a line: the whole line when it is
// short, else MaxLinkContext characters from a little before it, cut at
// words, with an ellipsis where words were left out.
func around(line []rune, at int) string {
	if len(line) <= MaxLinkContext {
		return strings.TrimSpace(string(line))
	}
	start := max(0, at-MaxLinkContext/3)
	end := min(len(line), start+MaxLinkContext)
	if end == len(line) {
		start = len(line) - MaxLinkContext
	}
	if start > 0 {
		if i := indexRune(line[start:end], ' '); i >= 0 && start+i < at {
			start += i + 1
		}
	}
	if end < len(line) {
		if i := lastIndexRune(line[start:end], ' '); i > 0 {
			end = start + i
		}
	}
	s := strings.TrimSpace(string(line[start:end]))
	if start > 0 {
		s = "…" + s
	}
	if end < len(line) {
		s += "…"
	}
	return s
}

// cut keeps at most n characters of s, cut at a word, with an ellipsis.
func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	r = r[:n]
	if i := lastIndexRune(r, ' '); i > n/2 {
		r = r[:i]
	}
	return strings.TrimSpace(string(r)) + "…"
}

func indexRune(rs []rune, r rune) int {
	for i, x := range rs {
		if x == r {
			return i
		}
	}
	return -1
}

func lastIndexRune(rs []rune, r rune) int {
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i] == r {
			return i
		}
	}
	return -1
}
