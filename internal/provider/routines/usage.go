package routines

import (
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	"github.com/dalton-hq/semper/internal/usage"
)

// What Semper does with Claude Code routines, for Settings, Usage (DECISIONS
// 183). usage_test.go ties the route to the code that calls it.

// fireRoute is the one call: claudeapi.FirePath with the id as a pattern.
var fireRoute = "POST " + claudeapi.FirePath("{id}")

// Routes are the declared routes, which the client counts calls under.
var Routes = []string{fireRoute}

// Usage is what Semper does with Claude Code routines, for the page.
func Usage() usage.Tool {
	return usage.Tool{
		ID:       string(ID),
		Name:     "Claude Code routines",
		Section:  usage.Platform,
		Provider: string(ID),
		Connects: "Through each routine's API trigger, a research preview from Anthropic. Semper only starts a routine: it reads nothing back over the network.",
		Hosts: []usage.Host{{Host: claudeapi.Host,
			What: "The routine's token and your message, on a send. https on port 443 to this host only; never a redirect."}},
		SignIn: "Each routine's token from its API trigger at claude.ai/code/routines, which you paste with its fire URL. " +
			"Semper keeps the token in your keychain and checks nothing until the first send. config.toml keeps each routine's id and name.",
		Writes:     []usage.Call{{Key: fireRoute, What: "Starts the routine with your message. Each start is a Claude Code session on your subscription.", When: "Your Send."}},
		WritesNote: "Every start waits for your click and the Undo window. A start whose outcome is unclear is never sent again.",
		Identity: []usage.Header{
			{Name: "Authorization", Value: "Bearer <the routine's token>"},
			{Name: "Anthropic-Version", Value: claudeapi.Version},
			{Name: "Anthropic-Beta", Value: claudeapi.BetaRoutines},
		},
		IdentityNote: "No call sets a User-Agent, so Go's default goes out (Go-http-client).",
		Keychain:     []usage.Secret{{Service: config.KeychainService, Item: config.RoutineTokenPrefix + "<routine id>", What: "A routine's token."}},
	}
}
