package codexapp

import calls "github.com/dalton-hq/semper/internal/usage"

// UsageTool is what the calls count under in Settings, Usage. askmodel
// declares it, next to the other places a model can run.
const UsageTool = "ask-codex"

// Calls are the requests Semper makes of Codex.
var Calls = []calls.Call{
	{Key: "initialize", What: "Starts Codex, and says that Semper asks.", When: "When you open the setup of a model, and each time a question or a bot's work begins, or goes on after it waited."},
	{Key: "account/read", What: "Whether Codex is signed in, and if with ChatGPT or an API key. Semper reads nothing else of the answer.", When: "Right after each start."},
	{Key: "model/list", What: "Which models Codex offers you.", When: "When you turn Codex on, and in the setup while it is on."},
	{Key: "thread/start", What: "Begins a conversation with Semper's tools alone. Codex keeps none of it.", When: "Each question, and each time a bot's work begins or goes on. Once when you turn Codex on, to see that it can: nothing is said in that one."},
	{Key: "thread/inject_items", What: "What was said before in a chat, and what its tools returned.", When: "When a bot goes on with a chat."},
	{Key: "turn/start", What: "Your question, or a message to a bot. Codex then asks its model, as often as the work takes.", When: "Each question you ask in words, and each time a Semper bot works."},
	{Key: "turn/interrupt", What: "Ends a turn whose bot waits for you, so that no Codex runs while it does.", When: "When a bot asks you something, or you write to it while it works."},
}
