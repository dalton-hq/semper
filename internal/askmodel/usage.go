package askmodel

import (
	"strconv"

	"github.com/dalton-hq/semper/internal/codexapp"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/provider/claudeapi"
	calls "github.com/dalton-hq/semper/internal/usage"
)

// What the person's own model does, for Settings, Usage (DECISIONS 183): one
// tool per place it can run. Ask Semper and Semper bots both use it, with the
// same key and the same calls. usage_test.go ties each route to the code.

// The tools the model counts under.
const (
	UsageAnthropic = "ask-anthropic"
	UsageLocal     = "ask-local"
	UsageCodex     = codexapp.UsageTool
)

var (
	anthropicCalls = []calls.Call{
		{Key: "GET /v1/models/{model}", What: "Checks that your key may use the model. It costs no tokens.", When: "When you save the setup."},
		{Key: "POST " + messagesPath, What: "One turn: your question with what Semper's tools found for it, or a bot's chat with what its tools returned.", When: turns},
	}
	localCalls = []calls.Call{
		{Key: "GET /models", What: "Which models the server has, when it is not Ollama or LM Studio.", When: setups},
		{Key: "GET /api/tags", What: "Which models Ollama has, their size, and whether they can call tools.", When: setups},
		{Key: "POST /api/show", What: "Whether one model can call tools, from an Ollama that does not say so in its list.", When: setups},
		{Key: "GET /api/ps", What: "How much Ollama lets the model read at once.", When: setups + " Once for each chat of a bot, and each question."},
		{Key: "GET /api/v1/models", What: "The same from LM Studio.", When: setups + " Once for each chat of a bot, and each question."},
		{Key: "POST /chat/completions", What: "One turn: your question with what Semper's tools found for it, or a bot's chat with what its tools returned.", When: turns},
	}
	// AnthropicRoutes and LocalRoutes are the declared routes, which the
	// clients count calls under.
	AnthropicRoutes = keys(anthropicCalls)
	LocalRoutes     = keys(localCalls)
)

// setups is when Semper looks for models on this computer.
const setups = "While you set a model up, and when you save it."

func keys(cs []calls.Call) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Key
	}
	return out
}

// turns is when the model is asked. A bot's own cap is in internal/bots.
var turns = "Each question you ask in words: up to " + strconv.Itoa(maxTurns) + " turns and " + strconv.Itoa(MaxCalls) +
	" tool reads. Each time a Semper bot works, on its schedule or when you write to it, until it is done or at its daily limit."

// leaves is what goes to the model, wherever it runs.
const leaves = "With each question: the question, your time zone, when you last looked, and what Semper's read-only tools return from its own data: " +
	"agent names, message text (up to 1,500 characters each), run summaries, asks, deadlines and the links agents made, from every connected platform. " +
	"With each Semper bot: its name, its job, its notes, its chats with the files you attach, the names of its connectors, and what its tools return."

// AnthropicUsage is the model through the person's Anthropic key.
func AnthropicUsage() calls.Tool {
	return calls.Tool{
		ID:       UsageAnthropic,
		Name:     "Your model, at Anthropic",
		Section:  calls.Semper,
		Connects: "Anthropic's Messages API, streamed, with your own API key. Ask Semper and Semper bots think with it. Off until you choose it in Settings, Ask Semper, or for your first bot.",
		Hosts:    []calls.Host{{Host: claudeapi.Host, What: leaves}},
		SignIn:   "Your Anthropic API key, pasted when you choose it, checked first, then kept in your keychain. config.toml keeps where the model runs and which model.",
		Reads:    anthropicCalls,
		Never: []calls.Never{
			{Key: "Sends, answers, approvals", Why: "Ask Semper only reads. A Semper bot can suggest a task for another agent, and only you send it."},
			{Key: "The pages a bot reads", Why: "For a bot that may use the web, Anthropic searches and opens the pages. Semper contacts none of them."},
		},
		Identity: []calls.Header{
			{Name: "X-Api-Key", Value: "<your Anthropic API key>"},
			{Name: "Anthropic-Version", Value: claudeapi.Version},
			{Name: "Anthropic-Beta", Value: betaFallback + ", except with " + ModelHaiku},
		},
		IdentityNote: "No call sets a User-Agent, so Go's default goes out (Go-http-client).",
		Keychain:     []calls.Secret{{Service: config.KeychainService, Item: config.AskKeyItem, What: "Your Anthropic API key, for Ask Semper and Semper bots."}},
	}
}

// LocalUsage is the model on a server on this computer.
func LocalUsage() calls.Tool {
	return calls.Tool{
		ID:       UsageLocal,
		Name:     "Your model, on this computer",
		Section:  calls.Semper,
		Connects: "An OpenAI-compatible model server on this computer, such as Ollama, LM Studio or llama.cpp. Ask Semper and Semper bots think with it. Loopback only: nothing leaves this computer for it.",
		Hosts:    []calls.Host{{Host: "The address you set (" + DefaultLocalURL + " by default)", What: leaves}},
		SignIn:   "None: no key is sent.",
		Reads:    localCalls,
		Never: []calls.Never{
			{Key: "Another machine", Why: "The address must be on this computer."},
			{Key: "Sends, answers, approvals", Why: "Ask Semper only reads. A Semper bot can suggest a task for another agent, and only you send it."},
		},
		IdentityNote: "No call sets a User-Agent, so Go's default goes out (Go-http-client).",
	}
}

// CodexUsage is the model behind the Codex on this computer.
func CodexUsage() calls.Tool {
	return calls.Tool{
		ID:      UsageCodex,
		Name:    "Your model, in Codex",
		Section: calls.Semper,
		Connects: "The Codex that is installed and signed in on this computer, through its own codex app-server, which Semper starts and ends. Codex asks OpenAI, on the account it is signed in with. " +
			"Ask Semper and Semper bots think with it. Off until you choose it in Settings, Ask Semper, or for your first bot. Before that, Semper starts it only while you set a model up, to ask if it is signed in.",
		Hosts:  []calls.Host{{Host: "OpenAI, through Codex. Semper itself contacts nobody for it", What: leaves}},
		SignIn: "Codex's own. Semper reads none of its files, gives it no key, and asks only if it is signed in, and if with ChatGPT or an API key. config.toml keeps that you chose Codex, and which model.",
		Reads:  codexapp.Calls,
		Never: []calls.Never{
			{Key: "Codex's own tools", Why: "No shell, no files, no web, and none of the MCP servers, instructions and skills in your Codex settings. Semper starts it with these out, in an empty folder, and ends it if it goes for one."},
			{Key: "Your account", Why: "The address and name of the account stand in one of Codex's answers. Semper does not read them out of it."},
			{Key: "Sends, answers, approvals", Why: "Ask Semper only reads. A Semper bot can suggest a task for another agent, and only you send it."},
		},
		IdentityNote: "Semper tells Codex its name and version, and OpenAI may see them.",
	}
}
