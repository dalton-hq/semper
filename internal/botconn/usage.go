package botconn

import (
	"strconv"

	"github.com/dalton-hq/semper/internal/config"
	calls "github.com/dalton-hq/semper/internal/usage"
)

// What the connectors of Semper bots do, for Settings, Usage (DECISIONS 183).
// door_test.go ties each call to the code.

// UsageTool is the tool the connectors count under.
const UsageTool = "bot-connectors"

// What a request counts as when it is no MCP method.
const (
	usageReply    = "(a reply to the server)"
	usageResume   = "GET (the rest of a cut answer)"
	usageEnd      = "DELETE (the end of a connection)"
	usageMetadata = "GET (what a sign-in needs)"
	usageRegister = "POST (Semper as an app that signs in)"
	usageToken    = "POST (a sign-in's token)"
)

// Usage is the remote MCP servers the person added for their Semper bots.
func Usage() calls.Tool {
	const (
		connector = "Each connector's address"
		signIn    = "The sign-in server a connector names"
	)
	idle := "It stays open while bots use it, and closes after " + calls.Duration(idleTime) + " without a call."
	return calls.Tool{
		ID:       UsageTool,
		Name:     "Connectors of Semper bots",
		Section:  calls.Semper,
		Connects: "The remote MCP servers you add for your Semper bots, over https, or on this computer. None until you add one.",
		Hosts: []calls.Host{
			{Host: connector, What: "Its token or sign-in, and for each tool a bot uses, the tool's name and the exact input. It goes only to the scheme, host and port you added."},
			{Host: signIn, What: "When you click Sign in: that an app called Semper asks, and the address on this computer to come back to. Later, only what renews that sign-in."},
		},
		SignIn: "A token you paste, or a sign-in in your browser. Each is kept in your keychain, one item for each connector, and never in Semper's database or logs.",
		Reads: []calls.Call{
			{Key: "server/discover", What: "Asks what the server is and which MCP version it speaks.", When: "When a connection opens. " + idle, Host: connector},
			{Key: "initialize", What: "Opens a connection, for servers on an older MCP version.", When: "When a connection opens.", Host: connector},
			{Key: "notifications/initialized", What: "Says the connection is ready.", When: "When a connection opens.", Host: connector},
			{Key: "tools/list", What: "Lists its tools.", When: "When you add it, check it or sign in, and when a connection opens for a tool that needs it.", Host: connector},
			{Key: "notifications/cancelled", What: "Says Semper stopped waiting for an answer.", When: "When a call takes longer than " + calls.Duration(callTime) + ", or you stop the bot.", Host: connector},
			{Key: usageReply, What: "Answers the server's own question, such as whether Semper is still there.", When: "When the server asks.", Host: connector},
			{Key: usageResume, What: "Reads the rest of an answer that was cut off. It does not make the call again.", When: "When a connection breaks in the middle of an answer.", Host: connector},
			{Key: usageEnd, What: "Closes a connection.", When: "After " + calls.Duration(idleTime) + " without a call.", Host: connector},
			{Key: usageMetadata, What: "Reads where to sign in.", When: "When you add a connector that wants a sign-in, and when you click Sign in.", Host: signIn},
		},
		Writes: []calls.Call{
			{Key: callMethod, What: "Runs one tool, with the exact input the bot wrote.", When: "Each tool a bot uses. It is sent once, and never again when it may have run.", Host: connector},
			{Key: usageRegister, What: "Registers Semper with the sign-in server, by name only.", When: "When you click Sign in.", Host: signIn},
			{Key: usageToken, What: "Finishes a sign-in, or renews it.", When: "After you sign in, and when the token runs out.", Host: signIn},
		},
		WritesNote: "A tool the connector does not mark as read-only waits for your Approve, with the exact input.",
		Never: []calls.Never{
			{Key: "A redirect", Why: "A token must not follow a server to another address. Semper says where it pointed, and stops."},
			{Key: "A second try of a call that may have run", Why: "Some tools change things. The bot is told that it may have happened."},
			{Key: "Your files, your models or your answers to a form", Why: "Semper tells every server it offers none of these."},
		},
		Identity: []calls.Header{
			{Host: connector, Name: "Authorization", Value: "Bearer <this connector's token>"},
			{Host: connector, Name: "Mcp-Session-Id", Value: "<the connection, as the server named it>"},
		},
		IdentityNote: "Semper gives its name and version in the first message to a connector. No call sets a User-Agent, so Go's default goes out (Go-http-client).",
		Inbound: []calls.Inbound{
			{Address: "127.0.0.1:<a free port>" + backPath, Who: "Your browser, coming back from a sign-in. The door opens for that one sign-in and closes after it, or after " + calls.Duration(signInTime) + ".", Key: "A one-time value in the address."},
		},
		Keychain: []calls.Secret{{Service: config.KeychainService, Item: Item("<id>"), What: "The token or sign-in of one connector. Removed with it."}},
		Files:    []calls.File{{Path: "~/" + config.Current.Home + "/semper.db", What: "Each connector's name, address and list of tools, " + strconv.Itoa(MaxConnectors) + " at most. Never its token.", Kept: true}},
	}
}
