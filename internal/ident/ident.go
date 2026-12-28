// Package ident is who Semper says it is to a provider's hosts. It belongs
// to no provider (DECISIONS 180).
package ident

import (
	"regexp"
	"strings"
)

// Homepage is where anyone who sees Semper's requests can read what it is
// and reach the people who make it.
const Homepage = "https://github.com/dalton-hq/semper"

// shownVersion is what a version may look like in the User-Agent: no space
// or control character, so it can never add a header.
var shownVersion = regexp.MustCompile(`^[0-9A-Za-z.+_-]{1,64}$`)

// UserAgent is the User-Agent Semper sends:
// "Semper/0.1.0 (+https://github.com/dalton-hq/semper)". A development build
// says "dev".
func UserAgent(running string) string {
	v := strings.TrimPrefix(running, "v")
	if !shownVersion.MatchString(v) {
		v = "dev"
	}
	return "Semper/" + v + " (+" + Homepage + ")"
}
