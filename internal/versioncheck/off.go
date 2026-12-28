package versioncheck

import (
	"regexp"
	"strings"
)

// The remote off switch (DECISIONS 181). A line of the latest release's
// notes, on its own,
//
//	semper-provider-off: grokbot-official
//	semper-provider-off: grokbot-official: Grok Bot asked us to pause
//	semper-provider-off: claude-duet
//
// turns that provider off in every Semper whose check is on, until a later
// release drops the line. "grokbot-official" is Grok Bot's official mode (its
// webhook sends and its MCP server). Each provider has its own line, and none
// stops another. It lets the people who make Semper keep a promise
// to stop within days, even for an old install. It can only turn a provider
// off: nothing in a release turns anything on, sends anything, or reaches
// past the one GET the check already makes.

// OffKey starts a line that turns a provider off.
const OffKey = "semper-provider-off"

// MaxOffReason is how many characters of a reason Semper keeps.
const MaxOffReason = 200

var offLine = regexp.MustCompile(`(?i)^` + OffKey + `:\s*([a-z0-9-]{1,40})\s*(?::\s*(.*))?$`)

// offLines reads a release's notes and keeps its off lines, one per line as
// "<provider>\t<reason>", in order. Only whole lines count: a mention inside
// a sentence or a list item does not.
func offLines(body string) string {
	var b strings.Builder
	for _, line := range strings.Split(body, "\n") {
		m := offLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		b.WriteString(strings.ToLower(m[1]))
		b.WriteByte('\t')
		b.WriteString(cleanText(m[2], MaxOffReason))
		b.WriteByte('\n')
	}
	return b.String()
}

// ProvidersOff is what the release turns off: provider id to the reason it
// gives, "" when it gives none. Empty when it turns nothing off.
func (r Release) ProvidersOff() map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(r.Off, "\n") {
		if id, reason, ok := strings.Cut(line, "\t"); ok && id != "" {
			out[id] = reason
		}
	}
	return out
}
