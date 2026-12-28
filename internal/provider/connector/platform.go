// Package connector is the Semper connector's platforms (DECISIONS 198):
// every agent platform whose agents add Semper as a custom MCP connector and
// report to it, and, for all but Grok Bot, the adapter that is their way
// back. Grok Bot's official mode keeps its own adapter (internal/provider/
// grokofficial), with its webhook routines; the others hold the person's
// words in Semper until the agent calls semper_answers, and OpenAI dots also
// get a wake-up through MCP Events (DECISIONS 201).
//
// Each platform is its own provider in Semper, so the sidebar, the Inbox and
// threads treat its agents like every other agent. A call says which
// platform it comes from by its path on Semper's door (/mcp, /mcp/duet,
// /mcp/dots, /mcp/muse, /mcp/rakazo, /mcp/other) and by its credential, never by
// an argument the model fills.
package connector

import (
	"net/url"
	"strings"

	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/grokofficial"
)

// Auth is how a platform's calls prove they are the person's.
type Auth string

const (
	// AuthKey: the installation's bearer key, in a header the person pasted
	// (Grok Bot's custom connector headers, DECISIONS 175).
	AuthKey Auth = "key"
	// AuthOAuth: an OAuth 2.1 access token Semper issued after the person
	// approved the connection in Semper (DECISIONS 200).
	AuthOAuth Auth = "oauth"
	// AuthLocal: a program the person runs on this computer, over Semper's
	// control socket, which only their own user can open (DECISIONS 353).
	AuthLocal Auth = "local"
)

// Back is how the person's words reach a platform's agent.
type Back string

const (
	// BackWebhook: the agent's own webhook routine, else held (Grok Bot).
	BackWebhook Back = "webhook"
	// BackEvents: held, and the agent is woken by an MCP Event (OpenAI dots).
	BackEvents Back = "events"
	// BackHeld: held until the agent calls semper_answers. Nothing wakes it.
	BackHeld Back = "held"
)

// Provider ids, one per platform.
const (
	GrokBotID provider.ID = grokofficial.ID
	DuetID    provider.ID = "claude-duet"
	DotsID    provider.ID = "openai-dots"
	MuseID    provider.ID = "meta-muse"
	RakazoID  provider.ID = "rakazo"
	OtherID   provider.ID = "mcp-agent"
	LocalID   provider.ID = "local"
)

// Platform is one kind of agent that reports to Semper through its connector.
type Platform struct {
	ID provider.ID
	// Slug is its part of the door's path: /mcp/<slug>. Empty for Grok Bot,
	// whose connectors already point at /mcp.
	Slug string
	// Name is how Semper names the platform; Title how it names one agent.
	Name, Title string
	// App is where its own approvals and messages live, and OpenLabel and
	// OpenURL the documented address Semper opens there. Empty: none.
	App, OpenLabel, OpenURL string
	Auth                    Auth
	Back                    Back
	// RedirectHosts are where its OAuth client may send the person back:
	// the platform's own hosts, and names under them. AnyRedirect: any https
	// address, or this computer (an MCP client of the person's own).
	// RedirectPath, with AnyRedirect: the one path the platform's docs give
	// its return address, wherever the person runs it. Empty: any path.
	RedirectHosts []string
	AnyRedirect   bool
	RedirectPath  string
	// OnePerHost: two connections that send the person back to the same
	// address are the same installation, so an agent keeps its name when
	// that one connects again (DECISIONS 313, 336).
	OnePerHost bool
	// OwnProgram: what connects is the person's own, such as an app or a
	// script they wrote. It can end its questions (DECISIONS 359).
	OwnProgram bool
	// Watches: the platform asks Semper every few minutes whether words wait
	// for a bot the person told to watch it, with MCP Events' poll, and runs
	// the bot when they do (DECISIONS 337). Without a watch they are held.
	Watches bool
	// MetadataHosts are where its client's metadata document may live, for
	// a client_id that is an https address (CIMD). Empty: none is fetched.
	// Its agents name themselves (DECISIONS 284): no id to suggest.
	MetadataHosts []string
}

