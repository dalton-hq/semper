package localbot

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
	"github.com/dalton-hq/semper/internal/secrets"
)

// clean is a program's output as Semper may show it: no terminal codes, a
// progress line as it ended, and no line that looks like a secret.
func clean(s string) string {
	s = fact.Sanitize(overwritten(strings.ReplaceAll(s, "\r\n", "\n")))
	return strings.TrimSpace(secrets.HideLines(s))
}

// overwritten keeps, of a line that a program wrote over with carriage
// returns, what stood there last.
func overwritten(s string) string {
	if !strings.Contains(s, "\r") {
		return s
	}
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		parts := strings.Split(strings.TrimRight(l, "\r"), "\r")
		lines[i] = parts[len(parts)-1]
	}
	return strings.Join(lines, "\n")
}

func runes(s string) int { return utf8.RuneCountInString(s) }

// clip cuts s to max characters, with … where it was cut.
func clip(s string, max int) string {
	if runes(s) <= max {
		return s
	}
	return strings.TrimSpace(string([]rune(s)[:max-1])) + "…"
}

// line is s in one line.
func line(s string) string { return strings.Join(strings.Fields(s), " ") }

// lastLine is the last line of s with something in it.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := line(lines[i]); strings.IndexFunc(l, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) >= 0 && l != secrets.LeftOut {
			return l
		}
	}
	return ""
}

// tailOf is the end of s, whole lines, in at most max characters.
func tailOf(s string, max int) string {
	if runes(s) <= max {
		return s
	}
	r := []rune(s)
	cut := string(r[len(r)-max+2:])
	if i := strings.IndexByte(cut, '\n'); i >= 0 && i < len(cut)-1 {
		cut = cut[i+1:]
	}
	return "…\n" + cut
}

// answerParts puts what a command said into a report: its first line as the
// one line, and the rest under it, so the two read as it was said. A long
// first line is cut there and stands whole below.
func answerParts(s string) (summary, details string) {
	first, rest, _ := strings.Cut(s, "\n")
	first, rest = strings.TrimSpace(first), strings.TrimSpace(rest)
	if runes(first) <= normalize.MaxSummary {
		return first, clip(rest, normalize.MaxDetails)
	}
	// Up to the end of the last sentence that fits.
	r := []rune(first)
	for i := normalize.MaxSummary - 1; i > 40; i-- {
		if strings.ContainsRune(".!?", r[i-1]) && unicode.IsSpace(r[i]) {
			return strings.TrimSpace(string(r[:i])), clip(strings.TrimSpace(strings.TrimSpace(string(r[i:]))+"\n\n"+rest), normalize.MaxDetails)
		}
	}
	return clip(first, normalize.MaxSummary), clip(s, normalize.MaxDetails)
}

// Fit is words of any length as a report's details may be.
func Fit(s string) string { return clip(clean(s), normalize.MaxDetails) }

// took is a time in words: "12 seconds", "3 minutes", "2 h 5 min".
func took(d time.Duration) string {
	plural := func(n int, unit string) string {
		if n == 1 {
			return "1 " + unit
		}
		return fmt.Sprintf("%d %ss", n, unit)
	}
	switch s := int(d.Round(time.Second).Seconds()); {
	case s < 1:
		return "less than a second"
	case s < 60:
		return plural(s, "second")
	case s < 3600:
		return plural(int(d.Round(time.Minute).Minutes()), "minute")
	default:
		m := int(d.Round(time.Minute).Minutes())
		if m%60 == 0 {
			return plural(m/60, "hour")
		}
		return fmt.Sprintf("%d h %d min", m/60, m%60)
	}
}
