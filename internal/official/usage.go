package official

import (
	"strconv"
	"strings"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/ident"
	"github.com/dalton-hq/semper/internal/official/oauth"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial"
	"github.com/dalton-hq/semper/internal/usage"
)

// What Grok Bot's official mode does, for Settings, Usage (DECISIONS 175,
// 183): the door Grok Bot's agents call, and the one write back. usage_test.go
// ties the tools, the port and the webhook's hosts to this code.

// Tools are the MCP tools the server offers, in the order it adds them.
var Tools = []string{"semper_checkin", "semper_report", "semper_ask", "semper_ask_approval", "semper_answers", "semper_suggest"}

// Usage is official mode, for the page. port is the one the MCP server
// listens on; version is this Semper's, as its User-Agent says it.
func Usage(port int, version string) usage.Tool {
	if port == 0 {
		port = DefaultPort
	}
	addr := "127.0.0.1:" + strconv.Itoa(port) + Path
	return usage.Tool{
		ID:       string(grokofficial.ID),
		Name:     "Grok Bot, official mode",
		Section:  usage.Platform,
		Provider: string(grokofficial.ID),
		Connects: "Grok Bot's agents report to Semper through Semper's own MCP server, which your Tailscale carries to Grok Bot's cloud. " +
			"Your words go back through each agent's webhook routine, or wait in Semper until the agent checks in. Off until you turn it on.",
		Hosts: []usage.Host{{Host: "<the agent's webhook routine>",
			What: "Your words, with the routine's key, to start one run. Only an address under " + strings.Join(grokofficial.DefaultPolicy.Domains, ", ") +
				", over https on port 443. Never a redirect."}},
		SignIn: "Two keys, both made or pasted in Settings and kept in your keychain: the installation's key, which you paste into Grok Bot's connector " +
			"once (Semper shows it once), and each webhook routine's key, which you paste from the routine.",
		Reads: []usage.Call{{Key: "tailscale status --json", What: "Whether Tailscale runs here, and this computer's name on your tailnet, for the connector's address. It only reads.",
			When: "When you open the setup and ask Semper to check.", Uncounted: true}},
		Writes: []usage.Call{{Key: grokofficial.WebhookCall, What: "Starts one run of the agent with your words. Sent once: Grok Bot takes no idempotency key, so Semper never sends it again.",
			When: "Your Send to an agent with a webhook routine."}},
		WritesNote: "Every write waits for your click and the Undo window.",
		Never: []usage.Never{
			{Key: "tailscale serve", Why: "Semper shows the command. You run it."},
			{Key: "Grok Bot's app and account", Why: "Semper reads nothing there and signs in nowhere. Agents tell Semper what they did."},
		},
		Identity: []usage.Header{
			{Name: "Authorization", Value: "Bearer <the routine's key>"},
			{Name: "Content-Type", Value: "application/json"},
			{Name: "User-Agent", Value: ident.UserAgent(version)},
		},
		IdentityNote: "Each post names Semper in its User-Agent and in its body (from: Semper).",
		Inbound: []usage.Inbound{{Address: addr,
			Who: "Grok Bot's agents, through Grok Bot's custom connector and your Tailscale (" + ServeCommand(port) + ", which you run). " +
				"They call " + strings.Join(Tools, ", ") + ". Semper runs nothing they send: each call is kept as text.",
			Key: "Each call needs the installation's key (Authorization: Bearer " + KeyPrefix + "…), and a call a browser makes is refused."}},
		Keychain: []usage.Secret{
			{Service: config.KeychainService, Item: config.OfficialKeyItem, What: "The installation's key for Semper's MCP server."},
			{Service: config.KeychainService, Item: config.OfficialWebhookKeyPrefix + "<agent>", What: "An agent's webhook routine key."},
		},
	}
}

// What each event post to a dot counts as in Settings, Usage (DECISIONS
// 201). The events package makes the calls.
const (
	WakeCall   = "POST <a dot's event address>"
	VerifyCall = "POST <a dot's event address>, to check it"
)

// FunnelStatusRead is the read that says whether Funnel carries the door.
const FunnelStatusRead = "tailscale funnel status --json"