// The platforms, in the order Settings lists them.
var (
	GrokBot = Platform{ID: GrokBotID, Name: "Grok Bot", Title: "Grok Bot agent", App: "Grok Bot", OpenLabel: "Open in Grok Bot",
		Auth: AuthKey, Back: BackWebhook}
	Duet = Platform{ID: DuetID, Slug: "duet", Name: "Claude Duet", Title: "Claude Duet", App: "Claude Duet",
		OpenLabel: "Open in Duet", OpenURL: "https://claude.ai/duet", Auth: AuthOAuth, Back: BackHeld,
		RedirectHosts: []string{"claude.ai", "claude.com"}, MetadataHosts: []string{"claude.ai", "claude.com", "anthropic.com"}}
	Dots = Platform{ID: DotsID, Slug: "dots", Name: "OpenAI dots", Title: "OpenAI dot", App: "ChatGPT",
		OpenLabel: "Open in ChatGPT", OpenURL: "https://chatgpt.com/", Auth: AuthOAuth, Back: BackEvents,
		RedirectHosts: []string{"chatgpt.com"}, MetadataHosts: []string{"chatgpt.com", "openai.com"}}
	// Muse signs in as a public client with PKCE (DECISIONS 303). Its hosts
	// are the ones in the client document it publishes (muse.ai/oauth/
	// client.json) and the callback it registers with. Nothing wakes it.
	Muse = Platform{ID: MuseID, Slug: "muse", Name: "Meta Muse", Title: "Meta Muse", App: "Muse",
		OpenLabel: "Open in Muse", OpenURL: "https://muse.ai/", Auth: AuthOAuth, Back: BackHeld,
		RedirectHosts: []string{"muse.ai", "agent.meta.ai"}, MetadataHosts: []string{"muse.ai"}}
	// Rakazo runs where the person puts it: on this computer, on a server of
	// theirs, or hosted at app.rakazo.com (DECISIONS 336). So it has no fixed
	// host and no address to open, only the callback path its docs give:
	// <web origin>/mcp/oauth/callback. It registers itself.
	Rakazo = Platform{ID: RakazoID, Slug: "rakazo", Name: "Rakazo", Title: "Rakazo bot", App: "Rakazo", Auth: AuthOAuth, Back: BackHeld,
		AnyRedirect: true, RedirectPath: "/mcp/oauth/callback", OnePerHost: true, Watches: true}
	Other = Platform{ID: OtherID, Slug: "other", Name: "Another MCP agent", Title: "MCP agent", Auth: AuthOAuth, Back: BackHeld,
		AnyRedirect: true, OwnProgram: true}
	// Local is the person's own bots on this computer: a script, a cron job,
	// their own code, or an agent they run (DECISIONS 353). It is not on the
	// door, so it is in no list of platforms: nothing outside can reach it.
	Local = Platform{ID: LocalID, Slug: "local", Name: "this computer", Title: "Local bot", Auth: AuthLocal, Back: BackHeld, OwnProgram: true}
)

// Platforms is every platform, in order.
func Platforms() []Platform { return []Platform{GrokBot, Duet, Dots, Muse, Rakazo, Other} }

// OAuthPlatforms are the ones that sign in with OAuth.
func OAuthPlatforms() []Platform { return []Platform{Duet, Dots, Muse, Rakazo, Other} }

// ByID finds a platform by its provider id.
func ByID(id provider.ID) (Platform, bool) {
	if id == LocalID {
		return Local, true
	}
	for _, p := range Platforms() {
		if p.ID == id {
			return p, true
		}
	}
	return Platform{}, false
}

// BySlug finds an OAuth platform by its slug.
func BySlug(slug string) (Platform, bool) {
	for _, p := range OAuthPlatforms() {
		if p.Slug == slug {
			return p, true
		}
	}
	return Platform{}, false
}

// Who is who connects for the platform, in a sentence's words: Claude,
// ChatGPT, Muse, Rakazo, or your agent's platform.
func (p Platform) Who() string {
	switch p.ID {
	case DuetID:
		return "Claude"
	case DotsID:
		return "ChatGPT"
	case MuseID:
		return "Muse"
	case RakazoID:
		return "Rakazo"
	case GrokBotID:
		return "Grok Bot"
	case LocalID:
		return "your own bot"
	}
	return "your agent's platform"
}

// MCPPath is the root of the door's MCP paths.
const MCPPath = "/mcp"

// Path is the platform's MCP path on Semper's door.
func (p Platform) Path() string {
	if p.Slug == "" {
		return MCPPath
	}
	return MCPPath + "/" + p.Slug
}

// ByPath finds the platform a request path belongs to.
func ByPath(path string) (Platform, bool) {
	for _, p := range Platforms() {
		if p.Path() == path {
			return p, true
		}
	}
	return Platform{}, false
}

// Resource is the platform's MCP address on the public door, as OAuth names
// it (RFC 8707): base is https://<host>, with no slash at the end.
func (p Platform) Resource(base string) string { return base + p.Path() }

// Issuer is the platform's own authorization server on the door: one per
// platform, so every token is bound to one platform.
func (p Platform) Issuer(base string) string { return base + "/oauth/" + p.Slug }

// AllowsRedirect reports whether an OAuth client of this platform may send
// the person back to raw: https on one of its hosts, or, for AnyRedirect,
// any https address or this computer over http, at its RedirectPath if it
// has one.
func (p Platform) AllowsRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || u.User != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if p.RedirectPath != "" && (u.EscapedPath() != p.RedirectPath || u.RawQuery != "") {
		return false
	}
	if p.AnyRedirect {
		switch u.Scheme {
		case "https":
			return true
		case "http":
			return host == "localhost" || host == "127.0.0.1" || host == "::1"
		}
		return false
	}
	return u.Scheme == "https" && (u.Port() == "" || u.Port() == "443") && under(host, p.RedirectHosts)
}

// AllowsMetadata reports whether a client_id that is an https address may
// be fetched for this platform: https on port 443, on one of its hosts.
func (p Platform) AllowsMetadata(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	if p := u.EscapedPath(); p == "" || p == "/" {
		return false // CIMD: the address has a path
	}
	return under(strings.ToLower(u.Hostname()), p.MetadataHosts)
}

func under(host string, domains []string) bool {
	for _, d := range domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}
