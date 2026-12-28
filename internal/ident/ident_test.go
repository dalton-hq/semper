package ident

import "testing"

// Semper says who it is on every request to Grok Bot's hosts (DECISIONS 180).

func TestUserAgentNamesSemperAndWhereToFindIt(t *testing.T) {
	for _, tc := range []struct{ running, want string }{
		{"", "Semper/dev (+https://github.com/dalton-hq/semper)"},
		{"dev", "Semper/dev (+https://github.com/dalton-hq/semper)"},
		{"v0.1.0", "Semper/0.1.0 (+https://github.com/dalton-hq/semper)"},
		{"0.1.2", "Semper/0.1.2 (+https://github.com/dalton-hq/semper)"},
		{"v0.1.0-3-gabc1234-dirty", "Semper/0.1.0-3-gabc1234-dirty (+https://github.com/dalton-hq/semper)"},
		{"v0.1.0\r\nX-Evil: 1", "Semper/dev (+https://github.com/dalton-hq/semper)"}, // never a header injection
	} {
		if got := UserAgent(tc.running); got != tc.want {
			t.Errorf("UserAgent(%q) = %q, want %q", tc.running, got, tc.want)
		}
	}
}