// ConnectorUsage is one platform of the Semper connector, for the page
// (DECISIONS 198 to 203): the door its agents call through the person's
// Funnel, OAuth, and for OpenAI dots the one event back. Each call counts
// under the platform's provider id. usage_test.go and the events package's
// tests tie it to the code. port is the door's; version is this Semper's.
func ConnectorUsage(p connector.Platform, port int, version string) usage.Tool {
	if port == 0 {
		port = DefaultPort
	}
	door := "127.0.0.1:" + strconv.Itoa(port)
	app := p.App
	if app == "" {
		app = "The MCP agent's platform"
	}
	t := usage.Tool{
		ID:       string(p.ID),
		Name:     p.Name,
		Section:  usage.Platform,
		Provider: string(p.ID),
		Connects: p.Name + "'s agents report to Semper through the Semper connector: Semper's own MCP server, which Semper's own Cloudflare tunnel " +
			"carries to the internet while the Semper relay is not live, then the Semper relay; or your own Tailscale Funnel or your own address " +
			"(a tunnel you run, for testing) if you pick one. " + app +
			" signs in with OAuth after you approve the connection in Semper. " +
			wayBack(p) + " Off until you turn it on.",
		Hosts: []usage.Host{
			{Host: "<your address on the Semper relay>", What: "One check that the door answers there, out through the relay and back, when you ask. " +
				"No credential, no redirect."},
			{Host: "<this computer's tailnet name>", What: "With your own Funnel: one check that the door answers there, when you ask. " +
				"No credential, no redirect. Tailscale may carry it inside your tailnet."},
			{Host: "<your own address>", What: "With your own address: one check that the door answers there, out through whatever runs the address and back, " +
				"when you ask. No credential, no redirect. TLS ends at whatever runs the address, not on this computer, so it can read the connector's traffic."},
			{Host: "<your tunnel's address on " + TunnelDomain + ">", What: "With Semper's tunnel: one check that the door answers there, out through Cloudflare " +
				"and back, by itself when the tunnel gets an address, and when you ask. No credential, no redirect. Cloudflare ends TLS, so it can read the connector's traffic."}},
		SignIn: "No key to paste. When " + app + " connects, Semper's page shows a match word and waits. Semper shows the request in your Inbox and in Settings, Connections, " + p.Name +
			": pick that word there, click Allow, and the page goes on. " +
			"Semper keeps each token as a hash in its database: access for an hour, refresh for 30 days. Turning " + p.Name + " off or revoking a connection ends its tokens at once.",
		Reads: []usage.Call{
			{Key: FunnelStatusRead, What: "Whether Funnel carries Semper's port to the internet, and this computer's name. It only reads.",
				When: "When you open the setup and ask Semper to look.", Uncounted: true},
			{Key: RelayDoorCheckCall, What: "Whether the door answers at your address on the Semper relay, with a code only this Semper knows.",
				When: "When you ask Semper to check the door."},
			{Key: DoorCheckCall, What: "With your own Funnel: whether the door answers at its public address, with a code only this Semper knows.",
				When: "When you ask Semper to check the door."},
			{Key: AddressDoorCheckCall, What: "With your own address: whether the door answers there, with a code only this Semper knows.",
				When: "When you ask Semper to check the door."},
			{Key: TunnelDoorCheckCall, What: "With Semper's tunnel: whether the door answers at the tunnel's address, with a code only this Semper knows.",
				When: "By itself when the tunnel gets an address, every few seconds and then every 30 s until it answers, and when you ask Semper to check the door."},
		},
		Never: []usage.Never{
			{Key: "tailscale funnel", Why: "Semper shows the command. You run it."},
			{Key: "A tunnel for your own address", Why: "Semper shows an example command. You run it, and you can stop it. " +
				"Semper's own tunnel is another door: see Cloudflare tunnel."},
			{Key: "Approve a connection by itself", Why: "Only your click on Allow in Semper, on this computer, approves one."},
		},
		Inbound: []usage.Inbound{
			{Address: door + p.Path(), Who: app + ", through Semper's own Cloudflare tunnel (Cloudflare ends TLS and can read the connector's traffic), " +
				"your address on the Semper relay, your own Tailscale Funnel (" + FunnelCommand(port) + ", which you run), " +
				"or your own address (a tunnel you run, such as " + AddressCommand(port) + "). With your own address, TLS does not end on this computer: " +
				"whatever runs the address can read the connector's traffic. " +
				"They call " + strings.Join(Tools, ", ") + ". Semper runs nothing they send: each call is kept as text." + watching(p),
				Key: "Each call needs an access token Semper issued for " + p.Name + ", and a call a browser makes is refused."},
			{Address: door + "/oauth/" + p.Slug + " and " + door + "/.well-known/oauth-*" + p.Path(),
				Who: app + " reads how to sign in and registers, and your browser opens Semper's approval page.",
				Key: "Open, capped and rate limited. Nothing connects until you click Allow in Semper."},
			{Address: door + "/oauth/" + p.Slug + "/status",
				Who: "Semper's approval page in your browser, every " + usage.Duration(oauth.PollEvery) + " while it waits for you, for at most " +
					usage.Duration(oauth.RequestTTL) + ".",
				Key: "Only the request's own random id. It says waiting, allowed, denied, expired or replaced, and nothing else."},
		},
	}
	if len(p.MetadataHosts) > 0 {
		t.Hosts = append(t.Hosts, usage.Host{Host: "<a client's metadata document>", What: "Its name and return addresses, when " + app +
			" names itself by the address of that document. Only under " + strings.Join(p.MetadataHosts, ", ") +
			", over https on port 443, from public addresses. No credential, no redirect, kept an hour."})
		t.Reads = append(t.Reads, usage.Call{Key: oauth.MetadataCall, What: "A client's name and return addresses.", When: "When " + app + " connects."})
	}
	if p.Back == connector.BackEvents {
		t.Hosts = append(t.Hosts, usage.Host{Host: "<a dot's event address>", What: "One signed event, answers_waiting, with the agent's name only: " +
			"never your words. Only under chatgpt.com and openai.com, over https on port 443. Never a redirect."})
		t.Writes = []usage.Call{
			{Key: VerifyCall, What: "A signed challenge the address must echo before Semper keeps the subscription.", When: "When a dot subscribes."},
			{Key: WakeCall, What: "Wakes the dot so it calls semper_answers. Sent once: never again when the answer is unclear.",
				When: "Your Send or answer to a subscribed dot, at most once every " + usage.Duration(connector.DefaultWakeGap) + " for each agent and " +
					strconv.Itoa(connector.DefaultWakesPerHour) + " an hour in all."},
		}
		t.WritesNote = "Every event waits for your Send or answer and the Undo window."
		t.Never = append(t.Never, usage.Never{Key: "Your words in an event", Why: "The dot reads them from semper_answers, over its own connection."})
		t.Identity = []usage.Header{
			{Name: "Content-Type", Value: "application/json"},
			{Name: "webhook-id", Value: "<the event's id>"},
			{Name: "webhook-timestamp", Value: "<seconds>"},
			{Name: "webhook-signature", Value: "v1,<HMAC-SHA256 with the subscription's secret>"},
			{Name: "X-MCP-Subscription-Id", Value: "<the subscription's id>"},
			{Name: "User-Agent", Value: ident.UserAgent(version)},
		}
		t.IdentityNote = "Signed as Standard Webhooks says, so ChatGPT can tell it comes from this Semper."
		t.Keychain = []usage.Secret{{Service: config.KeychainService, Item: config.ConnectorEventSecretPrefix + "<subscription>",
			What: "A dot's event signing secret, from its subscription."}}
	}
	return t
}

// watching is what a platform that can watch Semper asks (DECISIONS 337).
func watching(p connector.Platform) string {
	if !p.Watches {
		return ""
	}
	return " " + p.App + " also asks whether something waits for a bot you told to watch Semper (" + MethodEventsPoll +
		"), as often as you picked there. Semper answers yes or no, never with your words."
}

func wayBack(p connector.Platform) string {
	if p.Back == connector.BackEvents {
		return "Your words wait in Semper, and one signed MCP Event wakes the agent to pick them up."
	}
	if p.Watches {
		return "Your words wait in Semper until the agent calls semper_answers. A bot you told to watch Semper runs when something waits."
	}
	return "Your words wait in Semper until the agent calls semper_answers."
}
