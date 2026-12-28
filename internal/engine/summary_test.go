package engine

import "testing"

// A run without a receipt takes its summary from the agent's first line.
// That line is markdown; the summary is read as plain text everywhere, so it
// keeps the words and drops the marks (seen on real Hermes runs).
func TestFirstLineIsPlainText(t *testing.T) {
	tests := []struct{ in, want string }{
		{"Done. Rebuilt ./build.", "Done. Rebuilt ./build."},
		{"**Done.** Opened [the PR](https://github.com/o/r/pull/7) for `api`.", "Done. Opened the PR for api."},
		{"## Daily digest\nThree new issues.", "Daily digest"},
		{"- Labeled 6 emails\n- Drafted 2 replies", "Labeled 6 emails"},
		{"> Quoted from Dana: ship it", "Quoted from Dana: ship it"},
		{"1. First step done", "First step done"},
		{"__Heads up__: *disk* is at 96%", "Heads up: disk is at 96%"},
		{"See https://example.com/a_b_c for more", "See https://example.com/a_b_c for more"},
		{"\n\n  First real line  \nsecond", "First real line"},
		{"![chart](https://x/c.png) Weekly numbers", "chart Weekly numbers"},
	}
	for _, tt := range tests {
		if got := firstLine(tt.in); got != tt.want {
			t.Errorf("firstLine(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
