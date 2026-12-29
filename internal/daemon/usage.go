package daemon

import (
	"strconv"
	"strings"

	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/askmodel"
	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/botconn"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/hook/mailbox"
	"github.com/dalton-hq/semper/internal/official"
	"github.com/dalton-hq/semper/internal/poller"
	"github.com/dalton-hq/semper/internal/provider/claude"
	"github.com/dalton-hq/semper/internal/provider/claudedesktop"
	mcpconn "github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/hermes"
	"github.com/dalton-hq/semper/internal/provider/routines"
	"github.com/dalton-hq/semper/internal/relay"
	relayclient "github.com/dalton-hq/semper/internal/relay/client"
	"github.com/dalton-hq/semper/internal/siteicon"
	cftunnel "github.com/dalton-hq/semper/internal/tunnel"
	"github.com/dalton-hq/semper/internal/usage"
	"github.com/dalton-hq/semper/internal/versioncheck"
)

// What Semper keeps and opens on this computer, and what the desktop app's
// Electron fetches by itself, for Settings, Usage (DECISIONS 183).

// ThisComputerTool is the id of what Semper keeps and opens on this computer.
const ThisComputerTool = "this-computer"

// ThisComputer is Semper's home folder, its local server and its socket.
// port is the one the daemon listens on.
func ThisComputer(port int) usage.Tool {
	home := "~/" + config.Current.Home
	addr := "127.0.0.1:" + strconv.Itoa(port)
	return usage.Tool{
		ID:      ThisComputerTool,
		Name:    "This computer",
		Section: usage.Computer,
		Inbound: []usage.Inbound{
			{Address: addr, Who: "Your browser and the desktop app, on this computer only. Semper binds 127.0.0.1, so nothing beyond this computer can reach it.",
				Key: "A one-time sign-in link (valid 60 s, once) gives the browser a cookie and gives Semper's page a key. Every call needs both, and the right Host and Origin. " +
					"A browser shows a cookie to every server on this computer, so the cookie alone opens nothing."},
			{Address: home + "/" + config.Current.Socket, Who: "semper open, duty, group, ask and doctor in the terminal.",
				Key: "It needs nothing more: the file is yours alone (0600), in a folder only you can open."},
		},
		Files: []usage.File{
			{Path: home, What: "Semper's folder, only you can open it (0700). SEMPER_HOME moves it.", Kept: true},
			{Path: home + "/" + config.Current.DB, What: "Everything Semper read from your agents and every command you gave, in one SQLite file.", Kept: true},
			{Path: home + "/session.key", What: "What Semper makes each page's key from. Only you can read it (0600), and it opens nothing without a browser's cookie.", Kept: true},
			{Path: home + "/config.toml", What: "Your settings and which sign-ins you picked. Never a key or a token.", Kept: true},
			{Path: home + "/attachments", What: "Files you attached to a message, kept " + strconv.Itoa(int(attach.Keep.Hours()/24)) + " days.", Kept: true},
			{Path: home + "/logs/semper.log", What: "The daemon's warnings, when the desktop app runs it. Secrets are redacted.", Kept: true},
		},
		Note: "Semper sends no telemetry, analytics or crash reports, and installs no update without your click.",
	}
}

// SpellcheckTool is the id of the desktop app's spellchecker.
const SpellcheckTool = "spellcheck"

// Spellcheck is what the desktop app's spellchecker fetches. Electron does
// it, not Semper's code, so no counter counts it. usage_test.go checks the
// desktop app still turns the spellchecker on, and sets no other address.
func Spellcheck() usage.Tool {
	return usage.Tool{
		ID:          SpellcheckTool,
		Name:        "Desktop app spellchecker",
		Section:     usage.Semper,
		DesktopOnly: true,
		OS:          []string{"windows", "linux"},
		Connects: "Electron's spellchecker, which the desktop app's window turns on. On Windows and Linux it uses Hunspell dictionaries, " +
			"which Electron downloads from Google's servers by default. On macOS it uses the system's spellchecker and downloads nothing.",
		Hosts: []usage.Host{{Host: "Google's dictionary servers (Electron's default)", What: "A request for your language's dictionary. Electron's documentation says the words you type are not sent."}},
		Reads: []usage.Call{{Key: "GET <language dictionary>", What: "The dictionary for your language.", When: "When the window opens and the dictionary is not on this computer yet.", Uncounted: true}},
		Note:  "Electron makes this request, not Semper's code, so Semper cannot count it.",
	}
}

// AppUpdateTool is the id of the desktop app's own update.
const AppUpdateTool = "app-update"

