package hook

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/dalton-hq/semper/internal/fact"
)

// Untrusted text from outside is cleaned before it is kept or sent: HTML becomes text, hidden text and invisible characters go,
// images become "[image removed]", links stay plain text, and the length is
// capped.

// hidden characters: zero-width, direction controls, the Unicode Tag block
// and variation selectors, which can carry text a person does not see.
func hiddenRune(r rune) bool {
	switch {
	case r >= 0x200b && r <= 0x200f, r >= 0x202a && r <= 0x202e, r >= 0x2060 && r <= 0x2064,
		r >= 0x2066 && r <= 0x2069, r == 0x061c, r == 0xfeff, r == 0x00ad, r == 0x180e,
		r >= 0xfe00 && r <= 0xfe0f, r >= 0xe0000 && r <= 0xe007f, r >= 0xe0100 && r <= 0xe01ef:
		return true
	}
	return false
}

var (
	blankLines = regexp.MustCompile(`\n{3,}`)
	spaces     = regexp.MustCompile(`[ \t\f\v\r]+`)
)

// CleanText removes hidden and control characters and tidies the spacing.
func CleanText(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if hiddenRune(r) {
			return -1
		}
		if r == ' ' {
			return ' '
		}
		return r
	}, s)
	s = fact.Sanitize(strings.ReplaceAll(s, "\r\n", "\n"))
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(spaces.ReplaceAllString(l, " "))
	}
	return strings.TrimSpace(blankLines.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

// HTMLText is the visible text of an HTML body.
func HTMLText(body string) string {
	doc, err := html.Parse(strings.NewReader(body))
	if err != nil {
		return CleanText(body)
	}
	var b strings.Builder
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "head", "template", "noscript", "title", "svg", "iframe", "object":
				return
			case "img":
				b.WriteString(" [image removed] ")
				return
			case "br":
				b.WriteString("\n")
				return
			}
			if hiddenElement(n) {
				return
			}
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == html.ElementNode {
			switch n.Data {
			case "a":
				if href := attr(n, "href"); href != "" && !strings.HasPrefix(strings.ToLower(href), "mailto:") {
					b.WriteString(" (" + href + ")")
				}
			case "p", "div", "li", "tr", "h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "table", "ul", "ol", "section", "article":
				b.WriteString("\n")
			}
		}
	}
	walk(doc)
	return CleanText(b.String())
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

var hiddenStyle = regexp.MustCompile(`(?i)display\s*:\s*none|visibility\s*:\s*hidden|opacity\s*:\s*0(\.0*)?\s*(;|$)|font-size\s*:\s*0(px|pt|em|rem|%)?\s*(;|$)|max-height\s*:\s*0(px)?\s*(;|$)`)

// hiddenElement: text a reader does not see, the kind that carries hidden
// instructions (ShadowLeak).
func hiddenElement(n *html.Node) bool {
	for _, a := range n.Attr {
		switch strings.ToLower(a.Key) {
		case "hidden":
			return true
		case "aria-hidden":
			if strings.EqualFold(a.Val, "true") {
				return true
			}
		case "style":
			if hiddenStyle.MatchString(a.Val) {
				return true
			}
		}
	}
	return false
}

var replyHeader = regexp.MustCompile(`(?i)^(on .{3,200} wrote:|-{2,} ?original message ?-{2,}|-{2,} ?forwarded message ?-{2,}|from: .+ sent: .+)$`)

// NewestMessage cuts quoted history: lines quoted with ">" and everything
// from a reply header ("On ... wrote:") on.
func NewestMessage(text string) string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		t := strings.TrimSpace(l)
		if replyHeader.MatchString(t) {
			break
		}
		if strings.HasPrefix(t, ">") {
			continue
		}
		out = append(out, l)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// Cap keeps at most n characters, cut at a word where it can, and says
// whether it cut.
func Cap(s string, n int) (string, bool) {
	if utf8.RuneCountInString(s) <= n {
		return s, false
	}
	r := []rune(s)[:n]
	cut := string(r)
	if i := strings.LastIndexAny(cut, " \n"); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimSpace(cut) + "...", true
}

// OneLine is a header value as one clean line, capped.
func OneLine(s string, n int) string {
	s, _ = Cap(strings.Join(strings.Fields(CleanText(s)), " "), n)
	return s
}
