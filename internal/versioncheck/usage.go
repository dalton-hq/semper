package versioncheck

import (
	"context"
	"slices"

	"github.com/dalton-hq/semper/internal/usage"
)

// UsageTool is what the check counts under in Settings, Usage (DECISIONS 183).
const UsageTool = "version-check"

// latestRoute is the one call, as the page names it.
const latestRoute = "GET " + LatestPath

// Usage is what the check does, for the page. version is this Semper's, as
// its User-Agent says it.
func Usage(version string) usage.Tool {
	t := usage.Tool{
		ID:       UsageTool,
		Name:     "GitHub release check",
		Section:  usage.Semper,
		Connects: "One request to GitHub's public API, with no credential and no cookie. A redirect is never followed.",
		Hosts:    []usage.Host{{Host: Host, What: "A request for Semper's newest release. Nothing about you or your agents."}},
		SignIn:   "None.",
		Reads: []usage.Call{{Key: latestRoute, What: "Semper's newest published release, never a draft or a pre-release, and any line in its notes that starts " +
			OffKey + ": the remote off switch, which turns a provider off in every Semper that checks, until a later release drops the line.",
			When: usage.Duration(DefaultFirstDelay) + " after Semper starts, then at most " + usage.Every(DefaultEvery) + " (it looks " + usage.Every(DefaultTick) + "), and when you press Check now."}},
		Never: []usage.Never{
			{Key: "A credential, a cookie, a query", Why: "The request carries only the two headers below."},
			{Key: "A development build, the demo", Why: "They do not check."},
		},
		IdentityNote: "Its User-Agent names Semper and this version.",
		Note:         "Check for new versions, in Settings, Version, turns it off. config.toml keeps the switch. While it is off, the remote off switch cannot reach this Semper.",
	}
	req, err := (&Client{url: LatestURL, ua: UserAgent(version)}).request(context.Background())
	if err == nil {
		for _, k := range slices.Sorted(func(yield func(string) bool) {
			for k := range req.Header {
				if !yield(k) {
					return
				}
			}
		}) {
			t.Identity = append(t.Identity, usage.Header{Name: k, Value: req.Header.Get(k)})
		}
	}
	return t
}
