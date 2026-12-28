// Package suggest holds Suggested tasks' words and reader (DECISIONS 260 to
// 265). The person asks an agent to suggest a few tasks; an agent that calls
// Semper answers through the semper_suggest tool, and an agent Semper messages
// answers in lines Semper reads from its reply. Pure: no clock, no I/O, the
// same reply always reads the same.
package suggest

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dalton-hq/semper/internal/fact"
)

// Ask is what Suggest tasks sends, always in these words.
const Ask = "Look at what we've been working on in this channel and suggest a few tasks you could take on next. Add them to Suggested."

// ToolLine follows Ask for an agent that calls Semper's tools.
const ToolLine = "Call semper_suggest with them."

// FormatLine follows Ask for an agent Semper messages: the lines Read reads.
const FormatLine = "Write each task on its own line as: Suggested: <title> - <why>"

// StartPrefix starts the message Start sends.
const StartPrefix = "Go ahead with this task: "

// Caps, in characters, on what Semper keeps of a task, from the tool or a reply.
const (
	MaxTasks = 5
	MaxTitle = 120
	MaxWhy   = 280
	MaxFor   = 80
)

// Task is one suggestion: what to do, and why.
type Task struct {
	Title string `json:"title"`
	Why   string `json:"why,omitempty"`
}

// Prompt is the whole message for one agent: Ask, then the line for how it
// answers. tool: the agent calls Semper (the connector, Grok Bot official).
func Prompt(tool bool) string {
	if tool {
		return Ask + "\n" + ToolLine
	}
	return Ask + "\n" + FormatLine
}

// StartText is what Start sends to the agent that suggested the task.
func StartText(title, why string) string {
	title, why = strings.TrimSpace(title), strings.TrimSpace(why)
	s := StartPrefix + title
	if !strings.HasSuffix(title, ".") && !strings.HasSuffix(title, "!") && !strings.HasSuffix(title, "?") {
		s += "."
	}
	if why != "" {
		s += " " + why
	}
	return s
}

// Key is what makes two titles the same task: case, spaces and a final stop aside.
func Key(title string) string {
	f := strings.Fields(strings.ToLower(title))
	return strings.TrimRight(strings.Join(f, " "), ".")
}

// Text is one line of untrusted text as Semper keeps it: control characters
// and terminal escapes removed, one line, trimmed, cut to max characters.
func Text(s string, max int) string {
	s = strings.Join(strings.Fields(fact.Sanitize(s)), " ")
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:max-1])) + "…"
}

var (
	// What agents put before a line: a quote, a heading, a bullet, a number.
	lead = regexp.MustCompile(`^\s*(?:>\s*)*(?:#{1,6}\s+)?(?:[-*•+]\s+|\(?\d{1,2}[.)]\s+)?`)
	// The label, with the bold or italic agents wrap it in.
	label = regexp.MustCompile(`(?i)^(?:\*\*|__|\*|_)?suggested(?:\*\*|__|\*|_)?\s*:(?:\*\*|__|\*|_)?\s*`)
	// Emphasis and code marks inside a title or a why.
	marks = strings.NewReplacer("**", "", "__", "", "`", "")
	fence = regexp.MustCompile("^\\s{0,3}(```|~~~)")
)

// Read finds the tasks in a reply: lines that start with "Suggested:", with
// the bullets, numbers, quotes and bold agents add, skipping code blocks. At
// most MaxTasks, each title at most MaxTitle characters and each why at most
// MaxWhy; a title seen before in the reply is left out. A reply with none
// gives none: the agent answered in its own words.
func Read(reply string) []Task {
	var out []Task
	seen := map[string]bool{}
	inFence := ""
	for _, line := range strings.Split(reply, "\n") {
		line = strings.TrimRight(line, "\r")
		if m := fence.FindStringSubmatch(line); m != nil {
			switch {
			case inFence == "":
				inFence = m[1]
			case inFence == m[1]:
				inFence = ""
			}
			continue
		}
		if inFence != "" {
			continue
		}
		rest := lead.ReplaceAllString(fact.Sanitize(line), "")
		loc := label.FindStringIndex(rest)
		if loc == nil {
			continue
		}
		title, why := split(rest[loc[1]:])
		title, why = clean(title, MaxTitle), clean(why, MaxWhy)
		if title == "" || title == "<title>" || seen[Key(title)] {
			continue
		}
		seen[Key(title)] = true
		out = append(out, Task{Title: title, Why: why})
		if len(out) == MaxTasks {
			break
		}
	}
	return out
}

// split cuts "<title> - <why>" at its first spaced hyphen, en dash or em dash.
func split(s string) (string, string) {
	s = " " + s
	cut := -1
	sepLen := 0
	for _, sep := range []string{" - ", " – ", " — "} {
		if i := strings.Index(s, sep); i >= 0 && (cut < 0 || i < cut) {
			cut, sepLen = i, len(sep)
		}
	}
	// A title that is only a dash and words ("- only a why") has no title.
	if t := strings.TrimSpace(s); strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "– ") || strings.HasPrefix(t, "— ") {
		return "", ""
	}
	if cut < 0 {
		return s, ""
	}
	return s[:cut], s[cut+sepLen:]
}

// clean takes emphasis and code marks out and keeps the words as text.
func clean(s string, max int) string {
	s = marks.Replace(s)
	s = strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || r == '*' || r == '_' })
	return Text(s, max)
}
