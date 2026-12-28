package askmodel

import (
	"strings"
	"testing"

	"github.com/dalton-hq/semper/internal/ask"
)

func TestParseAnswerKeepsOnlyRefsTheToolsReturned(t *testing.T) {
	r := newRefs()
	r.add(refRun, "r1", ask.Row{RunID: "r1"})
	r.add(refMsg, "m1", ask.Row{Text: "m1"})
	r.add(refAsk, "i1", ask.Row{InterruptID: "i1"})
	r.add(refMsg, "m2", ask.Row{RunID: "r1"}) // reads as run1 does
	for _, tc := range []struct {
		in, prose string
		rows      int
	}{
		{"blog is done.\nSources: run1, msg1", "blog is done.", 2},
		{"blog is done (run1).\n\n**Sources:** msg1, run1, run1", "blog is done.", 2},
		{"Nothing about that.\nSources: none", "Nothing about that.", 0},
		{"blog is done [run1, ask1] and waits.", "blog is done and waits.", 2},
		{"Made up.\nSources: run9, msg44", "Made up.", 0},
		{"Twice.\nSources: run1, msg2", "Twice.", 1},
		{"No sources line at all.", "No sources line at all.", 0},
		{"Two lists.\nSources: run1\nSources: ask1", "Two lists.\nSources: run1", 1},
		// Small models end their last sentence with it (DECISIONS 365).
		{"The product one goes first. Sources: msg1, run1", "The product one goes first.", 2},
		{"The product one goes first. (Sources: msg1 and run1.)", "The product one goes first.", 2},
		{"Nothing waits. **Sources:** none.", "Nothing waits.", 0},
		{"It read two sources: the site and the docs.", "It read two sources: the site and the docs.", 0},
		{"Its sources: none of them opened.", "Its sources: none of them opened.", 0},
	} {
		prose, rows := parseAnswer(tc.in, r)
		if prose != tc.prose || len(rows) != tc.rows {
			t.Errorf("%q = %q, %d rows; want %q, %d", tc.in, prose, len(rows), tc.prose, tc.rows)
		}
	}
}

func TestDraftHoldsBackTheSourcesLine(t *testing.T) {
	for _, tc := range []struct {
		pieces []string
		want   string
	}{
		{[]string{"Yes. blog ", "is done.\nSou", "rces: run1"}, "Yes. blog is done.\n"},
		{[]string{"Source", "s: run1"}, ""},
		{[]string{"So the ", "launch is on."}, "So the launch is on."},
		{[]string{"Sou", "nds good.\n", "Next."}, "Sounds good.\nNext."},
		{[]string{"Done.\n**Sources:** run1\nmore"}, "Done.\n"},
		{[]string{"Done.\n**", "Sources:** run1"}, "Done.\n"},
		{[]string{"It goes first. Sources: msg1, run1"}, "It goes first."},
		{[]string{"It goes first.", " Sour", "ces:", " ms", "g1, run1"}, "It goes first."},
		{[]string{"Nothing waits. (Sources: no", "ne)"}, "Nothing waits."},
		{[]string{"It read two sources: the", " site and the docs."}, "It read two sources: the site and the docs."},
		{[]string{"It read two sources: ", "a", "nd one site."}, "It read two sources: and one site."},
	} {
		var out strings.Builder
		f := &draftFilter{out: func(s string) { out.WriteString(s) }}
		for _, p := range tc.pieces {
			f.write(p)
		}
		if out.String() != tc.want {
			t.Errorf("%q = %q, want %q", tc.pieces, out.String(), tc.want)
		}
	}
}

func TestTheTimeLimitIsSaidAsItIs(t *testing.T) {
	for where, want := range map[string]string{Anthropic: "The model did not answer in 90 s, so this is Semper's own answer.",
		Local: "The model did not answer in 3 minutes, so this is Semper's own answer."} {
		d, words := TimeLimit(where)
		if got := Fallback(fail(FailTimedOut, "", nil), Setup{Where: where}, words); got != want || (where == Local) != (d == LocalTimeout) {
			t.Errorf("%s: %q, %s", where, got, d)
		}
	}
}

func TestByline(t *testing.T) {
	for _, tc := range []struct {
		tokens int64
		read   bool
		want   string
	}{
		{3240, true, "Answered by Claude Sonnet 5.5 from what Semper has read. About 3,200 tokens."},
		{12, true, "Answered by Claude Sonnet 5.5 from what Semper has read. About 100 tokens."},
		{148700, true, "Answered by Claude Sonnet 5.5 from what Semper has read. About 149,000 tokens."},
		{900, false, "Answered by Claude Sonnet 5.5 without reading Semper's data. About 900 tokens."},
	} {
		if got := Byline("Claude Sonnet 5.5", tc.tokens, tc.read); got != tc.want {
			t.Errorf("%d = %q, want %q", tc.tokens, got, tc.want)
		}
	}
}
