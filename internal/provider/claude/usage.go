package claude

import (
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/usage"
)

// What Semper does with Claude Managed Agents, for Settings, Usage
// (DECISIONS 183). usage_test.go ties each route to the code that calls it.

func reads(c usage.Cadence) []usage.Call {
	return []usage.Call{
		{Key: "GET /v1/agents", What: "Every agent in the workspace.", When: usage.Every(c.Roster) + ", and once to check the key when you connect."},
		{Key: "GET /v1/sessions", What: "Sessions, newest first: what each agent did, and which ones run.", When: usage.Every(c.Roster) + ", and before a Stop."},
		{Key: "GET /v1/sessions/{id}", What: "One session.", When: "When an agent's thread is read."},
		{Key: "GET /v1/sessions/{id}/events", What: "A session's events: messages, tool calls and what it asks you.", When: usage.Every(c.Hot) + " while the agent is on your screen, " + usage.Every(c.Warm) + " while it works or waits on you, at least " + usage.Every(c.Cold) + "."},
		{Key: "GET /v1/deployments", What: "Scheduled deployments: each agent's routines.", When: usage.Every(c.Roster) + ", with the agent list."},
		{Key: "GET /v1/deployment_runs", What: "When each routine ran.", When: "At most " + usage.Every(runsEvery) + "."},
		{Key: "GET /v1/environments", What: "Your environments, to start a session in one.", When: "Only when you send to an agent with no environment set or seen."},
	}
}

var writes = []usage.Call{
	{Key: "POST /v1/sessions", What: "Starts a session titled " + conversationName + " with your first message to an agent.", When: "Your Send, when Semper has no session with that agent."},
	{Key: "POST /v1/sessions/{id}/events", What: "Your message, an allow or deny for one tool call, or an interrupt. Stop interrupts every session of the agent that runs, not only Semper's.", When: "Your Send, answer or Stop."},
	{Key: "POST /v1/deployments/{id}/run", What: "Runs a routine now.", When: "Your Run now."},
	{Key: "POST /v1/deployments/{id}/pause", What: "Pauses a routine.", When: "Your Pause."},
	{Key: "POST /v1/deployments/{id}/unpause", What: "Resumes a routine.", When: "Your Resume."},
}

// Routes are the declared routes, which the client counts calls under.
var Routes = func() []string {
	var out []string
	for _, c := range append(reads(usage.Cadence{}), writes...) {
		out = append(out, c.Key)
	}
	return out
}()

// Usage is what Semper does with Claude Managed Agents, for the page.
func Usage(c usage.Cadence) usage.Tool {
	return usage.Tool{
		ID:       string(ID),
		Name:     "Claude Managed Agents",
		Section:  usage.Platform,
		Provider: string(ID),
		Connects: "Through Anthropic's public API for Managed Agents, a beta.",
		Hosts: []usage.Host{{Host: claudeapi.Host,
			What: "Your Claude API key, with every call. https on port 443 to this host only, checked before each request; never a redirect. A proxy you set (HTTPS_PROXY) is used."}},
		SignIn: "A Claude Console API key, which you paste in Connect (or semper claude connect). Semper checks it with GET /v1/agents, then keeps it in your keychain. " +
			"config.toml keeps that Claude is connected and the environment and workspace you set.",
		Reads:      reads(c),
		Writes:     writes,
		WritesNote: "Every write waits for your click and the Undo window.",
		Never: []usage.Never{
			{Key: "A model of its own", Why: "Semper chooses no model: each agent runs its own."},
			{Key: "Any host but " + claudeapi.Host, Why: "The key goes nowhere else."},
		},
		Identity: []usage.Header{
			{Name: "X-Api-Key", Value: "<your Claude API key>"},
			{Name: "Anthropic-Version", Value: claudeapi.Version},
			{Name: "Anthropic-Beta", Value: claudeapi.BetaManagedAgents},
		},
		IdentityNote: "Sessions Semper starts are titled " + conversationName + " and carry " + metaKey + " in their metadata. No call sets a User-Agent, so Go's default goes out (Go-http-client).",
		Keychain:     []usage.Secret{{Service: config.KeychainService, Item: config.ClaudeKeyItem, What: "Your Claude API key."}},
	}
}
