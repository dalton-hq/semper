package siteicon

import (
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/ident"
	"github.com/dalton-hq/semper/internal/usage"
)

// DirName is the cache folder's name in Semper's home folder.
const DirName = "siteicons"

// UsageTool is what site icons count under in Settings, Usage (DECISIONS 183).
const UsageTool = "site-icons"

// Usage is what the fetcher does, for the page. version is this Semper's, as
// its User-Agent says it.
func Usage(version string) usage.Tool {
	when := "The first time a link to that site shows, then at most once a week (a site with no icon, once a day)."
	return usage.Tool{
		ID:      UsageTool,
		Name:    "Site icons on links",
		Section: usage.Semper,
		Connects: "A plain request to the site a link points to, or an email address's domain, for the icon the site publishes. It asks the site's registered name only: example.com for a link to notes.example.com. " +
			"Its own client: https only, no cookie, no credential, no proxy, redirects only within the same site, never to an address on this computer or your network, 3 s and 256 KB at most.",
		Hosts:  []usage.Host{{Host: "The site a link in a message points to", What: "A request for its home page and its icon. The site learns that a link to it was shown in Semper, and nothing else."}},
		SignIn: "None.",
		Reads: []usage.Call{
			{Key: routePage, What: "The site's home page, read only up to the end of its head, for the icons it names.", When: when},
			{Key: routeIcon, What: "An icon the page names (<link rel=\"icon\"> or apple-touch-icon), on the same site, kept only if it is an image.", When: when},
			{Key: routeFavicon, What: "The site's /favicon.ico, when the page names none that loads.", When: when},
		},
		Never: []usage.Never{
			{Key: "A favicon service (Google, DuckDuckGo, ...)", Why: "It would learn every link you are shown."},
			{Key: "A cookie, a credential, a referrer", Why: "The request carries only a User-Agent and an Accept header."},
			{Key: "The rest of a link: its path, its query, or the names in front of the site's own", Why: "Only the site's home page and its icon are asked for, so a link an agent wrote cannot carry words out by being shown."},
			{Key: "The demo", Why: "It shows the glyph and asks no site."},
		},
		Identity: []usage.Header{
			{Name: "Accept", Value: "text/html,application/xhtml+xml for the page, image/* for an icon"},
			{Name: "User-Agent", Value: ident.UserAgent(version)},
		},
		IdentityNote: "Its User-Agent names Semper and this version.",
		Files:        []usage.File{{Path: "~/" + config.Current.Home + "/" + DirName, What: "Each site's icon, or the note that it has none, kept a week (a day for none).", Kept: true}},
		Note:         "Show site icons on links, in Settings, Appearance, turns it off: links then show Semper's glyph and no site is asked. config.toml keeps the switch.",
	}
}
