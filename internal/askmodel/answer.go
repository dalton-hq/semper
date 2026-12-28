package askmodel

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/dalton-hq/semper/internal/ask"
)

// maxSources caps the rows an answer shows.
const maxSources = 8

var (
	// sourcesLine is the answer's last line: "Sources: run3, msg7".
	sourcesLine = regexp.MustCompile(`(?im)^[\s*_]*sources?[\s*_]*:(.*)$`)
	// sourcesTail is the same list at the end of a sentence, where small models
	// write it: refs or "none", and nothing else (DECISIONS 365).
	sourcesTail = regexp.MustCompile(`(?im)[ \t*_(]*\bsources?[ \t*_]*:[ \t*_]*((?:(?:run|msg|ask|out|due|agent)\d{1,4}\b(?:[ \t]*[,;][ \t]*|[ \t]+and[ \t]+|[ \t]+)?)+|none)[ \t.*_)]*$`)
	// sourcesStart is where either may begin, and refStart what follows it.
	sourcesStart = regexp.MustCompile(`(?i)[ \t*_(]*\bsources?[ \t*_]*:[ \t*_]*`)
	refStart     = regexp.MustCompile(`^(?:(?:run|msg|ask|out|due|agent)\d|none\b)`)
	// refWord is one ref, wherever it is written.
	refWord = regexp.MustCompile(`(?i)\b(run|msg|ask|out|due|agent)(\d{1,4})\b`)
	// inlineRefs are refs written in brackets in the prose, against the
	// prompt: "(run3)", "[run3, msg2]".
	inlineRefs = regexp.MustCompile(`(?i)\s*[\[(]\s*(?:(?:run|msg|ask|out|due|agent)\d{1,4}\s*[,;]?\s*)+[\])]`)
)

// parseAnswer splits the model's text into the prose a person reads and the
// refs it cites, in order, each once. It keeps only refs a tool returned for
// this question: a ref the model made up is dropped.
func parseAnswer(text string, r *refs) (string, []ask.Row) {
	var cited []string
	all := sourcesLine.FindAllStringSubmatchIndex(text, -1)
	if len(all) == 0 {
		all = sourcesTail.FindAllStringSubmatchIndex(text, -1)
	}
	if len(all) > 0 {
		last := all[len(all)-1]
		cited = append(cited, refWord.FindAllString(text[last[2]:last[3]], -1)...)
		text = text[:last[0]] + text[last[1]:]
	}
	for _, m := range inlineRefs.FindAllString(text, -1) {
		cited = append(cited, refWord.FindAllString(m, -1)...)
	}
	prose := strings.TrimSpace(inlineRefs.ReplaceAllString(text, ""))
	seen := map[string]bool{}
	var rows []ask.Row
	for _, c := range cited {
		row, ok := r.row(c)
		if !ok || len(rows) == maxSources {
			continue
		}
		// A run and its message can read the same: one row says it once.
		k := strings.Join([]string{row.BotKey, row.RunID, row.InterruptID, row.URL, row.Text}, "\x00")
		if seen[k] {
			continue
		}
		seen[k] = true
		rows = append(rows, row)
	}
	return prose, rows
}

// draftFilter passes the answer's text on as it is written, holding back the
// "Sources:" list, which the final answer turns into rows.
type draftFilter struct {
	out     func(string)
	pending string // the end of the text, while it may still become the list
	held    bool   // the list began: nothing more goes out
	mid     bool   // what went out last did not end its line
}

func (f *draftFilter) write(s string) {
	if f.out == nil || f.held {
		return
	}
	f.pending += s
	at, begun := sourcesAt(f.pending, f.mid)
	if at > 0 {
		f.out(f.pending[:at])
		f.mid = f.pending[at-1] != '\n'
	}
	f.pending = f.pending[at:]
	if begun {
		f.held, f.pending = true, ""
	}
}

