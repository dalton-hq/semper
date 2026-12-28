package receipt

import (
	"slices"
	"strings"
)

const (
	infoString = "semper-receipt"  // info string of a receipt code fence
	linePrefix = "SEMPER-RECEIPT " // fallback: this prefix, then the JSON on one line
)

// The markers skills taught before a rename (DECISIONS 070). A bot keeps the
// skill it was taught until someone updates it, so they are read too. Their
// lines are marked rename:keep, so tools/rename leaves them as they are.
var (
	formerInfoStrings  = []string{"orus-receipt"}  // rename:keep
	formerLinePrefixes = []string{"ORUS-RECEIPT "} // rename:keep
)

// isInfoString reports whether a fence's info string marks a receipt.
func isInfoString(info string) bool {
	return info == infoString || slices.Contains(formerInfoStrings, info)
}

// receiptPrefix returns the receipt line prefix line starts with, if any.
func receiptPrefix(line string) (string, bool) {
	for _, p := range append([]string{linePrefix}, formerLinePrefixes...) {
		if strings.HasPrefix(line, p) {
			return p, true
		}
	}
	return "", false
}

// mayHoldReceipt is a quick check before parsing: whether any marker is in text.
func mayHoldReceipt(text string) bool {
	for _, m := range append(append([]string{infoString, linePrefix}, formerInfoStrings...), formerLinePrefixes...) {
		if strings.Contains(text, m) {
			return true
		}
	}
	return false
}

// span is one receipt in a message: lines [start, end) and the lines that
// hold its JSON.
type span struct {
	start, end int
	body       []string
}

func (s span) payload() string {
	return strings.TrimSpace(strings.Join(s.body, ""))
}

// splitLines cuts text into lines that keep their line endings.
func splitLines(text string) []string {
	var lines []string
	for text != "" {
		i := strings.IndexByte(text, '\n')
		if i < 0 {
			lines = append(lines, text)
			break
		}
		lines = append(lines, text[:i+1])
		text = text[i+1:]
	}
	return lines
}

// bare is a line without its line ending.
func bare(line string) string {
	return strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
}

// findBlocks returns every receipt in the message, in order. Fences follow
// CommonMark: the content of other code blocks is never a receipt, and an
// unclosed fence runs to the end of the message.
func findBlocks(lines []string) []span {
	var blocks []span
	for i := 0; i < len(lines); {
		line := bare(lines[i])
		if f, ok := openingFence(line); ok {
			end := i + 1
			for end < len(lines) && !f.closes(bare(lines[end])) {
				end++
			}
			next := min(end+1, len(lines))
			if isInfoString(f.info) {
				blocks = append(blocks, span{start: i, end: next, body: lines[i+1 : end]})
			}
			i = next
			continue
		}
		if p, ok := receiptPrefix(line); ok {
			blocks = append(blocks, span{start: i, end: i + 1, body: []string{line[len(p):]}})
		}
		i++
	}
	return blocks
}

// fence is an opening code fence.
type fence struct {
	char byte   // '`' or '~'
	n    int    // fence length, 3 or more
	info string // first word of the info string
}

// openingFence reports whether line opens a fenced code block.
func openingFence(line string) (fence, bool) {
	rest, ok := cutIndent(line)
	if !ok || rest == "" || (rest[0] != '`' && rest[0] != '~') {
		return fence{}, false
	}
	f := fence{char: rest[0], n: count(rest, rest[0])}
	if f.n < 3 {
		return fence{}, false
	}
	info := rest[f.n:]
	if f.char == '`' && strings.IndexByte(info, '`') >= 0 {
		return fence{}, false // inline code, not a fence
	}
	if words := strings.Fields(info); len(words) > 0 {
		f.info = words[0]
	}
	return f, true
}

// closes reports whether line closes the code block f opened.
func (f fence) closes(line string) bool {
	rest, ok := cutIndent(line)
	if !ok {
		return false
	}
	n := count(rest, f.char)
	return n >= f.n && strings.Trim(rest[n:], " \t") == ""
}

// cutIndent drops up to three leading spaces. Four or more make an indented
// code block, so ok is false.
func cutIndent(line string) (rest string, ok bool) {
	for i := 0; i < 4; i++ {
		if i == len(line) || line[i] != ' ' {
			return line[i:], true
		}
	}
	return "", false
}

// count is the number of c bytes at the start of s.
func count(s string, c byte) int {
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}
	return n
}

// strip removes the receipt lines. Blank lines left on both sides of a removed
// block fold into one, and trailing white space is trimmed.
func strip(lines []string, blocks []span) string {
	drop := make([]bool, len(lines))
	for _, b := range blocks {
		for i := b.start; i < b.end; i++ {
			drop[i] = true
		}
	}
	var out strings.Builder
	afterBlock, lastBlank := false, true
	for i, line := range lines {
		if drop[i] {
			afterBlock = true
			continue
		}
		blank := strings.TrimSpace(line) == ""
		if blank && afterBlock && lastBlank {
			continue
		}
		out.WriteString(line)
		afterBlock, lastBlank = false, blank
	}
	return strings.TrimRight(out.String(), " \t\r\n")
}