// AppUpdate is what the desktop app fetches to update itself (DECISIONS 406).
// The app does it (apps/desktop/src/update.ts and updater.ts), not the daemon,
// so no counter counts it. usage_test.go ties the hosts, the headers and the
// click to that code.
func AppUpdate(goos, version string) usage.Tool {
	cache := "~/Library/Caches"
	switch goos {
	case "windows":
		cache = "~/AppData/Local"
	case "linux":
		cache = "~/.cache"
	}
	return usage.Tool{
		ID:          AppUpdateTool,
		Name:        "Desktop app update",
		Section:     usage.Semper,
		DesktopOnly: true,
		Connects: "HTTPS to Semper's releases on GitHub, with no credential and no cookie. GitHub sends a download on to its file servers. " +
			"The app follows it only there, and refuses every other address.",
		Hosts: []usage.Host{
			{Host: "github.com", What: "Requests for Semper's newest release and its files. Nothing about you or your agents."},
			{Host: "*.githubusercontent.com", What: "The download itself, from GitHub's file servers."},
		},
		SignIn: "None.",
		Reads: []usage.Call{
			{Key: "GET /dalton-hq/semper/releases", What: "Which release is the newest, and its list of files with their sizes and checksums.",
				When: "When the release check finds a newer Semper, and again an hour after a try that failed.", Uncounted: true},
			{Key: "GET /dalton-hq/semper/releases/download/<version>/<file>", What: "The new app. After the first update, only the parts that changed where the system allows it.",
				When: "Right after that, once for each release. It installs only when you click Restart to update.", Uncounted: true},
		},
		Never: []usage.Never{
			{Key: "Install by itself", Why: "Closing Semper installs nothing. Only your click does."},
			{Key: "An id for this computer", Why: "electron-updater makes one and would send it. The app takes it out of every request."},
			{Key: "A development build, or an app Homebrew installed", Why: "They do not update themselves."},
		},
		Identity:     []usage.Header{{Name: "User-Agent", Value: "semper/" + version}},
		IdentityNote: "Semper and this version, and nothing about your computer.",
		Files:        []usage.File{{Path: cache + "/semper-desktop-updater", What: "The newest download, so the next one can fetch only what changed.", Kept: true}},
		Note:         "Check for new versions, in Settings, Version, turns it off too. The app makes these requests, not the daemon, so Semper does not count them.",
	}
}

// UsageTools is every tool Semper uses or talks to, in the page's order:
// the agent platforms as Connections lists them (the five first, then what
// the page folds under More platforms, DECISIONS 280), Semper's own
// requests, then this computer. goos picks each system's folders, and goos
// and goarch the cloudflared Get cloudflared downloads; version is this Semper's,
// as its User-Agents say it; port is the local server's, officialPort the
// official mode's MCP server's (0 for its default); relayDomain is the
// Semper relay's ("" for relay.DefaultDomain, shown as relay.ShownDomain
// while that is empty).
func UsageTools(goos, goarch, version string, port, officialPort int, relayDomain string) []usage.Tool {
	if relayDomain == "" {
		relayDomain = relay.Shown(relay.DefaultDomain)
	}
	c := poller.UsageCadence()
	return []usage.Tool{
		official.Usage(officialPort, version),
		hermes.Usage(c),
		official.ConnectorUsage(mcpconn.Duet, officialPort, version),
		official.ConnectorUsage(mcpconn.Dots, officialPort, version),
		official.ConnectorUsage(mcpconn.Muse, officialPort, version),
		official.ConnectorUsage(mcpconn.Rakazo, officialPort, version),
		claude.Usage(c),
		routines.Usage(),
		claudedesktop.Usage(goos, c),
		official.ConnectorUsage(mcpconn.Other, officialPort, version),
		versioncheck.Usage(version),
		relayclient.Usage(relayDomain, version),
		cftunnel.Usage(goos, goarch, doorPort(officialPort), version),
		siteicon.Usage(version),
		mailbox.Usage(),
		askmodel.AnthropicUsage(),
		askmodel.LocalUsage(),
		askmodel.CodexUsage(),
		botconn.Usage(),
		AppUpdate(goos, version),
		Spellcheck(),
		ThisComputer(port),
	}
}

// usageWhere is where this Semper keeps its things for Settings, Usage: what
// the CLI said, with the hooks door's port as set (DECISIONS 272).
func usageWhere(o Options) usage.Where {
	w := o.UsageWhere
	if o.Hooks != nil && o.Hooks.Port != 0 {
		w.HooksPort = o.Hooks.Port // -1: a free port, the demo's
	}
	return w
}

// versionOf is the running version as the check shows it, "dev" without one.
func versionOf(v api.Versions) string {
	if v == nil {
		return versioncheck.Shown("")
	}
	return v.Status().Version
}

// officialPort is the port official mode's MCP server is set to, 0 for its
// default, for the page's inbound line.
func officialPort(o *OfficialOptions) int {
	if o == nil || o.Store == nil {
		return 0
	}
	st, err := o.Store.Load()
	if err != nil {
		return 0
	}
	return st.Port
}

// doorPort is the door's port: officialPort, or the default when it is 0.
func doorPort(officialPort int) int {
	if officialPort == 0 {
		return official.DefaultPort
	}
	return officialPort
}

// relayDomainOf is the relay's domain the connector is set to, "" for the
// default, for the page's hosts.
func relayDomainOf(o *OfficialOptions) string {
	if o == nil || o.Connector == nil || o.Connector.Store == nil {
		return ""
	}
	st, err := o.Connector.Store.Load()
	if err != nil {
		return ""
	}
	return cleanDomain(st.RelayDomain)
}

// cleanDomain is a relay domain as config.toml may write it, in the form
// the relay names it.
func cleanDomain(d string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d), "."))
}