// sourcesAt is where in the text the list of refs starts, or may start once
// more is written, and whether it did. Without one it is the text's end. mid:
// the text goes on in the middle of a line.
func sourcesAt(p string, mid bool) (at int, begun bool) {
	for _, m := range sourcesStart.FindAllStringIndex(p, -1) {
		rest := strings.ToLower(p[m[1]:])
		opens := m[0] == 0 && !mid || m[0] > 0 && p[m[0]-1] == '\n'
		if opens || refStart.MatchString(rest) {
			return m[0], true
		}
		for _, w := range []string{"run", "msg", "ask", "out", "due", "agent", "none"} {
			if strings.HasPrefix(w, rest) {
				return m[0], false // too short to tell
			}
		}
	}
	word := strings.LastIndexAny(p, " \t\n*_(") + 1
	at = len(strings.TrimRight(p[:word], " \t*_("))
	if w := strings.ToLower(p[word:]); (w != "" || strings.ContainsAny(p[at:], "*_(")) && (strings.HasPrefix("sources:", w) || strings.HasPrefix("source:", w)) {
		return at, false
	}
	return len(p), false
}

// Byline is the line under a model's answer (DESIGN 7.2): who answered, from
// what, and about how many tokens.
func Byline(modelName string, tokens int64, read bool) string {
	from := "from what Semper has read"
	if !read {
		from = "without reading Semper's data"
	}
	return fmt.Sprintf("Answered by %s %s. About %s tokens.", modelName, from, roundTokens(tokens))
}

func roundTokens(n int64) string {
	switch {
	case n < 100:
		n = 100
	case n < 10000:
		n = (n + 50) / 100 * 100
	default:
		n = (n + 500) / 1000 * 1000
	}
	return thousands(n)
}

// thousands writes 12345 as "12,345".
func thousands(n int64) string {
	s := fmt.Sprint(n)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// RoomWords says how much a model with too little room can read ("4,096
// tokens"), and how to give it more (FailRoom).
func RoomWords(err error) (room, raise string) {
	var e *Error
	if !errors.As(err, &e) || e.Kind != FailRoom {
		return "", ""
	}
	where := "the model server's"
	if e.Server != "" {
		where = e.Server + "'s"
	}
	return thousands(e.Room) + " tokens", "Raise the context length in " + where + " settings: 64,000 suits agents."
}

// Fallback says in one sentence why no model answered, so the rules'
// answer shows instead (DESIGN 7.2).
func Fallback(err error, s Setup, limit string) string {
	const ours = ", so this is Semper's own answer."
	if s.Where == Codex {
		if what, todo := CodexTrouble(err, s.Model); todo != "" {
			return what + ours + " " + todo + "."
		} else if what != "" {
			return what + ours
		}
	}
	who := "Anthropic"
	if s.Where == Local {
		who = "The model server at " + s.Host()
	}
	switch KindOf(err) {
	case FailTimedOut:
		return "The model did not answer in " + limit + ours
	case FailAuth:
		return "Anthropic refused the API key" + ours + " Check it in Settings, Ask Semper."
	case FailNoKey:
		return "Semper cannot find the Anthropic API key in the keychain" + ours + " Set it again in Settings, Ask Semper."
	case FailRate:
		return who + " is limiting requests right now" + ours
	case FailBusy:
		return who + " is overloaded right now" + ours
	case FailCredit:
		return "Your Anthropic account is out of credit, or reached its spend limit" + ours + " Fix that in the Claude Console, under Billing."
	case FailModel:
		return "Your Anthropic account cannot use " + Name(s.Model, s.Where) + ours + " Pick another model in Settings, Ask Semper."
	case FailRequest:
		if s.Where == Local {
			return who + " refused the question" + ours + " Check the model's name in Settings, Ask Semper."
		}
		return "Anthropic refused the question" + ours
	case FailRefused:
		return "The model declined to answer" + ours
	case FailCutOff:
		return "The model's answer was cut off" + ours
	case FailTooMuch:
		return "The model read more than Semper allows for one question" + ours
	case FailAnswer:
		return "Semper could not read the model's answer" + ours
	case FailRoom:
		room, raise := RoomWords(err)
		return s.Model + " can read only " + room + " at once, which is too few for this question" + ours + " " + raise
	}
	if s.Where == Local {
		return who + " is not answering" + ours + " Start Ollama or LM Studio and ask again."
	}
	return "Semper could not reach " + s.Host() + ours
}
