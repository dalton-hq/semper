package tunnel

import (
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/ident"
	"github.com/dalton-hq/semper/internal/usage"
)

// UsageTool is the tunnel's id in Settings, Usage (DECISIONS 183, 282):
// the download and every read of the address count under it.
const UsageTool = "tunnel"

// DownloadCall is the one download, as Settings, Usage names it.
const DownloadCall = "GET https://" + ReleaseHost + ReleasePath + "<this computer's file>"

// Usage is what Semper's own tunnel does, for Settings, Usage: the program
// it runs, the download and its pinned hash, the metrics port, and that
// Cloudflare can read the connector's traffic. goos and goarch pick the
// pinned file; door is the connector's port; version is this Semper's.
func Usage(goos, goarch string, door int, version string) usage.Tool {
	home := "~/" + config.Current.Home
	d := DoorFor(goos, home, door)
	where := "a private socket in the Semper home that only you can open, so the tunnel leads to no one while Semper is closed"
	if d.Socket == "" {
		where = "127.0.0.1"
	}
	file, hash := "no file for this computer", "none"
	if a, ok := AssetFor(goos, goarch); ok {
		file, hash = a.Name, a.SHA256
	}
	return usage.Tool{
		ID:      UsageTool,
		Name:    "Cloudflare tunnel",
		Section: usage.Semper,
		Connects: "While the Semper connector is on with Semper's tunnel as its door (the default while the Semper relay is not live), Semper runs " +
			"cloudflared, Cloudflare's tunnel program, as its own process: " + Command(d, home) + ". " +
			"cloudflared opens a Cloudflare quick tunnel, with no account, from <name>.trycloudflare.com to Semper's door: " + where + ". " +
			"Cloudflare ends TLS, so it can read everything that passes through: paths, tool calls, what your agents report, " +
			"the match word, the request to connect and the tokens Semper issues. cloudflared runs in its own process group, so quitting or updating Semper leaves it running " +
			"and the address stays; Turn off, or another door, stops it. Off while the connector is off or uses another door.",
		Hosts: []usage.Host{
			{Host: ReleaseHost + ":443", What: "Get cloudflared, once, when you click it: cloudflared " + Version + ", " + file + ", from Cloudflare's own releases. " +
				"No credential, no cookie."},
			{Host: AssetHost + ":443", What: "Where GitHub redirects that download, the only place Semper follows it to. Semper keeps the file only when its SHA-256 is " +
				hash + ", written in Semper's code."},
			{Host: "Cloudflare: api.trycloudflare.com and Cloudflare's network", What: "cloudflared, not Semper, asks for the quick tunnel and keeps it open, " +
				"carrying each platform's calls to the door. Cloudflare ends TLS there."},
		},
		SignIn: "No account and no key: a quick tunnel needs none. Nothing of Semper's sign-in goes to Cloudflare or GitHub.",
		Reads: []usage.Call{
			{Key: MetricsCall, What: "The tunnel's address, from cloudflared's own metrics endpoint on this computer.",
				When: "Every " + usage.Duration(DefaultPoll) + " while it starts, and once when Semper starts again and finds the tunnel from before."},
			{Key: ReadyCall, What: "Whether the tunnel holds a connection to Cloudflare, from the same endpoint.",
				When: "Once " + usage.Every(DefaultWatch) + " while it runs."},
			{Key: DownloadCall, What: "cloudflared " + Version + " for this computer, checked against its SHA-256 before it is kept.",
				When: "When you click Get cloudflared, and cloudflared is not on this computer."},
		},
		Never: []usage.Never{
			{Key: "Another cloudflared release, or a file with another hash", Why: "Semper keeps only the pinned file whose SHA-256 matches."},
			{Key: "A credential or a cookie to GitHub or Cloudflare", Why: "The download and the tunnel need none."},
			{Key: "A redirect anywhere but " + AssetHost, Why: "Semper follows no other."},
			{Key: "cloudflared's updater", Why: "Semper runs it with --no-autoupdate."},
		},
		Identity:     []usage.Header{{Host: ReleaseHost, Name: "User-Agent", Value: ident.UserAgent(version)}},
		IdentityNote: "The download names Semper in its User-Agent. cloudflared names itself.",
		Inbound: []usage.Inbound{{Address: "https://<name>.trycloudflare.com/mcp/*",
			Who: "Agents' platforms, through Cloudflare and cloudflared, to the door on this computer: the same door and the same sign-in as the relay's.",
			Key: "Each call needs an access token Semper issued. Cloudflare can read it on the way."}},
		Files: []usage.File{
			{Path: home + "/bin/" + BinName(goos), What: "cloudflared, when Semper downloaded it. One on your PATH or from Homebrew is used first.", Kept: true},
			{Path: home + "/" + RecordFile, What: "The tunnel's pid, metrics port, door and address, so a restart of Semper finds it again. Never a secret.", Kept: true},
			{Path: home + "/" + ConfigFile, What: "Where cloudflared sends the tunnel's calls: the door, and nothing else. Never a secret.", Kept: true},
			{Path: home + "/" + LogFile, What: "cloudflared's own output, started fresh with each tunnel. Semper reads it only to tell Cloudflare's 429 apart, " +
				"and a tunnel Cloudflare deleted (\"Tunnel not found\").", Kept: true},
		},
		Note: "When Cloudflare answers 429 Too Many Requests, Semper waits 30 s, 1 min, 2 min, then every 2 min. If the tunnel stops, Semper starts a new one, " +
			"and its address changes: the setup says to give the platform the new one. If it loses its connection to Cloudflare (a sleep, a lost network), " +
			"Semper waits for it to come back with the same address. It starts a new one when cloudflared's log says Cloudflare deleted it, " +
			"or after " + usage.Duration(DefaultDeadAfter) + " awake with no connection.",
	}
}
