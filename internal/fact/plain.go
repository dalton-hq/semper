package fact

import (
	"regexp"
	"strings"
)

var (
	mdBlock     = regexp.MustCompile(`^(?:#{1,6}\s+|>\s?|[-*+]\s+|\d{1,3}[.)]\s+)`)
	plainLink   = regexp.MustCompile(`!?\[([^\]]*)\]\([^)\s]*\)`)
	mdStrong    = regexp.MustCompile(`\*\*([^*]+)\*\*|__([^_]+)__`)
	mdEmStar    = regexp.MustCompile(`(^|[\s(])\*([^*\s](?:[^*]*[^*\s])?)\*`)
	mdEmUnder   = regexp.MustCompile(`(^|[\s(])_([^_\s](?:[^_]*[^_\s])?)_([\s.,;:!?)]|$)`)
	mdCode      = regexp.MustCompile("`([^`]+)`")
	extraSpaces = regexp.MustCompile(`\s{2,}`)
)

// PlainLine is one line of markdown as the words a person reads: a summary is
// shown as plain text everywhere, so it keeps the words and drops the marks.
func PlainLine(line string) string {
	for {
		next := mdBlock.ReplaceAllString(line, "")
		if next == line {
			break
		}
		line = next
	}
	line = plainLink.ReplaceAllString(line, "$1")
	line = mdStrong.ReplaceAllString(line, "$1$2")
	line = mdEmStar.ReplaceAllString(line, "$1$2")
	line = mdEmUnder.ReplaceAllString(line, "$1$2$3")
	line = mdCode.ReplaceAllString(line, "$1")
	return strings.TrimSpace(extraSpaces.ReplaceAllString(line, " "))
}
