package hermes

import (
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/usage"
)

// What Semper does with Hermes Agent, for Settings, Usage (DECISIONS 183).
// usage_test.go ties each route to the code that calls it.

func reads(c usage.Cadence) []usage.Call {
	return []usage.Call{
		{Key: "GET /v1/capabilities", What: "What this Hermes can do.", When: "When Semper starts reading it."},
		{Key: "GET /v1/models", What: "The profile, and that the key still works.", When: usage.Every(c.Roster) + ", and when you connect it."},
		{Key: "GET /api/sessions", What: "Its sessions, newest first, to see what changed.", When: usage.Every(c.Roster) + ", and up to 10 pages back when an agent is first read."},
		{Key: "GET /api/sessions/{id}/messages", What: "A session's messages.", When: "When it changed: " + usage.Every(c.Hot) + " while the agent is on your screen, at least " + usage.Every(c.Cold) + "."},
		{Key: "GET /v1/runs/{id}", What: "A run Semper started, until it ends.", When: usage.Every(c.Roster) + " while it runs."},
		{Key: "GET /v1/runs/{id}/events", What: "The live stream of a run Semper started.", When: "Open while that run is."},
		{Key: "GET /api/jobs", What: "Its cron jobs.", When: "With the agent list, at most " + usage.Every(jobsEvery) + ", and right after you act on one."},
		{Key: "GET /health", What: "Its version.", When: usage.Every(c.Version) + "."},
	}
}

var writes = []usage.Call{
	{Key: "POST /v1/runs", What: "Sends your message as a run in Semper's own session. The send's id is its Idempotency-Key, so a retry never runs twice.", When: "Your Send."},
	{Key: "POST /v1/runs/{id}/approval", What: "Approves once or denies. Never for the session, never always.", When: "Your Approve or Deny."},
	{Key: "POST /v1/runs/{id}/clarify", What: "Answers a question the run asked.", When: "Your answer."},
	{Key: "POST /v1/runs/{id}/stop", What: "Asks a run Semper started to stop. Only runs Semper started: one from Telegram or the CLI is stopped there.", When: "Your Stop, or Stop all."},
	{Key: "POST /api/jobs/{id}/run", What: "Runs a cron job now.", When: "Your Run now."},
	{Key: "POST /api/jobs/{id}/pause", What: "Pauses a cron job.", When: "Your Pause."},
	{Key: "POST /api/jobs/{id}/resume", What: "Resumes a cron job.", When: "Your Resume."},
}

// Routes are the declared routes, which the client counts calls under.
var Routes = func() []string {
	var out []string
	for _, c := range append(reads(usage.Cadence{}), writes...) {
		out = append(out, c.Key)
	}
	return out
}()

// Usage is what Semper does with Hermes Agent, for the page.
func Usage(c usage.Cadence) usage.Tool {
	return usage.Tool{
		ID:       string(ID),
		Name:     "Hermes Agent",
		Section:  usage.Platform,
		Provider: string(ID),
		Connects: "Through Hermes Agent's own API server, at the address you set: on this computer, or on another machine over https.",
		Hosts: []usage.Host{{Host: "The address you set (" + DefaultURL + " by default)",
			What: "The profile's API key, with every call. On this computer, http or https to a loopback address; on another machine, https only, " +
				"its certificate checked. That host, port and path only: never a proxy, never a redirect."}},
		SignIn: "The profile's API_SERVER_KEY from ~/.hermes/.env, which you paste in Connect (or semper hermes connect). " +
			"Semper checks it with GET /v1/models, then keeps it in your keychain. config.toml keeps the address and Semper's session id.",
		Reads:      reads(c),
		Writes:     writes,
		WritesNote: "Every write waits for your click and the Undo window.",
		Never: []usage.Never{
			{Key: "approval: session or always", Why: "Every approval is for this one call."},
			{Key: "HTTP_PROXY, HTTPS_PROXY", Why: "A proxy would see the key."},
		},
		Identity: []usage.Header{
			{Name: "Authorization", Value: "Bearer <the profile's API_SERVER_KEY>"},
			{Name: "Idempotency-Key", Value: "<the send's id>, on a send"},
		},
		IdentityNote: "Hermes sees Semper as its own session, named semper- and 8 hex digits. No call sets a User-Agent, so Go's default goes out (Go-http-client).",
		Keychain:     []usage.Secret{{Service: config.KeychainService, Item: config.HermesKeyPrefix + "<agent id>", What: "The profile's API key."}},
	}
}
